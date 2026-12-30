// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"database/sql"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

type namedRecord struct {
	swathtest.NamedRecord
}

func newNamedRecord(t *testing.T, whole bool) namedRecord {
	t.Helper()
	return namedRecord{NamedRecord: swathtest.NewNamedRecord(t, whole, openListerBackend)}
}

// bucket adds a Bucket that is listed from no provider, and answers its
// ID.
func (record namedRecord) bucket(t *testing.T) string {
	t.Helper()
	status, added := record.Serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}, "live_listing": false}`)
	if status != http.StatusCreated {
		t.Fatalf("add a Bucket = %d %v", status, added)
	}
	return swathtest.At(added, "storage.id").(string)
}

// refresh refreshes path of work from the listing named, with more
// members.
func (record namedRecord) refresh(path, inventory, more string) (int, map[string]any) {
	return record.refreshOf("work", path, `{"inventory_id": "`+inventory+`"`+more+`}`)
}

func (record namedRecord) refreshOf(storage, path, body string) (int, map[string]any) {
	return record.Serve(http.MethodPost, "/api/v1/storage/"+storage+"/path/refresh?path="+url.QueryEscape(path), body)
}

// TestRefreshFromAListingOfOnePrefix refreshes registered paths from a
// listing of one prefix named, through the production handler. The paths
// at and under the prefix get what it found, with its ID and the end of
// its listing; data/old, registered before it began, is absent; the
// folder at the prefix holds the figures of its result. A path beside
// the prefix or above it is refused as outside_prefix and nothing is
// published; the storage's selection is neither read nor changed.
func TestRefreshFromAListingOfOnePrefix(t *testing.T) {
	record := newNamedRecord(t, false)
	inventory := record.Listed

	status, body := record.refresh("data", record.Scoped, "")
	finished := swathtest.At(inventory, "result.listing_finished_at")
	if status != http.StatusOK || swathtest.At(body, "source") != "inventory" || swathtest.At(body, "inventory_id") != record.Scoped || swathtest.At(body, "updated_count") != 3.0 || swathtest.At(body, "unchanged_count") != 0.0 || swathtest.At(body, "observed_at") != finished {
		t.Fatalf("refresh data = %d %v", status, body)
	}
	data := swathtest.At(body, "registration.observation")
	if swathtest.At(data, "kind") != "directory" || swathtest.At(data, "coverage") != "full" || swathtest.At(data, "inventory_id") != record.Scoped || swathtest.At(data, "subtree.file_count") != 2.0 || swathtest.At(data, "subtree.size_bytes") != 5006.0 || swathtest.At(data, "subtree.allocated_bytes") != float64(swathtest.NamedAllocated) {
		t.Fatalf("data observation = %v, want the result %v", data, swathtest.At(inventory, "result"))
	}
	if sub := swathtest.At(record.Path(t, "data/sub"), "observation"); swathtest.At(sub, "subtree.file_count") != 1.0 || swathtest.At(sub, "subtree.size_bytes") != 5000.0 || swathtest.At(sub, "observed_at") != finished {
		t.Fatalf("data/sub observation = %v", sub)
	}
	if old := swathtest.At(record.Path(t, "data/old"), "observation"); swathtest.At(old, "kind") != "absent" || swathtest.At(old, "inventory_id") != record.Scoped {
		t.Fatalf("data/old observation = %v, want absent", old)
	}

	for _, path := range []string{"other", "data2"} {
		before := record.Snapshot(t, path)
		status, body := record.refresh(path, record.Scoped, "")
		if status != http.StatusConflict || swathtest.At(body, "error.code") != "INVENTORY_NOT_USABLE" || swathtest.At(body, "error.details.reason") != "outside_prefix" || swathtest.At(body, "error.details.scope_prefix") != "data" || swathtest.At(body, "error.details.path") != path || swathtest.At(body, "error.details.inventory_id") != record.Scoped {
			t.Fatalf("refresh %s = %d %v, want outside_prefix", path, status, body)
		}
		if after := record.Snapshot(t, path); after != before {
			t.Fatalf("%s after a refusal = %s, was %s", path, after, before)
		}
	}
	if selection := record.Selection(t); selection != nil {
		t.Fatalf("inventory in use = %v, want none", selection)
	}
}

// TestRefreshFromAFilteredImportNamed imports a copy of the newest
// listing, as one of the whole Filesystem that its maker filtered, not in
// use, and refreshes data from it by its ID: it publishes, truncated, and
// data/old, which the listing does not hold, keeps what it had rather
// than being made absent by it.
func TestRefreshFromAFilteredImportNamed(t *testing.T) {
	record := newNamedRecord(t, false)
	filtered := swathtest.Copy(t, record.Location)
	swathtest.EditManifest(t, filtered, func(manifest map[string]any) {
		extension := swathtest.Extension(manifest)
		extension["scope"] = map[string]any{"kind": "whole", "prefix": ""}
		coverage := extension["coverage"].(map[string]any)
		// Give the filtered copy a strictly later start than the existing full
		// observation so it is a newer listing rather than an equal-window
		// truncated copy (which full coverage supersedes).
		for _, field := range []string{"listing_started_at", "listing_finished_at"} {
			if raw, ok := coverage[field].(string); ok {
				parsed, err := time.Parse(time.RFC3339Nano, raw)
				if err != nil {
					t.Fatalf("parse %s: %v", field, err)
				}
				coverage[field] = parsed.Add(time.Second).Format(time.RFC3339Nano)
			}
		}
		coverage["filters"] = append(coverage["filters"].([]any), map[string]any{"filter": "min_size", "value": "1"})
	})
	status, imported := record.Lister.Importing(t, map[string]any{"location": filtered, "use": false})
	if status != http.StatusCreated || swathtest.At(imported, "inventory.result.coverage") != "truncated" {
		t.Fatalf("import the filtered listing = %d %v", status, imported)
	}
	inventory := swathtest.At(imported, "inventory.id").(string)
	old := record.Snapshot(t, "data/old")

	status, body := record.refresh("data", inventory, "")
	if status != http.StatusOK || swathtest.At(body, "inventory_id") != inventory || swathtest.At(body, "updated_count") != 2.0 {
		t.Fatalf("refresh data from the filtered import = %d %v", status, body)
	}
	if data := swathtest.At(body, "registration.observation"); swathtest.At(data, "kind") != "directory" || swathtest.At(data, "coverage") != "truncated" || swathtest.At(data, "inventory_id") != inventory {
		t.Fatalf("data observation = %v, want a truncated directory", data)
	}
	if sub := swathtest.At(record.Path(t, "data/sub"), "observation"); swathtest.At(sub, "coverage") != "truncated" || swathtest.At(sub, "inventory_id") != inventory {
		t.Fatalf("data/sub observation = %v, want it truncated", sub)
	}
	if after := record.Snapshot(t, "data/old"); after != old {
		t.Fatalf("data/old = %s, was %s: the listing did not reach it", after, old)
	}
	if selection := record.Selection(t); selection != nil {
		t.Fatalf("inventory in use = %v, want none", selection)
	}
}

// TestRefreshNamingAListingRefusesInTheContractsOrder checks the order
// of the refusals of a request that names its listing: the path before
// the listing, the three mistakes in their order before any other member,
// and the listing's own checks; an unreadable listing publishes nothing.
func TestRefreshNamingAListingRefusesInTheContractsOrder(t *testing.T) {
	record := newNamedRecord(t, false)
	missing := "inv_00000000000000000000"

	for _, refusal := range []struct {
		path, inventory, more string
		status                int
		code, field           string
	}{
		{"", record.Scoped, `, "max_entry_count": 1`, http.StatusBadRequest, "INVALID_REQUEST", "path"},
		{"nothing", missing, `, "source": "live"`, http.StatusNotFound, "PATH_NOT_REGISTERED", ""},
		{"data", record.Scoped, `, "source": "live"`, http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, `, "source": "live", "expected_inventory_id": "` + missing + `"`, http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, `, "expected_inventory_id": "` + missing + `", "anonymous": true`, http.StatusBadRequest, "INVALID_REQUEST", "expected_inventory_id"},
		{"data", missing, `, "max_entry_count": 1`, http.StatusBadRequest, "INVALID_REQUEST", "max_entry_count"},
		{"data", missing, `, "anonymous": false`, http.StatusBadRequest, "INVALID_REQUEST", "anonymous"},
		{"data", "bad", "", http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"nothing", "bad", "", http.StatusBadRequest, "INVALID_REQUEST", "inventory_id"},
		{"data", missing, "", http.StatusNotFound, "INVENTORY_NOT_FOUND", ""},
		{"other", record.Scoped, `, "require_full": true`, http.StatusConflict, "INVENTORY_NOT_USABLE", ""},
	} {
		status, body := record.refresh(refusal.path, refusal.inventory, refusal.more)
		if status != refusal.status || swathtest.At(body, "error.code") != refusal.code || refusal.field != "" && swathtest.At(body, "error.details.field") != refusal.field {
			t.Errorf("refresh %q %s%s = %d %v, want %s %s", refusal.path, refusal.inventory, refusal.more, status, body, refusal.code, refusal.field)
		}
	}

	status, body := record.refreshOf("nowhere", "data", `{"inventory_id": "bad"}`)
	if status != http.StatusBadRequest || swathtest.At(body, "error.code") != "INVALID_REQUEST" || swathtest.At(body, "error.details.field") != "inventory_id" {
		t.Fatalf("a malformed inventory_id on a storage that does not exist = %d %v", status, body)
	}

	bucket := record.bucket(t)
	if status, answer := record.Serve(http.MethodPost, "/api/v1/storage/"+bucket+"/paths", `{"path": "atlas/", "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register a Bucket's path = %d %v", status, answer)
	}
	status, body = record.refreshOf(bucket, "atlas/", `{"inventory_id": "`+record.Scoped+`", "source": "live"}`)
	if status != http.StatusBadRequest || swathtest.At(body, "error.details.field") != "inventory_id" {
		t.Fatalf("a Bucket's path naming a listing = %d %v", status, body)
	}

	// A manifest replaced at the listing's place is not the listing
	// recorded: unreadable, and nothing is published.
	before := record.Snapshot(t, "data")
	swathtest.ReencodeManifest(t, record.Location)
	status, body = record.refresh("data", record.Scoped, "")
	if status != http.StatusConflict || swathtest.At(body, "error.details.reason") != "unreadable" {
		t.Fatalf("refresh from a replaced manifest = %d %v", status, body)
	}
	if after := record.Snapshot(t, "data"); after != before {
		t.Fatalf("data after the refusal = %s, was %s", after, before)
	}

	// A listing whose row is not completed is refused as so.
	record.Exec(t, `UPDATE inventories SET `+teststorage.NoInventoryResult+`, status = 'failed', listing_error = '{"code":"LISTING_FAILED","details":{"reason":"unknown"}}' WHERE inventory_id = ?`, record.Scoped)
	status, body = record.refresh("data", record.Scoped, "")
	if status != http.StatusConflict || swathtest.At(body, "error.details.reason") != "not_completed" {
		t.Fatalf("refresh from a failed listing = %d %v", status, body)
	}
}

// TestANamedListingIsSettledBeforeItIsChecked names a listing whose row
// says it is still running, though no process carries it and its folder
// holds no attempt: the refresh settles it first, as interrupted, and is
// refused as not_completed by what settlement made it.
func TestANamedListingIsSettledBeforeItIsChecked(t *testing.T) {
	record := newNamedRecord(t, false)
	record.Exec(t, `UPDATE inventories SET `+teststorage.NoInventoryResult+`, status = 'running', finished_at = NULL WHERE inventory_id = ?`, record.Scoped)

	status, body := record.refresh("data", record.Scoped, "")
	if status != http.StatusConflict || swathtest.At(body, "error.details.reason") != "not_completed" {
		t.Fatalf("refresh from a listing whose process is gone = %d %v", status, body)
	}
	if settled := record.status(t); settled != "interrupted" {
		t.Fatalf("the listing is %s after the refresh, want it settled as interrupted", settled)
	}
}

// status is the status the scoped listing's row holds.
func (record namedRecord) status(t *testing.T) string {
	t.Helper()
	inventory, err := extid.ParseInventoryID(record.Scoped)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.Lister.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var status string
	if err := db.QueryRow(`SELECT status FROM inventories WHERE inventory_id = ?`, inventory.Payload[:]).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// TestAnInventoryPutInUseIsSettledBeforeItIsChecked puts in use a listing
// of the whole storage whose row says it is still running, though no
// process carries it and its folder holds no attempt: the update settles
// it first, as interrupted, and is refused as not_completed by what
// settlement made it.
func TestAnInventoryPutInUseIsSettledBeforeItIsChecked(t *testing.T) {
	record := newNamedRecord(t, false)
	// The completed row is visible before the worker releases ownership.
	if err := record.Lister.Backend.Lister.Close(t.Context()); err != nil {
		t.Fatalf("wait for the fixture lister to release ownership: %v", err)
	}
	record.Exec(t, `UPDATE inventories SET `+teststorage.NoInventoryResult+`, status = 'running', finished_at = NULL, scope_prefix = NULL WHERE inventory_id = ?`, record.Scoped)

	status, body := record.Serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+record.Scoped+`"}`)
	if status != http.StatusConflict || swathtest.At(body, "error.details.reason") != "not_completed" {
		t.Fatalf("put in use a listing whose process is gone = %d %v", status, body)
	}
	if settled := record.status(t); settled != "interrupted" {
		t.Fatalf("the listing is %s after the update, want it settled as interrupted", settled)
	}
}
