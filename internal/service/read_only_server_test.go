// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// TestAReadOnlyServerSettlesNothing serves read-only a record with an
// inventory that no process carries any more. The backend has none of the
// writers. The inventory is reported pending, as recorded, by
// getInventory and by listInventories, a write is refused, and every file
// of the home is the same, byte for byte, once the server has closed.
func TestAReadOnlyServerSettlesNothing(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}
	before := homeFiles(t, record.home)

	selected, err := OpenReadOnlyServer(t.Context(), record.home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	backend := selected.backend
	if !backend.ReadOnly || backend.Observer != nil || backend.Refresher != nil || backend.Lister != nil || backend.Inventories != nil || backend.InventoryDeleter != nil || backend.Mounts != nil || backend.FilesystemAdded != nil {
		t.Fatalf("a read-only backend has a writer: %+v", backend)
	}

	serve := wiredServer(t, backend)
	if status, got := serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK || got["status"] != "pending" {
		t.Errorf("getInventory = %d %v, want the inventory pending", status, got)
	}
	status, list := serve(http.MethodGet, "/api/v1/inventories", "")
	items, _ := list["items"].([]any)
	if status != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["status"] != "pending" {
		t.Errorf("listInventories = %d %v, want the inventory pending", status, list)
	}
	if status, got := serve(http.MethodPost, "/api/v1/inventories/"+id+"/cancel", ""); status != http.StatusForbidden || got["error"].(map[string]any)["code"] != "READ_ONLY" {
		t.Errorf("cancelInventory = %d %v, want READ_ONLY", status, got)
	}

	runErr := selected.Run(t.Context(), func(context.Context, http.Handler) error { return nil })
	if err := errors.Join(runErr, selected.Close()); err != nil {
		t.Fatal(err)
	}
	// Reading a record in WAL mode, SQLite leaves an empty log and its
	// index beside it; the record is unchanged.
	after := homeFiles(t, record.home)
	database := record.home.DatabasePath()
	if after[database+"-wal"] == sha256.Sum256(nil) {
		delete(after, database+"-wal")
	}
	delete(after, database+"-shm")
	if !maps.Equal(after, before) {
		t.Errorf("the home's files changed: before %v, after %v", before, after)
	}
}

// homeFiles is the digest of each file under home, by its path.
func homeFiles(t *testing.T, home Home) map[string][sha256.Size]byte {
	t.Helper()
	files := map[string][sha256.Size]byte{}
	err := filepath.WalkDir(string(home), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// TestAReadOnlyServerReadsNoObjectStore serves read-only a record whose
// Bucket uses an inventory kept in an object store. Every read that would
// read the inventory is refused READ_ONLY, twice over, as a server that
// held it open would recheck its manifest; what the record holds is
// answered; and the store serves no request.
func TestAReadOnlyServerReadsNoObjectStore(t *testing.T) {
	ctx := t.Context()
	// A CA bundle in the environment makes the AWS SDK refuse the fake
	// store's client before it sends anything.
	t.Setenv("AWS_CA_BUNDLE", "")
	remote := serveSwathFixture(t, swathFixture(t, s3Fixture))
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	created := opened.swathTestBucket(t, "fixture-bucket")
	seedGroupInventory(t, backend, storageIDOf(t, created), "s3://datasets/run/")
	if _, err := opened.register(ctx, created.ID, apiv1.CreatePathRequest{Path: "a/", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}

	seeded := remote.requestCount()

	selected, err := OpenReadOnlyServer(ctx, home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selected.Close() }()
	serve := wiredServer(t, selected.backend)
	base := "/api/v1/storage/" + created.ID
	_, stored := serve(http.MethodGet, base, "")
	remoteInventory := map[string]any{"reason": "remote_inventory", "storage_id": created.ID, "inventory_id": stored["inventory_id"]}
	query := fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q],"under_path":"a/"},"group_by":["team"]}`, created.ID)
	for range 2 {
		for _, read := range []struct{ method, target, body string }{
			{http.MethodGet, base + "/entries?path=a/", ""},
			{http.MethodGet, base + "/usage?path=a/", ""},
			{http.MethodGet, base + "/file-patterns?path=a/", ""},
			{http.MethodPost, "/api/v1/paths/query", query},
		} {
			status, got := serve(read.method, read.target, read.body)
			if failure, _ := got["error"].(map[string]any); status != http.StatusForbidden || failure["code"] != "READ_ONLY" || !maps.Equal(failure["details"].(map[string]any), remoteInventory) {
				t.Errorf("%s %s = %d %v, want READ_ONLY with details %v", read.method, read.target, status, got, remoteInventory)
			}
		}
	}
	for _, target := range []string{base, base + "/path?path=a/", "/api/v1/inventories"} {
		if status, got := serve(http.MethodGet, target, ""); status != http.StatusOK {
			t.Errorf("GET %s = %d %v, want it answered from the record", target, status, got)
		}
	}
	if requests := remote.requestCount() - seeded; requests != 0 {
		t.Errorf("a read-only server made %d requests of the object store, want none", requests)
	}
}

// TestAReadOnlyServiceReadsNothingLive asks the service of a read-only
// composition, below the handler that refuses such requests, for live
// reads of a Filesystem and a Bucket whose live listing is on: each is
// refused before a Bucket is opened. Its Bucket children, asked for a
// page of the provider's listing, open none either.
func TestAReadOnlyServiceReadsNothingLive(t *testing.T) {
	ctx := t.Context()
	home := Home(t.TempDir())
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	opened := v1Over(t, backend, home)
	filesystem, _ := opened.inventoryFilesystemID(t)
	bucket := storageIDOf(t, opened.swathTestBucket(t, "fixture-bucket"))
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}

	store, _, err := sqlite.OpenRead(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeReadOnly(store, home, "test")
	defer func() { _ = record.close() }()
	opens := 0
	openLive := record.bucketChildren.openLive
	record.bucketChildren.openLive = func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
		opens++
		return openLive(ctx, bucket, anonymous)
	}

	live := storage.EntrySourceLive
	for _, id := range []extid.StorageID{filesystem, bucket} {
		if _, err := record.service.ListEntries(ctx, id, "", storage.EntriesRequest{Source: &live, Limit: 10}); err == nil {
			t.Errorf("a live page of %s was read", id)
		}
		if _, err := record.service.SummarizeLive(ctx, id, "", storage.UsageQuery{}, time.Minute, false); err == nil {
			t.Errorf("the live usage of %s was read", id)
		}
		if _, _, err := record.service.LivePathLayouts(ctx, id, "", time.Minute, false); err == nil {
			t.Errorf("the live layouts of %s were read", id)
		}
	}
	if opens != 0 {
		t.Errorf("the service opened a Bucket live %d times, want none", opens)
	}

	stored, err := store.GetBucketByID(ctx, bucket.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openLive(ctx, stored, false); !errors.Is(err, server.ErrLiveReadOnly) {
		t.Errorf("opening the Bucket live = %v, want it refused", err)
	}
	if _, err := record.bucketChildren.ListBucketChildren(ctx, stored, storage.BucketChildrenRequest{ID: bucket, Limit: 10, Live: true}); err == nil {
		t.Error("the provider's listing of the Bucket was read")
	}
}

// TestAReadOnlyServerShowsNoHome serves read-only a record whose home
// holds the inventory a Filesystem has in use and which has an S3 Bucket
// read with an AWS profile, and asks it every GET of the contract, with
// the record's own IDs, its status view and a grouped query of its paths:
// no answer names the home or the profile, or has a member a read-only
// server shows as null (shownByAReadOnlyServer). A server that is not
// read-only shows the profile and the inventory's location for the same
// record, and a read-only server over a home with no record, which has no
// machine yet, names no slug for one.
func TestAReadOnlyServerShowsNoHome(t *testing.T) {
	record := newListerRecord(t)
	inventory, _ := record.completedListing(t)
	const profile = "lab-readonly-profile"
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region, AWSProfile: new(profile)})
	for _, target := range []string{"/api/v1/storage", "/api/v1/storage/archive", "/api/v1/storage/work", "/api/v1/inventories/" + inventory, "/api/v1/record"} {
		_, shown := record.serve(http.MethodGet, target, "")
		if len(shownByAReadOnlyServer(shown, profile)) == 0 {
			t.Fatalf("%s on a server that is not read-only shows nothing a read-only server leaves out: %v", target, shown)
		}
	}
	if status, got := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "tags": {"team": "atlas"}, "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register data = %d %v", status, got)
	}
	_, got := record.serve(http.MethodGet, "/api/v1/record", "")
	machine := got["own_machine"].(map[string]any)["slug"].(string)
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	selected, err := OpenReadOnlyServer(t.Context(), record.home, server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selected.Close() }()
	handler := responsecheck.Handler(t, NewAPIHandler(selected.backend))
	answers := func(method, target, body string) {
		t.Helper()
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK && !strings.Contains(response.Body.String(), `"code":"READ_ONLY"`) {
			t.Errorf("%s %s = %d %s, want it answered or refused READ_ONLY", method, target, response.Code, response.Body)
		}
		if strings.Contains(response.Body.String(), string(record.home)) {
			t.Errorf("%s %s names the home: %s", method, target, response.Body)
		}
		var answer any
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s %s: %v: %s", method, target, err, response.Body)
		}
		for _, shown := range shownByAReadOnlyServer(answer, profile) {
			t.Errorf("%s %s shows %s: %s", method, target, shown, response.Body)
		}
	}

	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"storage": "work", "inventory": inventory, "machine": machine, "cloud_account": "ca_none", "tag_key": "team", "path": "data", "uri": "s3://example-public/"}
	for path, item := range doc.Paths.Map() {
		if item.Get == nil {
			continue
		}
		target, query := path, url.Values{}
		for _, param := range append(append(openapi3.Parameters{}, item.Parameters...), item.Get.Parameters...) {
			p := param.Value
			if p.In != "path" && (p.In != "query" || !p.Required) {
				continue
			}
			value, known := values[p.Name]
			if !known {
				t.Fatalf("%s takes %s, which this test gives no value", item.Get.OperationID, p.Name)
			}
			if p.In == "path" {
				target = strings.ReplaceAll(target, "{"+p.Name+"}", value)
			} else {
				query.Set(p.Name, value)
			}
		}
		answers(http.MethodGet, "/api/v1"+target+"?"+query.Encode(), "")
	}
	answers(http.MethodGet, "/api/v1/record?view=status", "")
	answers(http.MethodGet, "/api/v1/storage/archive", "")
	answers(http.MethodGet, "/api/v1/storage/work/entries?path=data", "")
	answers(http.MethodPost, "/api/v1/paths/query", `{"include": ["items", "groups", "summary"], "filter": {"include_varve": true}, "group_by": ["team"]}`)

	empty, err := OpenReadOnlyServer(t.Context(), Home(filepath.Join(t.TempDir(), "home")), server.BuildStamp{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = empty.Close() }()
	handler = responsecheck.Handler(t, NewAPIHandler(empty.backend))
	answers(http.MethodGet, "/api/v1/record", "")
	answers(http.MethodGet, "/api/v1/record?view=status", "")
}

// shownByAReadOnlyServer names what answer, a decoded JSON answer, shows
// that a read-only server does not: a home_path or default_machine_slug
// that is not null, the AWS profile of a storage's settings, the location
// of an inventory, which is a path or a URI where the location of a GCS
// bucket is one word, and profile, the name of an AWS profile, anywhere.
func shownByAReadOnlyServer(answer any, profile string) []string {
	var shown []string
	switch answer := answer.(type) {
	case map[string]any:
		for name, value := range answer {
			text, isText := value.(string)
			switch {
			case value == nil:
			case name == "home_path" || name == "default_machine_slug" || name == "profile":
				shown = append(shown, fmt.Sprintf("%s %v", name, value))
			case name == "location" && isText && strings.ContainsAny(text, `/\`):
				shown = append(shown, "location "+text)
			}
			shown = append(shown, shownByAReadOnlyServer(value, profile)...)
		}
	case []any:
		for _, value := range answer {
			shown = append(shown, shownByAReadOnlyServer(value, profile)...)
		}
	case string:
		if strings.Contains(answer, profile) {
			shown = append(shown, "the profile "+profile)
		}
	}

	return shown
}

// TestAReadOnlyServerOpensNoRecordItWouldChange serves read-only a home
// whose record is an empty file, at schema version 0. The server refuses
// to open it, and the home is left as it was: no schema is created and no
// migration lock is taken.
func TestAReadOnlyServerOpensNoRecordItWouldChange(t *testing.T) {
	home := Home(t.TempDir())
	path := home.DatabasePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := homeFiles(t, home)

	selected, err := OpenReadOnlyServer(t.Context(), home, server.BuildStamp{Version: "test"})
	if err == nil {
		_ = selected.Close()
		t.Fatal("a read-only server opened a record at schema version 0")
	}
	if !strings.Contains(err.Error(), "without --read-only") {
		t.Errorf("error = %v, want it to say how to bring the record up to date", err)
	}
	if after := homeFiles(t, home); !maps.Equal(after, before) {
		t.Errorf("home files = %v, want them unchanged: %v", after, before)
	}
}
