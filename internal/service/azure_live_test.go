// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
)

// azureSecret stands for a credential of the server's environment, which a
// live read of an Azure container uses and Varve never records.
const azureSecret = "c2VjcmV0LWF6dXJlLWtleS1vZi10aGUtdGVzdA"

// TestAzureContainerReadLive reads an Azure container with live listing on
// through the backend the command line composes, its provider a fake
// lister: listEntries lists a level live, a registration's first
// observation and refreshPath read a path live, and a level or a walk that
// swath's lister does not answer (listing.ErrUnsupported) is
// STORAGE_NOT_LISTABLE with nothing published, never an empty or partial
// answer. Each lister is opened for the container by its storage account,
// and the record holds none of the credentials the environment has.
func TestAzureContainerReadLive(t *testing.T) {
	t.Setenv("AZURE_STORAGE_KEY", azureSecret)
	t.Setenv("AZURE_STORAGE_SAS_TOKEN", "sv=2026-01-01&sig="+azureSecret)
	ctx := t.Context()
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := compose(store, home, "test", nil)

	size := int64(5)
	var opened []storage.BucketRecord
	record.bucketChildren.openLive = func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		opened = append(opened, bucket)
		return pageLister{page: func(request listing.PageRequest) (listing.Page, error) {
			if string(request.Prefix) == "deep/" {
				return listing.Page{}, fmt.Errorf("%w: Azure Blob container \"images\" lists the level of \"deep/\" in an order that is not byte order", listing.ErrUnsupported)
			}
			return completedPage("",
				listing.Entry{Key: []byte("a.jpg"), Kind: listing.KindObject, Size: &size},
				listing.Entry{Key: []byte("shots/"), Kind: listing.KindPrefix},
			), nil
		}}, nil
	}
	walk := &walkLister{batches: []listing.WalkBatch{{Entries: []listing.Entry{
		{Key: []byte("shots/2026/x.jpg"), Kind: listing.KindObject, Size: &size},
	}}}}
	record.resolver.openLive = func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		opened = append(opened, bucket)
		return walk, nil
	}
	serve := wiredServer(t, record.backend())

	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "media", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images"}, "live_listing": true}`)
	if status != http.StatusCreated || at(created, "storage.live_listing") != true {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	id := at(created, "storage.id").(string)

	status, entries := serve(http.MethodGet, "/api/v1/storage/media/entries?source=live", "")
	if status != http.StatusOK || at(entries, "listing.source") != "live" || len(at(entries, "items").([]any)) != 2 {
		t.Fatalf("listEntries live = %d %v", status, entries)
	}

	status, registered := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "shots/"}`)
	if status != http.StatusCreated || at(registered, "refresh.outcome") != "succeeded" || at(registered, "refresh.source") != "live" || at(registered, "registration.observation.subtree.size_bytes") != 5.0 {
		t.Fatalf("registerPath = %d %v", status, registered)
	}

	size = 7
	walk.batches[0].Entries = append(walk.batches[0].Entries, listing.Entry{Key: []byte("shots/2026/y.jpg"), Kind: listing.KindObject, Size: &size})
	status, refreshed := serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/", `{}`)
	if status != http.StatusOK || at(refreshed, "source") != "live" || at(refreshed, "registration.observation.subtree.size_bytes") != 14.0 {
		t.Fatalf("refreshPath = %d %v", status, refreshed)
	}

	wantNotListable := func(name string, status int, answer map[string]any) {
		t.Helper()
		if status != http.StatusConflict || at(answer, "error.code") != "STORAGE_NOT_LISTABLE" || at(answer, "error.details.protocol") != "azure_blob" || at(answer, "error.details.storage_id") != id {
			t.Fatalf("%s = %d %v, want STORAGE_NOT_LISTABLE", name, status, answer)
		}
		if message := at(answer, "error.message").(string); !strings.Contains(message, "media") || strings.Contains(message, "not byte order") || strings.Contains(message, "hierarchical namespace (") {
			t.Fatalf("%s message = %q, want the storage named and no lister's words", name, message)
		}
	}
	status, answer := serve(http.MethodGet, "/api/v1/storage/media/entries?source=live&path=deep/", "")
	wantNotListable("listEntries of a level swath does not answer", status, answer)

	walk.batches, walk.walkErr = nil, fmt.Errorf("%w: Azure Blob: account mediastore has a hierarchical namespace (Get Account Information); only flat accounts are listed", listing.ErrUnsupported)
	status, answer = serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/", `{}`)
	wantNotListable("refreshPath of a hierarchical namespace", status, answer)
	status, path := serve(http.MethodGet, "/api/v1/storage/media/path?path="+url.QueryEscape("shots/"), "")
	if status != http.StatusOK || at(path, "observation.subtree.size_bytes") != 14.0 {
		t.Fatalf("after the refusal the path reads %d %v, want the refresh before it", status, path)
	}

	status, receipt := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "clips/"}`)
	if status != http.StatusCreated || at(receipt, "refresh.outcome") != "failed" || at(receipt, "refresh.error.code") != "STORAGE_NOT_LISTABLE" || at(receipt, "registration.observation") != nil {
		t.Fatalf("registerPath of a hierarchical namespace = %d %v", status, receipt)
	}

	if len(opened) == 0 {
		t.Fatal("no lister was opened")
	}
	for _, bucket := range opened {
		if bucket.Provider != storage.BucketProviderAzure || bucket.Namespace != "mediastore" || bucket.Name != "images" {
			t.Fatalf("a lister was opened for %+v, want mediastore's container images", bucket)
		}
	}
	status, shown := serve(http.MethodGet, "/api/v1/storage/media", "")
	if status != http.StatusOK || at(shown, "live_listing") != true || strings.Contains(fmt.Sprint(shown), azureSecret) {
		t.Fatalf("getStorage = %d %v", status, shown)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	recordFiles, err := filepath.Glob(home.DatabasePath() + "*")
	if err != nil || len(recordFiles) == 0 {
		t.Fatalf("record files = %v, %v", recordFiles, err)
	}
	for _, name := range recordFiles {
		content, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(content, []byte(azureSecret)) {
			t.Fatalf("%s holds the environment's Azure credential", name)
		}
	}
}

// TestCreateInventoryListsAnAzureContainer lists an Azure container as any
// Bucket is listed: createInventory starts swath's listing of the
// container by its storage account, refusing a hierarchical namespace,
// without credentials when anonymous, and passes no credential of its
// own. The child records its arguments
// and ends, so no provider is contacted.
func TestCreateInventoryListsAnAzureContainer(t *testing.T) {
	arguments := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(recordArgumentsVariable, arguments)
	record := newListerRecord(t)
	createAzureTestContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/inventories", `{"anonymous": true}`)
	created, _ := answer["inventory"].(map[string]any)
	if status != http.StatusCreated || created["status"] != "pending" {
		t.Fatalf("createInventory of the Azure container = %d %v", status, answer)
	}
	record.waitFor(t, created["id"].(string), "completed", "failed", "interrupted", "cancelled")

	id := created["id"].(string)
	got := recordedListing(t, arguments)
	want := swathlist.Listing{Source: "az://fixtureacct/fixture-container", Output: id, Report: id + ".1.report.json", Anonymous: true, AzureRefuseHNS: true}
	if got != want {
		t.Fatalf("the listing document = %+v, want %+v", got, want)
	}
}

// TestAnAzureListingSwathRefusesForItsNamespaceIsNotListable ends an Azure
// container's listing as swath ends one it refuses before listing: a
// hierarchical namespace, or one swath cannot establish is flat, fails the
// inventory with the reason not_listable, even when an old checkpoint lets
// swath call its run resumable; a refusal of the same class and cause for
// the listing's options, or of an S3 Bucket's listing whose message holds
// the same words, stays configuration.
func TestAnAzureListingSwathRefusesForItsNamespaceIsNotListable(t *testing.T) {
	for _, test := range []struct {
		name      string
		s3        bool
		resumable bool
		message   string
		want      string
	}{
		{name: "hierarchical", message: "Azure Blob: account fixtureacct has a hierarchical namespace (Get Account Information); only flat accounts are listed", want: "not_listable"},
		{name: "untold", message: "Azure Blob: account fixtureacct: cannot establish that its namespace is flat (403); only flat accounts are listed (--azure-assume-flat asserts it)", want: "not_listable"},
		{name: "resumed", resumable: true, message: "Azure Blob: account fixtureacct has a hierarchical namespace (Get Account Information); only flat accounts are listed", want: "not_listable"},
		{name: "options", message: "the shared access signature names comp, a request parameter swath sets itself; give a SAS without it", want: "configuration"},
		{name: "S3 with the words", s3: true, message: "AWS_CA_BUNDLE: open /tmp/only flat accounts are listed.pem: no such file or directory", want: "configuration"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(recordArgumentsVariable, filepath.Join(t.TempDir(), "arguments"))
			t.Setenv(writeEndVariable, `{"end": {"status": 3, "class": "refused", "cause": "unsupported", "exit_code": 2, "resumable": `+fmt.Sprint(test.resumable)+`, "complete": false, "message": "`+test.message+`"}}`)
			record := newListerRecord(t)
			slug := "fixtureacct-fixture-container"
			if test.s3 {
				slug = "archive"
				status, created := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1"}}`)
				if status != http.StatusCreated {
					t.Fatalf("addStorage = %d %v", status, created)
				}
			} else {
				createAzureTestContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")
			}

			status, answer := record.serve(http.MethodPost, "/api/v1/storage/"+slug+"/inventories", `{"anonymous": true}`)
			created, _ := answer["inventory"].(map[string]any)
			if status != http.StatusCreated {
				t.Fatalf("createInventory of the Azure container = %d %v", status, answer)
			}

			ended := record.waitFor(t, created["id"].(string), "completed", "failed", "interrupted", "cancelled")
			failure, _ := ended["error"].(map[string]any)
			details, _ := failure["details"].(map[string]any)
			if ended["status"] != "failed" || failure["code"] != "LISTING_FAILED" || details["reason"] != test.want {
				t.Fatalf("the refused listing reads %v, want failed with LISTING_FAILED %s", ended, test.want)
			}
		})
	}
}

// TestAListingEndsBySwathsReason ends a listing whose child says swath's
// stable reason, with a class and cause that alone say nothing of it: the
// reason decides the inventory's end, matched with errors.Is, and an
// output in use by another run interrupts it.
func TestAListingEndsBySwathsReason(t *testing.T) {
	for _, test := range []struct {
		reason string
		status string
		want   string
	}{
		{reason: "source_denied", status: "failed", want: "access_denied"},
		{reason: "source_not_found", status: "failed", want: "not_found"},
		{reason: "usage", status: "failed", want: "configuration"},
		{reason: "output_in_use", status: "interrupted"},
	} {
		t.Run(test.reason, func(t *testing.T) {
			t.Setenv(recordArgumentsVariable, filepath.Join(t.TempDir(), "arguments"))
			t.Setenv(writeEndVariable, `{"end": {"status": 3, "class": "fatal", "exit_code": 1, "resumable": false, "complete": false, "reasons": ["`+test.reason+`"], "message": "refused"}}`)
			record := newListerRecord(t)
			createAzureTestContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

			status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/inventories", `{"anonymous": true}`)
			created, _ := answer["inventory"].(map[string]any)
			if status != http.StatusCreated {
				t.Fatalf("createInventory = %d %v", status, answer)
			}

			ended := record.waitFor(t, created["id"].(string), "completed", "failed", "interrupted", "cancelled")
			failure, _ := ended["error"].(map[string]any)
			details, _ := failure["details"].(map[string]any)
			if ended["status"] != test.status || (test.want != "" && details["reason"] != test.want) {
				t.Fatalf("the listing reads %v, want %s %s", ended, test.status, test.want)
			}
		})
	}
}

// TestARecoveredAzureListingSwathRefusedForItsNamespaceIsNotListable
// reopens a record whose server ended after swath wrote its refusal of an
// Azure container's namespace and before the inventory settled: the
// recovery fails it with the reason not_listable, whether or not swath
// called its run resumable, as the settlement through the original
// process does. An S3 Bucket's refusal whose message holds the same words
// stays configuration.
func TestARecoveredAzureListingSwathRefusedForItsNamespaceIsNotListable(t *testing.T) {
	const hierarchical = "Azure Blob: account fixtureacct has a hierarchical namespace (Get Account Information); only flat accounts are listed"
	for _, test := range []struct {
		name      string
		s3        bool
		resumable bool
		message   string
		want      string
	}{
		{name: "final", message: hierarchical, want: "not_listable"},
		{name: "resumable", resumable: true, message: hierarchical, want: "not_listable"},
		{name: "S3 with the words", s3: true, message: "AWS_CA_BUNDLE: open /tmp/only flat accounts are listed.pem: no such file or directory", want: "configuration"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newListerRecord(t)
			var storageID extid.StorageID
			if test.s3 {
				status, created := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1"}}`)
				if status != http.StatusCreated {
					t.Fatalf("addStorage = %d %v", status, created)
				}
				parsed, err := extid.ParseStorageID(created["storage"].(map[string]any)["id"].(string))
				if err != nil {
					t.Fatal(err)
				}
				storageID = parsed
			} else {
				storageID = createAzureTestContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")
			}

			id := recordRefusedListing(t, record, storageID, `{"outcome": {"status": "failed", "class": "refused", "cause": "unsupported", "exit_code": 2, "resumable": `+fmt.Sprint(test.resumable)+`, "error": "`+test.message+`"}}`)
			if err := record.closeRecord(); err != nil {
				t.Fatal(err)
			}
			reopened := openListerRecord(t, record.home, record.work)

			settled := reopened.inventory(t, id)
			failure, _ := settled["error"].(map[string]any)
			details, _ := failure["details"].(map[string]any)
			if settled["status"] != "failed" || failure["code"] != "LISTING_FAILED" || details["reason"] != test.want {
				t.Fatalf("the recovered listing reads %v, want failed with LISTING_FAILED %s", settled, test.want)
			}
		})
	}
}

// recordRefusedListing records a managed inventory of storageID running at
// its first attempt, with its folder, no lock and report as swath's report
// of that attempt: a listing whose server ended before it settled it.
func recordRefusedListing(t *testing.T, record *listerRecord, storageID extid.StorageID, report string) string {
	t.Helper()
	id, err := extid.NewPayload(time.Now(), strings.NewReader(strings.Repeat("x", 16)))
	if err != nil {
		t.Fatal(err)
	}
	files := swathlist.NewInventoryFiles(record.home.InventoriesDirectory(), storageID.String(), extid.NewInventoryID(id).String())
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.ReportPath(1), []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}

	_, created, err := record.backend.Store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: time.Now()})
	if err != nil || !created {
		t.Fatalf("record the listing: %v, %v", created, err)
	}
	if started, err := record.backend.Store.StartInventoryAttempt(t.Context(), id, 1, time.Now()); err != nil || !started {
		t.Fatalf("start its attempt: %v, %v", started, err)
	}
	return extid.NewInventoryID(id).String()
}

// recordArgumentsVariable makes this test binary, started as an inventory's
// listing child, write the listing document it read into the file the
// variable names, and end as a listing that failed, listing nothing.
const recordArgumentsVariable = "VARVE_TEST_RECORD_ARGUMENTS"

// writeEndVariable makes that child also write the variable's content as
// its end line, as a child says how its listing ended.
const writeEndVariable = "VARVE_TEST_WRITE_END"

func recordListing(file string, listing swathlist.Listing) int {
	document, err := json.Marshal(listing)
	if err == nil {
		err = os.WriteFile(file, document, 0o600)
	}
	if err != nil {
		fmt.Println(err)
	}

	if end := os.Getenv(writeEndVariable); end != "" {
		fmt.Fprintln(os.Stdout, end)
	}
	return 1
}

// recordedListing reads the listing document recordListing wrote in file.
func recordedListing(t *testing.T, file string) swathlist.Listing {
	t.Helper()
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the listing was not started: %v", err)
	}
	var listing swathlist.Listing
	if err := json.Unmarshal(content, &listing); err != nil {
		t.Fatal(err)
	}
	return listing
}

// TestRefreshAnAzureRootAnonymously lists an Azure container's root for
// refreshPath with anonymous true as createInventory does: the inventory
// is anonymous, and swath is started with --anonymous, so no credential of
// the server's environment reads the container.
func TestRefreshAnAzureRootAnonymously(t *testing.T) {
	arguments := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(recordArgumentsVariable, arguments)
	t.Setenv("AZURE_STORAGE_KEY", azureSecret)
	record := newListerRecord(t)
	createAzureTestContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/path/refresh?path=", `{"anonymous": true}`)
	started, _ := answer["inventory"].(map[string]any)
	if status != http.StatusAccepted || started["anonymous"] != true {
		t.Fatalf("refreshPath of the Azure root = %d %v, want 202 with an anonymous inventory", status, answer)
	}
	record.waitFor(t, started["id"].(string), "completed", "failed", "interrupted", "cancelled")

	if got := recordedListing(t, arguments); !got.Anonymous {
		t.Fatalf("the listing document = %+v, want anonymous", got)
	}
}
