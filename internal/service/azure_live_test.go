// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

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
	swathtest.AddAzureContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/inventories", `{"anonymous": true}`)
	created, _ := answer["inventory"].(map[string]any)
	if status != http.StatusCreated || created["status"] != "pending" {
		t.Fatalf("createInventory of the Azure container = %d %v", status, answer)
	}
	record.WaitFor(t, created["id"].(string), "completed", "failed", "interrupted", "canceled")

	id := created["id"].(string)
	got := recordedListing(t, arguments)
	want := swathlist.Listing{Source: "az://fixtureacct/fixture-container", Output: id, Report: id + ".1.report.json", Connection: &source.Options{Anonymous: true, Azure: source.AzureOptions{RefuseHNS: true}}}
	if !reflect.DeepEqual(got, want) {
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
				swathtest.AddAzureContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")
			}

			status, answer := record.serve(http.MethodPost, "/api/v1/storage/"+slug+"/inventories", `{"anonymous": true}`)
			created, _ := answer["inventory"].(map[string]any)
			if status != http.StatusCreated {
				t.Fatalf("createInventory of the Azure container = %d %v", status, answer)
			}

			ended := record.WaitFor(t, created["id"].(string), "completed", "failed", "interrupted", "canceled")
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
			swathtest.AddAzureContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

			status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/inventories", `{"anonymous": true}`)
			created, _ := answer["inventory"].(map[string]any)
			if status != http.StatusCreated {
				t.Fatalf("createInventory = %d %v", status, answer)
			}

			ended := record.WaitFor(t, created["id"].(string), "completed", "failed", "interrupted", "canceled")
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
				storageID = swathtest.AddAzureContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")
			}

			id := recordRefusedListing(t, record, storageID, `{"outcome": {"status": "failed", "class": "refused", "cause": "unsupported", "exit_code": 2, "resumable": `+fmt.Sprint(test.resumable)+`, "error": "`+test.message+`"}}`)
			if err := record.closeRecord(); err != nil {
				t.Fatal(err)
			}
			reopened := openListerRecord(t, record.home, record.work)

			settled := reopened.Inventory(t, id)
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

	_, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: time.Now()})
	if err != nil || !created {
		t.Fatalf("record the listing: %v, %v", created, err)
	}
	if started, err := record.store.StartInventoryAttempt(t.Context(), id, 1, time.Now()); err != nil || !started {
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
	t.Setenv("AZURE_STORAGE_KEY", swathtest.AzureSecret)
	record := newListerRecord(t)
	swathtest.AddAzureContainer(t, record.home.DatabasePath(), "fixtureacct", "fixture-container")

	status, answer := record.serve(http.MethodPost, "/api/v1/storage/fixtureacct-fixture-container/path/refresh?path=", `{"anonymous": true}`)
	started, _ := answer["inventory"].(map[string]any)
	if status != http.StatusAccepted || started["anonymous"] != true {
		t.Fatalf("refreshPath of the Azure root = %d %v, want 202 with an anonymous inventory", status, answer)
	}
	record.WaitFor(t, started["id"].(string), "completed", "failed", "interrupted", "canceled")

	if got := recordedListing(t, arguments); got.Connection == nil || !got.Connection.Anonymous {
		t.Fatalf("the listing document = %+v, want anonymous", got)
	}
}
