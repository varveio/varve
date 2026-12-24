// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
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

// newWiredRecord opens a new record composed with teststorage's cursor
// secret, so that a test may serve a Service of teststorage's beside the
// record's Explore.
func newWiredRecord(t *testing.T) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	_, backend, closeRecord, err := openComposition(t.Context(), home, "test", teststorage.CursorSecret())
	if err != nil {
		t.Fatal(err)
	}
	return wireRecord(t, home, backend, closeRecord)
}

// newWiredRecordReading is newWiredRecord whose listing reads are built
// with options.
func newWiredRecordReading(t *testing.T, options listingread.Options) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeOver(store, store, thisMachine(), localfs.NewSource("test"), home, "test", newCursorSecret(), options)
	backend := record.backend()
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

func TestImportInventoryRecordsAListingWhereItIs(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")
	listing := swathtest.GCSListing(t)
	before := folderBytes(t, listing)

	status, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": listing + "/./", "use": false})
	if status != http.StatusCreated || imported["created"] != true {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	inventory := imported["inventory"].(map[string]any)
	id, _ := inventory["id"].(string)
	if !strings.HasPrefix(id, "inv_") || inventory["created_at"] != inventory["finished_at"] {
		t.Fatalf("inventory = %v", inventory)
	}
	want := map[string]any{
		"id": id, "storage_id": storageID, "ownership": "external", "status": "completed",
		"in_use": false, "location": listing, "scope_prefix": nil, "anonymous": false,
		"created_at": inventory["created_at"], "attempt": nil, "attempt_started_at": nil,
		"finished_at": inventory["created_at"], "cancel_requested_at": nil, "resumable": false,
		"progress": nil, "error": nil, "use_error": nil,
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
			"manifest_digest":     manifestDigest(t, listing),
		},
	}
	if !reflect.DeepEqual(inventory, want) {
		t.Fatalf("inventory =\n%v\nwant\n%v", inventory, want)
	}

	// A repeat, spelled with a slash at its end, is the same inventory.
	status, again := record.Importing(t, storageID, map[string]any{"location": listing + "/", "use": false, "expected_manifest_digest": manifestDigest(t, listing)})
	if status != http.StatusOK || again["created"] != false || !reflect.DeepEqual(again["inventory"], inventory) {
		t.Fatalf("repeat = %d %v", status, again)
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

	// Varve read the listing and wrote nothing beside it.
	if after := folderBytes(t, listing); !reflect.DeepEqual(after, before) {
		t.Fatal("the import changed the listing's folder")
	}
}

func TestImportInventoryOfAFilesystemIsAListingOfItsRoot(t *testing.T) {
	record := newWiredRecord(t)
	created, root := v1Over(t, record.backend, record.home).InventoryFilesystem(t)
	work := created.ID

	status, answer := record.Importing(t, work, map[string]any{"location": swathtest.LocalAt(t, swathtest.LocalEntries, root+"-other"), "use": false})
	swathtest.WantError(t, "a listing of another root", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"})
	status, answer = record.Importing(t, work, map[string]any{"location": swathtest.GCSListing(t), "use": false})
	swathtest.WantError(t, "a Bucket's listing", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"})

	status, imported := record.Importing(t, work, map[string]any{"location": swathtest.LocalAt(t, swathtest.LocalEntries, root), "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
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
func TestImportInventoryOfAListingWithExclusionsIsTruncated(t *testing.T) {
	record := newWiredRecord(t)
	record.AddGCSBucket(t, "fixture-gcs")
	excluded := swathtest.GCSListing(t)
	swathtest.EditManifest(t, excluded, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})

	status, imported := record.Importing(t, "fixture-gcs", map[string]any{"location": excluded, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	if result := imported["inventory"].(map[string]any)["result"].(map[string]any); result["coverage"] != "truncated" {
		t.Fatalf("result = %v", result)
	}
}

func TestImportInventoryRefusesByTheContractsOrder(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")
	varveInventories := record.home.InventoriesDirectory()
	if err := os.MkdirAll(filepath.Join(varveInventories, storageID), 0o700); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	linkedIn := filepath.Join(outside, "linked")
	linkedOut := filepath.Join(outside, "linked-out")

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
		{"an unknown member", "fixture-gcs", map[string]any{"location": "/x", "ownership": "external"}, http.StatusBadRequest, "INVALID_REQUEST", nil},
		{"a member in another case", "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "USE": false}, http.StatusBadRequest, "INVALID_REQUEST", nil},
		{"a digest of another form", "fixture-gcs", map[string]any{"location": "/x", "expected_manifest_digest": "9b2f"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "expected_manifest_digest"}},
		{"an az:// URI with no container", "fixture-gcs", map[string]any{"location": "az://account/"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"an az:// URI of no form", "fixture-gcs", map[string]any{"location": "az://"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"a relative path", "fixture-gcs", map[string]any{"location": "listings/fixture"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"a URI with no bucket", "fixture-gcs", map[string]any{"location": "gs:///listing/"}, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "location"}},
		{"Varve's own folder", "fixture-gcs", map[string]any{"location": varveInventories, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store", "storage_id": storageID, "location": varveInventories}},
		{"a link into Varve's own folder", "fixture-gcs", map[string]any{"location": linkedIn, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store"}},
		{"a link to a listing elsewhere", "fixture-gcs", map[string]any{"location": linkedOut, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing", "location": linkedOut}},
		{"a folder with no listing", "fixture-gcs", map[string]any{"location": t.TempDir(), "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"}},
		{"a listing without its end", "fixture-gcs", map[string]any{"location": noEnd, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"}},
		{"a part linked from outside", "fixture-gcs", map[string]any{"location": partOutside, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"}},
		{"another digest", "fixture-gcs", map[string]any{"location": swathtest.GCSListing(t), "use": false, "expected_manifest_digest": wrongDigest}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "digest_mismatch"}},
		{"another bucket", "fixture-gcs", map[string]any{"location": otherBucket, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a Filesystem's listing", "fixture-gcs", map[string]any{"location": localListing, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a listing of a prefix", "fixture-gcs", map[string]any{"location": scoped, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "scoped"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			switch test.name {
			case "a link into Varve's own folder":
				testtemp.DirectoryLink(t, filepath.Join(varveInventories, storageID), linkedIn)
			case "a link to a listing elsewhere":
				testtemp.DirectoryLink(t, swathtest.GCSListing(t), linkedOut)
			case "a part linked from outside":
				part := filepath.Join(partOutside, "data", "part-00000.parquet")
				copied := filepath.Join(outside, "part.parquet")
				if err := os.Rename(part, copied); err != nil {
					t.Fatal(err)
				}
				testtemp.Symlink(t, copied, part)
			}

			status, answer := record.Importing(t, test.storage, test.members)
			swathtest.WantError(t, test.name, status, answer, test.status, test.code, test.details)
			message := answer["error"].(map[string]any)["message"].(string)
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

	// No refusal recorded anything, nor wrote into Varve's folder.
	if page := record.Inventories(t, ""); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
	entries, err := os.ReadDir(filepath.Join(varveInventories, storageID))
	if err != nil || len(entries) != 0 {
		t.Fatalf("Varve's inventories folder holds %v (%v)", entries, err)
	}
}

// Known limit, not the contract: a listing at a literal key prefix with
// a "." or ".." segment or an empty one is the contract's to import, its
// manifest the object of that exact key, but swath's objfile.ParseLocation
// refuses such a prefix before anything is asked of the store, so the
// import answers not_a_listing. This test pins that answer until the
// reader keeps literal keys; it then becomes a test of the exact key read.
func TestImportInventoryOfALiteralKeyPrefixIsAKnownLimit(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")

	for _, location := range []string{"gs://fixture-gcs/a/../", "gs://fixture-gcs/archive//", "gs://fixture-gcs/./"} {
		status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
		swathtest.WantError(t, location, status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing", "storage_id": storageID, "location": location})
	}
	if page := record.Inventories(t, ""); page["total"] != float64(0) {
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
			t.Fatalf("importInventory = %d %v", status, imported)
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

// The listing in the record's home is never read as external, even when
// a request names it through a path that only reaches it after "..".
func TestImportInventoryCleansTheLocationAsText(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.AddGCSBucket(t, "fixture-gcs")
	inside := filepath.Join(record.home.InventoriesDirectory(), storageID, "copy")
	if err := os.MkdirAll(filepath.Dir(inside), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(inside, os.DirFS(swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	spelled := filepath.Join(string(record.home), "elsewhere") + "/../inventories/" + storageID + "/copy"
	status, answer := record.Importing(t, "fixture-gcs", map[string]any{"location": spelled, "use": false})
	swathtest.WantError(t, "importInventory", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store", "location": inside})
	if !bytes.Contains([]byte(answer["error"].(map[string]any)["message"].(string)), []byte("Varve")) {
		t.Errorf("message = %v", answer)
	}
}
