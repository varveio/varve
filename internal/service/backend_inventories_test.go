// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// wiredRecord is the handler the command line builds over a new record of
// its own, with that record's home.
type wiredRecord struct {
	swathtest.Wired
	backend server.Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store *sqlite.Store
	home  Home
}

// serving is Call for a helper that serves requests of any record.
func (record wiredRecord) serving(t *testing.T) func(method, target, body string) (int, map[string]any) {
	return func(method, target, body string) (int, map[string]any) {
		t.Helper()
		return record.Call(t, method, target, body)
	}
}

// newWiredRecord opens a new record composed with teststorage's cursor
// secret, so that a test may serve a Service of teststorage's beside the
// record's Explore.
func newWiredRecord(t *testing.T) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	_, backend, closeRecord, err := openCompositionWith(t.Context(), home, "test", teststorage.CursorSecret(), testOptions())
	if err != nil {
		t.Fatal(err)
	}
	backend.Service.SetPlacement(ownClient)
	return wireRecord(t, home, backend, closeRecord)
}

// newWiredRecordReading is newWiredRecord whose listing reads are built
// with options, as a host builds them.
func newWiredRecordReading(t *testing.T, options listingread.Options) wiredRecord {
	t.Helper()
	return newWiredRecordReadingWithLimits(t, options, nil)
}

func newWiredRecordReadingWithLimits(t *testing.T, options listingread.Options, scanFileLimit *int64) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeOverWithLimits(store, store, testMachine(), localfs.NewSource("test"), home, "test", newCursorSecret(), options, scanFileLimit)
	backend := record.backend()
	backend.Service.SetPlacement(ownClient)
	return wireRecord(t, home, backend, closeAfterListings(backend, record.close))
}

// wireRecord serves backend, over the record of home, which closeRecord
// closes when the test ends.
func wireRecord(t *testing.T, home Home, backend server.Backend, closeRecord func() error) wiredRecord {
	t.Helper()
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	return wiredRecord{Wired: swathtest.Wired{Handler: responsecheck.Handler(t, NewAPIHandler(backend))}, backend: backend, store: swathtest.RecordStore(t, backend), home: home}
}

// manifestDigest is the contract's digest of the listing's manifest.
func manifestDigest(t *testing.T, folder string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// folderBytes is every file under folder with its bytes.
func folderBytes(t *testing.T, folder string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestImportRecordsACopy imports the listing in a folder, and reads
// back what is recorded of it.
func TestImportRecordsACopy(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")
	listing := swathtest.GCSListing(t)
	before := folderBytes(t, listing)

	status, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": listing, "use": false})
	if status != http.StatusCreated || imported["created"] != true {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	inventory := imported["inventory"].(map[string]any)
	id, _ := inventory["id"].(string)
	if !strings.HasPrefix(id, "inv_") || inventory["created_at"].(string) > inventory["finished_at"].(string) {
		t.Fatalf("inventory = %v", inventory)
	}
	want := map[string]any{
		"id": id, "storage_id": storageID, "origin": "imported", "files_kept": "in_record", "refreshable": true,
		"imported_from": listing, "status": "completed",
		"analysis": nil, "in_use": false, "location": filepath.Join(record.home.InventoriesDirectory(), storageID, id), "scope_prefix": nil, "anonymous": false,
		"created_at": inventory["created_at"], "attempt": nil, "attempt_started_at": nil,
		"finished_at": inventory["finished_at"], "cancel_requested_at": nil, "resumable": false,
		"progress": nil, "error": nil, "use_error": nil, "deleted_inventory_ids": []any{},
		"result": map[string]any{
			"artifact_state":      "available",
			"coverage":            "full",
			"file_count":          float64(1109),
			"size_bytes":          float64(606685),
			"allocated_bytes":     nil,
			"unsized_files":       float64(0),
			"unmeasured_entries":  float64(0),
			"listing_started_at":  "2026-11-18T00:59:56.838354000Z",
			"listing_finished_at": "2026-11-18T00:59:56.869375000Z",
			"report":              nil,
			"current_through":     "2026-11-18T00:59:56.869375000Z",
			"manifest_digest":     manifestDigest(t, listing),
		},
	}
	if !reflect.DeepEqual(inventory, want) {
		t.Fatalf("inventory =\n%v\nwant\n%v", inventory, want)
	}

	// It reads back as it was answered, alone and in every list that holds it.
	status, got := record.Call(t, http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || !reflect.DeepEqual(got, inventory) {
		t.Fatalf("getInventory = %d %v", status, got)
	}
	for _, query := range []string{"", "storage=fixture-gcs", "storage=" + storageID, "status=completed"} {
		page := record.Inventories(t, query)
		if page["total"] != float64(1) || page["next_cursor"] != nil || !reflect.DeepEqual(page["items"], []any{inventory}) {
			t.Fatalf("listInventories %q = %v", query, page)
		}
	}
	if page := record.Inventories(t, "status=failed"); page["total"] != float64(0) || len(page["items"].([]any)) != 0 {
		t.Fatalf("listInventories failed = %v", page)
	}

	// The folder is the client's own.
	if after := folderBytes(t, listing); !reflect.DeepEqual(after, before) {
		t.Fatal("the import changed the listing's folder")
	}
}

func TestImportOfAFilesystemIsAListingOfItsRoot(t *testing.T) {
	record := newWiredRecord(t)
	created, root := v1Over(t, record.backend, record.home).InventoryFilesystem(t)
	work := created.ID

	status, answer := record.Importing(t, work, map[string]any{"location": swathtest.LocalAt(t, swathtest.LocalEntries, root+"-other"), "use": false})
	swathtest.WantImportFailed(t, "a listing of another root", status, answer, map[string]any{"reason": "other_storage"})
	status, answer = record.Importing(t, work, map[string]any{"location": swathtest.GCSListing(t), "use": false})
	swathtest.WantImportFailed(t, "a Bucket's listing", status, answer, map[string]any{"reason": "other_storage"})

	status, imported := record.Importing(t, work, map[string]any{"location": swathtest.LocalAt(t, swathtest.LocalEntries, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	// Six files of 129 bytes in all; the link's own length, that of the
	// path it holds, is no file's. The listing has no row for the root, so
	// the space on disk leaves out its blocks, as a refresh of the root does.
	result := imported["inventory"].(map[string]any)["result"].(map[string]any)
	if result["coverage"] != "full" || result["file_count"] != float64(6) || result["size_bytes"] != float64(129) ||
		result["allocated_bytes"] != float64(28672) || result["unsized_files"] != float64(0) || result["unmeasured_entries"] != float64(1) {
		t.Fatalf("result = %v", result)
	}
}

// A listing that left something out by its maker's choice is truncated,
// whatever else it says of itself.
func TestImportOfAListingWithExclusionsIsTruncated(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")
	excluded := swathtest.GCSListing(t)
	swathtest.EditManifest(t, excluded, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})

	status, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": excluded, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("commitInventory = %d %v", status, imported)
	}
	if result := imported["inventory"].(map[string]any)["result"].(map[string]any); result["coverage"] != "truncated" {
		t.Fatalf("result = %v", result)
	}
}

func TestImportRefusesByTheContractsOrder(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")
	outside := t.TempDir()
	noEnd := swathtest.GCSListing(t)
	swathtest.EditManifest(t, noEnd, func(manifest map[string]any) {
		delete(swathtest.Extension(manifest)["coverage"].(map[string]any), "listing_finished_at")
	})
	partOutside := swathtest.GCSListing(t)
	otherBucket := swathtest.GCSListing(t)
	swathtest.SetSourceBucket(t, otherBucket, "another-bucket")
	scoped := swathtest.GCSListing(t)
	swathtest.EditManifest(t, scoped, func(manifest map[string]any) {
		swathtest.Extension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": ""}
	})
	localListing := swathtest.LocalAt(t, swathtest.LocalEntries, "/")
	wrongDigest := "sha256:" + strings.Repeat("0", 64)

	for _, test := range []struct {
		name    string
		storage string
		members map[string]any
		status  int
		code    string
		details map[string]any
	}{
		{"an unknown storage before the location", "nothing", map[string]any{"location": "az://account/container/"}, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": "nothing"}},
		{"no location", "fixture-gcs", map[string]any{"use": false}, http.StatusBadRequest, "INVALID_REQUEST", nil},
		{"an unknown member", "fixture-gcs", map[string]any{"location": "/x", "origin": "imported"}, http.StatusBadRequest, "INVALID_REQUEST", nil},
		{"a member in another case", "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "USE": false}, http.StatusBadRequest, "INVALID_REQUEST", nil},
		{"a digest of another form", "fixture-gcs", map[string]any{"location": "/x", "manifest_digest": "9b2f"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "manifest_digest"}},
		{"an az:// URI with no container", "fixture-gcs", map[string]any{"location": "az://account/"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"an az:// URI of no form", "fixture-gcs", map[string]any{"location": "az://"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"a URI with no bucket", "fixture-gcs", map[string]any{"location": "gs:///listing/"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"a folder with no listing", "fixture-gcs", map[string]any{"location": t.TempDir(), "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"}},
		{"a listing without its end", "fixture-gcs", map[string]any{"location": noEnd, "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"}},
		{"a part linked from outside", "fixture-gcs", map[string]any{"location": partOutside, "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "not_a_regular_file", "part": "data/part-00000.parquet"}},
		{"another digest", "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "use": false, "manifest_digest": wrongDigest}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "digest_mismatch"}},
		{"another bucket", "fixture-gcs", map[string]any{"location": otherBucket, "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a Filesystem's listing", "fixture-gcs", map[string]any{"location": localListing, "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a listing of a prefix", "fixture-gcs", map[string]any{"location": scoped, "use": false}, http.StatusCreated, "INVALID_INVENTORY", map[string]any{"reason": "scoped"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "a part linked from outside" {
				part := filepath.Join(partOutside, "data", "part-00000.parquet")
				copied := filepath.Join(outside, "part.parquet")
				if err := os.Rename(part, copied); err != nil {
					t.Fatal(err)
				}
				testtemp.Symlink(t, copied, part)
			}

			status, answer := record.Importing(t, test.storage, test.members)
			failure := answer
			if test.code == "INVALID_INVENTORY" {
				swathtest.WantImportFailed(t, test.name, status, answer, test.details)
				failure = answer["inventory"].(map[string]any)
			} else {
				swathtest.WantError(t, test.name, status, answer, test.status, test.code, test.details)
			}
			message := failure["error"].(map[string]any)["message"].(string)
			// A refusal can echo the caller's location, including its temp directory.
			listingMessage := message
			if location, ok := test.members["location"].(string); ok {
				listingMessage = strings.ReplaceAll(message, location, " ")
			}
			if strings.Contains(listingMessage, "another-bucket") || strings.Contains(listingMessage, "swath") {
				t.Errorf("the message carries what the listing said: %q", message)
			}
		})
	}

	// Only a listing at fault recorded anything, and nothing left a copy.
	if all, failed := record.Inventories(t, ""), record.Inventories(t, "status=failed"); all["total"] != float64(7) || failed["total"] != float64(7) {
		t.Fatalf("listInventories = %v, want the 7 failed alone", all)
	}
	entries, err := os.ReadDir(filepath.Join(record.home.InventoriesDirectory(), storageID))
	if err != nil && !os.IsNotExist(err) || len(entries) != 0 {
		t.Fatalf("Varve's inventories folder holds %v (%v)", entries, err)
	}
}

// TestALocationTheServerDoesNotTake fails the import of each such address by its
// text alone, as not_a_listing, and cleans none into another
// (api/v1/spec/api/commitInventory.md#an-address-the-server-takes).
func TestALocationTheServerDoesNotTake(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")

	for _, location := range []string{
		"gs://fixture-gcs/a/../",
		"gs://fixture-gcs/archive//",
		"gs://fixture-gcs/./",
		"s3://Fixture-gcs/archive/",
		"gs://fixture%gcs/archive/",
		"az://Account/container/archive/",
		"az://account/Container/archive/",
		`gs://fixture-gcs/archive\2026/`,
		"gs://fixture-gcs/archive\x01/",
		"gs://fixture-gcs/archive\x7f/",
	} {
		status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
		swathtest.WantImportFailed(t, location, status, answer, map[string]any{"reason": "not_a_listing", "storage_id": storageID, "location": location})
	}
	if page := record.Inventories(t, "status=completed"); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
}

func TestListInventoriesPagesNewestFirst(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")
	var ids []string
	var previous time.Time
	for range 3 {
		// Give each import a distinct created_at even on a coarse clock.
		for !time.Now().After(previous) {
			time.Sleep(time.Millisecond)
		}

		status, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "use": false})
		if status != http.StatusCreated {
			t.Fatalf("commitInventory = %d %v", status, imported)
		}
		inventory := imported["inventory"].(map[string]any)
		ids = append(ids, inventory["id"].(string))
		var err error
		previous, err = time.Parse(time.RFC3339Nano, inventory["created_at"].(string))
		if err != nil {
			t.Fatal(err)
		}
	}

	var listed []string
	cursor := ""
	for {
		query := "limit=2"
		if cursor != "" {
			query += "&cursor=" + url.QueryEscape(cursor)
		}
		page := record.Inventories(t, query)
		if page["total"] != float64(3) {
			t.Fatalf("page = %v", page)
		}
		for _, item := range page["items"].([]any) {
			listed = append(listed, item.(map[string]any)["id"].(string))
		}
		next, _ := page["next_cursor"].(string)
		if next == "" {
			break
		}
		cursor = next
	}
	if want := []string{ids[2], ids[1], ids[0]}; !reflect.DeepEqual(listed, want) {
		t.Fatalf("listed %v, want newest first %v", listed, want)
	}

	// A cursor is valid only with the request that issued it.
	first := record.Inventories(t, "limit=1")
	next := url.QueryEscape(first["next_cursor"].(string))
	status, answer := record.Call(t, http.MethodGet, "/api/v1/inventories?limit=2&cursor="+next, "")
	swathtest.WantError(t, "another limit", status, answer, http.StatusBadRequest, "INVALID_CURSOR", nil)
	status, answer = record.Call(t, http.MethodGet, "/api/v1/inventories?limit=1&status=completed&cursor="+next, "")
	swathtest.WantError(t, "another filter", status, answer, http.StatusBadRequest, "INVALID_CURSOR", nil)
}

func TestInventoryReadsRefuseWhatNamesNone(t *testing.T) {
	record := newWiredRecord(t)
	for _, name := range []string{"inv_d6jd41gfctc5g3p2m7j0", "archive", "INV_D6JD41GFCTC5G3P2M7J0"} {
		status, answer := record.Call(t, http.MethodGet, "/api/v1/inventories/"+name, "")
		swathtest.WantError(t, "getInventory "+name, status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", map[string]any{"inventory": name})
	}

	status, answer := record.Call(t, http.MethodGet, "/api/v1/inventories?storage=nothing", "")
	swathtest.WantError(t, "listInventories of no storage", status, answer, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": "nothing"})
	status, answer = record.Call(t, http.MethodGet, "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg", "")
	swathtest.WantError(t, "listInventories of no storage ID", status, answer, http.StatusNotFound, "STORAGE_NOT_FOUND", nil)
	status, answer = record.Call(t, http.MethodGet, "/api/v1/inventories?status=done", "")
	swathtest.WantError(t, "listInventories of no status", status, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "status"})
}

// An external inventory is answered unchanged by cancelInventory and
// refused by resumeInventory, whose reason is its status.
func TestAnExternalInventoryIsNeitherCanceledNorResumed(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")
	_, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "use": false})
	id := imported["inventory"].(map[string]any)["id"].(string)

	status, answer := record.Call(t, http.MethodPost, "/api/v1/inventories/"+id+"/cancel", "")
	inventory := inventoryFromChange(t, status, answer, false)
	cancelRequestedAt, hasCancelRequestedAt := inventory["cancel_requested_at"]
	if inventory["status"] != "completed" || !hasCancelRequestedAt || cancelRequestedAt != nil {
		t.Fatalf("cancelInventory of an external inventory = %d %v", status, answer)
	}
	status, answer = record.Call(t, http.MethodPost, "/api/v1/inventories/"+id+"/resume", "")
	swathtest.WantError(t, "resumeInventory of an external inventory", status, answer, http.StatusConflict, "INVENTORY_NOT_RESUMABLE", map[string]any{"inventory_id": id, "status": "completed", "reason": "status"})
	status, answer = record.Call(t, http.MethodPost, "/api/v1/inventories/inv_dc46f7nsj62t4oh4oing/cancel", "")
	swathtest.WantError(t, "cancelInventory of no inventory", status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", nil)
	if page := record.Inventories(t, ""); page["total"] != float64(1) {
		t.Fatalf("listInventories = %v", page)
	}
}
