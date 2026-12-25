// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testobjectstore"
	"github.com/varveio/varve/internal/wire"
)

type pushRecord struct {
	client  *apiv1.ClientWithResponses
	url     string
	backend server.Backend
	home    service.Home
}

func newPushRecord(t *testing.T) pushRecord {
	t.Helper()
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	api := httptest.NewServer(responsecheck.Handler(t, server.NewHandler(backend)))
	t.Cleanup(api.Close)
	client, err := apiclient.Remote(api.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	record := pushRecord{client: client, url: api.URL + "/api/v1", backend: backend, home: home}

	machine, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "sandbox"}`))
	if err != nil || machine.JSON201 == nil {
		t.Fatalf("addMachine = %v %v", err, machine)
	}
	record.add(t, `{"kind": "filesystem", "slug": "scratch", "settings": {"path": "/workspace/not-on-the-server", "machine_id": "`+machine.JSON201.Machine.ID+`"}}`)
	record.add(t, `{"kind": "filesystem", "slug": "work", "settings": {"path": "`+filepath.ToSlash(t.TempDir())+`"}}`)
	return record
}

func (record pushRecord) add(t *testing.T, body string) {
	t.Helper()
	added, err := record.client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil || added.JSON201 == nil {
		t.Fatalf("addStorage %s = %v %s", body, err, added.Body)
	}
}

func (record pushRecord) register(t *testing.T, storage string, paths ...string) {
	t.Helper()
	refresh := false
	for _, path := range paths {
		registered, err := record.client.RegisterPathWithResponse(t.Context(), storage, apiv1.CreatePathRequest{Path: path, Refresh: &refresh})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("registerPath %s = %v %s", path, err, registered.Body)
		}
	}
}

func failure(t *testing.T, err error) (string, map[string]any) {
	t.Helper()
	var refused *apierr.Error
	if !errors.As(err, &refused) {
		t.Fatalf("answered %v, want a refusal", err)
	}
	return string(refused.Code()), refused.Details()
}

// addBucket adds body, a Bucket, and answers its reader.
func (record pushRecord) addBucket(t *testing.T, body string) apiv1.BucketReader {
	t.Helper()
	added, err := record.client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil || added.JSON201 == nil || added.JSON201.Storage.Reader == nil {
		t.Fatalf("addStorage %s = %v %s", body, err, added.Body)
	}
	return *added.JSON201.Storage.Reader
}

// TestBucketReaderIsSetAndChanged adds a Bucket without a reader, which
// takes the server's default, which getRecord names, and one read by
// the client; changes the reader of the first; and refuses a reader for a
// Filesystem, one it does not know, null in a patch, and a repeat of a
// Bucket with another reader.
func TestBucketReaderIsSetAndChanged(t *testing.T) {
	record := newPushRecord(t)
	record.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderServer})

	got, err := record.client.GetRecordWithResponse(t.Context(), nil)
	if err != nil || got.JSON200.Server.DefaultBucketReader != apiv1.BucketReaderServer {
		t.Fatalf("getRecord = %v %s, want default_bucket_reader server", err, got.Body)
	}
	if reader := record.addBucket(t, `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`); reader != apiv1.BucketReaderServer {
		t.Errorf("a Bucket added without a reader is read by %s, want the server's default", reader)
	}
	record.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderClient})
	if reader := record.addBucket(t, `{"slug": "results", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "results"}}`); reader != apiv1.BucketReaderClient {
		t.Errorf("a Bucket added under the default client is read by %s", reader)
	}
	if reader := record.addBucket(t, `{"slug": "images", "kind": "bucket", "protocol": "gcs", "reader": "server", "settings": {"bucket": "images"}}`); reader != apiv1.BucketReaderServer {
		t.Errorf("a Bucket added with the reader server is read by %s", reader)
	}

	patched, err := record.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(t.Context(), "archive", nil, apiv1.StoragePatch{Reader: wire.Of(apiv1.BucketReaderClient)})
	if err != nil || patched.JSON200 == nil || *patched.JSON200.Reader != apiv1.BucketReaderClient {
		t.Fatalf("updateStorage reader client = %v %s", err, patched.Body)
	}

	for _, test := range []struct {
		name, method, route, media, body, code, field string
	}{
		{"a Filesystem with a reader", http.MethodPost, "/storage", "application/json", `{"kind": "filesystem", "reader": "client", "settings": {"path": "/elsewhere"}}`, "INVALID_REQUEST", "reader"},
		{"an unknown reader", http.MethodPost, "/storage", "application/json", `{"slug": "logs", "kind": "bucket", "protocol": "gcs", "reader": "machine", "settings": {"bucket": "logs"}}`, "INVALID_REQUEST", "reader"},
		{"another reader on a repeat", http.MethodPost, "/storage", "application/json", `{"slug": "images", "kind": "bucket", "protocol": "gcs", "reader": "client", "settings": {"bucket": "images"}}`, "STORAGE_CONFLICT", "reader"},
		{"a Filesystem's reader", http.MethodPatch, "/storage/work", "application/merge-patch+json", `{"reader": "server"}`, "INVALID_REQUEST", "reader"},
		{"a null reader", http.MethodPatch, "/storage/archive", "application/merge-patch+json", `{"reader": null}`, "INVALID_REQUEST", "reader"},
	} {
		request, err := http.NewRequest(test.method, record.url+test.route, strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", test.media)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if refusal := decodeRefusal(response); string(refusal.Code) != test.code || refusal.Details["field"] != test.field {
			t.Errorf("%s = %s %v, want %s with field %s", test.name, refusal.Code, refusal.Details, test.code, test.field)
		}
	}
}

// TestBucketReaderGovernsClientReads checks that drop-offs for a client's
// listing are refused for a Bucket the server reads and for an S3 directory
// bucket, and accepted for a Bucket read by the client.
func TestBucketReaderGovernsClientReads(t *testing.T) {
	record := newPushRecord(t)
	record.addBucket(t, `{"slug": "near", "kind": "bucket", "protocol": "gcs", "reader": "client", "settings": {"bucket": "near"}}`)
	record.addBucket(t, `{"slug": "served", "kind": "bucket", "protocol": "gcs", "reader": "server", "settings": {"bucket": "served"}}`)
	record.addBucket(t, `{"slug": "express", "kind": "bucket", "protocol": "s3", "reader": "client", "settings": {"bucket": "logs--use1-az4--x-s3", "region": "us-east-1"}}`)

	response, err := http.Post(record.url+"/storage/near/drop-offs", "application/json", strings.NewReader(`{"kind": "upload", "origin": "client"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		t.Errorf("reserveDropOff of client-reader bucket = %d, want 201", response.StatusCode)
	}

	for _, test := range []struct{ slug, code, key, value string }{
		{"served", "INVALID_REQUEST", "field", "storage"},
		{"express", "STORAGE_NOT_LISTABLE", "protocol", "s3"},
	} {
		response, err := http.Post(record.url+"/storage/"+test.slug+"/drop-offs", "application/json", strings.NewReader(`{"kind": "upload", "origin": "client"}`))
		if err != nil {
			t.Fatal(err)
		}
		if refusal := decodeRefusal(response); string(refusal.Code) != test.code || refusal.Details[test.key] != test.value {
			t.Errorf("reserveDropOff of %s = %s %v, want %s", test.slug, refusal.Code, refusal.Details, test.code)
		}
	}
}

// TestServedBucketReadByTheClientIsNotReadImplicitly registers a path of a
// Bucket read by the client at an endpoint that refuses every connection: a
// server whose clients read such a Bucket themselves takes no first
// measurement of it (skipped), and refuses to look its location up; one
// in the command's own process reads it, and fails to.
func TestServedBucketReadByTheClientIsNotReadImplicitly(t *testing.T) {
	record := newPushRecord(t)
	record.addBucket(t, `{"slug": "closed", "kind": "bucket", "protocol": "s3", "reader": "client", "settings": {"bucket": "closed", "region": "us-east-1", "endpoint_url": "http://127.0.0.1:1"}}`)

	register := func(path string) apiv1.RegistrationRefreshOutcome {
		t.Helper()
		registered, err := record.client.RegisterPathWithResponse(t.Context(), "closed", apiv1.CreatePathRequest{Path: path})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("registerPath %s = %v %s", path, err, registered.Body)
		}
		return registered.JSON201.Refresh.Outcome
	}
	if outcome := register("in-process/"); outcome != apiv1.RegistrationRefreshOutcomeFailed {
		t.Errorf("first measurement in the command's own process = %s, want failed: it read the Bucket", outcome)
	}

	record.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true})
	if outcome := register("served/"); outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Errorf("first measurement by a server whose clients read the Bucket = %s, want skipped", outcome)
	}

	response, err := http.Post(record.url+"/storage", "application/json", strings.NewReader(`{"slug": "looked-up", "kind": "bucket", "protocol": "s3", "lookup_location": true, "settings": {"bucket": "looked-up", "region": "us-east-1", "endpoint_url": "http://127.0.0.1:1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if refusal := decodeRefusal(response); refusal.Code != "INVALID_REQUEST" || refusal.Details["field"] != "lookup_location" {
		t.Errorf("addStorage with lookup_location of a Bucket read by the client = %s %v, want INVALID_REQUEST lookup_location", refusal.Code, refusal.Details)
	}
}

// TestServedBucketReadByTheClientIsNotReadOnRequest asks a server whose
// clients read their Buckets themselves for each read of one that it would
// make itself. Every service that reads a Bucket for a request takes who
// reads it from the one server: each refuses, and the provider is asked
// nothing. Once the Bucket's reader is the server, the same live reads are
// answered.
func TestServedBucketReadByTheClientIsNotReadOnRequest(t *testing.T) {
	store := testobjectstore.New(t, "lake")
	store.Put("logs/a", 3, "STANDARD")
	record := newPushRecord(t)
	record.backend.Service.SetPlacement(storage.Placement{ClientsRead: true})
	record.addBucket(t, `{"slug": "lake", "kind": "bucket", "protocol": "s3", "reader": "client", "anonymous": true, "settings": {"bucket": "lake", "region": "us-east-1", "endpoint_url": "`+store.URL+`", "path_style": true}}`)
	record.register(t, "lake", "logs/")
	ask := func(method, route string) *http.Response {
		t.Helper()
		request, err := http.NewRequest(method, record.url+route, strings.NewReader(map[string]string{http.MethodPost: "{}"}[method]))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodPost {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}

	reads := []struct{ method, route string }{
		{http.MethodGet, "/storage/lake/entries?path=logs/&source=live"},
		{http.MethodGet, "/storage/lake/usage?path=logs/&source=live"},
		{http.MethodGet, "/storage/lake/path-patterns?path=logs/&source=live"},
		{http.MethodPost, "/storage/lake/path/refresh?path=logs/"},
	}
	listings := []struct{ method, route string }{
		{http.MethodPost, "/storage/lake/path/refresh?path="},
		{http.MethodPost, "/storage/lake/inventories"},
	}
	for _, read := range slices.Concat(reads, listings) {
		if refusal := decodeRefusal(ask(read.method, read.route)); refusal.Code != "INVALID_REQUEST" || refusal.Details["reason"] != "client_reader" {
			t.Errorf("%s %s of a Bucket read by the client = %s %v, want INVALID_REQUEST with the reason client_reader", read.method, read.route, refusal.Code, refusal.Details)
		}
	}
	if sent := store.Requests(); sent != 0 {
		t.Errorf("the refused reads sent the provider %d requests, want none", sent)
	}
	listed, err := record.client.ListInventoriesWithResponse(t.Context(), nil)
	if err != nil || listed.JSON200 == nil || len(listed.JSON200.Items) != 0 {
		t.Errorf("listInventories after the refused listings = %v %s, want none", err, listed.Body)
	}

	patched, err := record.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(t.Context(), "lake", nil, apiv1.StoragePatch{Reader: wire.Of(apiv1.BucketReaderServer)})
	if err != nil || patched.JSON200 == nil {
		t.Fatalf("updateStorage reader server = %v %s", err, patched.Body)
	}
	for _, read := range reads {
		response := ask(read.method, read.route)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("%s %s of a Bucket read by the server = %d, want 200", read.method, read.route, response.StatusCode)
		}
	}
}
