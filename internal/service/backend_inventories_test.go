// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// wiredRecord is the handler the command line builds over a new record of
// its own, with that record's home.
type wiredRecord struct {
	handler http.Handler
	backend server.Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store *sqlite.Store
	home  Home
	// limits are the listingLimits of the record's composition.
	limits *listingLimits
}

// newWiredRecord opens a new record composed with teststorage's cursor
// secret, so that a test may serve a Service of teststorage's beside the
// record's Explore.
func newWiredRecord(t *testing.T) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	composed, backend, closeRecord, err := openComposition(t.Context(), home, "test", teststorage.CursorSecret())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	return wiredRecord{handler: responsecheck.Handler(t, NewAPIHandler(backend)), backend: backend, store: recordStore(t, backend), home: home, limits: composed.limits}
}

// call sends one request and decodes the answer's JSON object.
func (record wiredRecord) call(t *testing.T, method, target, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(method, target, nil)
	if body != "" {
		request = httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
	}
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)

	var answer map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s: %d %q: %v", method, target, response.Code, response.Body, err)
	}
	return response.Code, answer
}

// importing posts an import of location into storage.
func (record wiredRecord) importing(t *testing.T, storage string, members map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	return record.call(t, http.MethodPost, "/api/v1/storage/"+storage+"/inventories/import", string(body))
}

// inventories lists the inventories query selects.
func (record wiredRecord) inventories(t *testing.T, query string) map[string]any {
	t.Helper()
	status, page := record.call(t, http.MethodGet, "/api/v1/inventories?"+query, "")
	if status != http.StatusOK {
		t.Fatalf("listInventories %s = %d %v", query, status, page)
	}
	return page
}

// addGCSBucket records the Cloud Storage bucket name, whose slug is its
// name. Nothing is asked of Google.
func (record wiredRecord) addGCSBucket(t *testing.T, name string) string {
	t.Helper()
	status, created := record.call(t, http.MethodPost, "/api/v1/storage", `{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "`+name+`"}}`)
	if status != http.StatusCreated {
		t.Fatalf("createStorage = %d %v", status, created)
	}
	return created["storage"].(map[string]any)["id"].(string)
}

// gcsListing is a copy of the committed listing of the bucket fixture-gcs,
// in a folder of its own.
func gcsListing(t *testing.T) string {
	t.Helper()
	return copySwathTestDataset(t, swathFixture(t, gcsFixture))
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

func wantError(t *testing.T, what string, status int, answer map[string]any, wantStatus int, code string, details map[string]any) {
	t.Helper()
	failure, _ := answer["error"].(map[string]any)
	if status != wantStatus || failure == nil || failure["code"] != code {
		t.Fatalf("%s = %d %v, want %d %s", what, status, answer, wantStatus, code)
	}
	got, _ := failure["details"].(map[string]any)
	for key, want := range details {
		if got[key] != want {
			t.Errorf("%s: details.%s = %v, want %v (%v)", what, key, got[key], want, got)
		}
	}
}

func TestImportInventoryRecordsAListingWhereItIs(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.addGCSBucket(t, "fixture-gcs")
	listing := gcsListing(t)
	before := folderBytes(t, listing)

	status, imported := record.importing(t, "fixture-gcs", map[string]any{"location": listing + "/./", "use": false})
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
	status, again := record.importing(t, storageID, map[string]any{"location": listing + "/", "use": false, "expected_manifest_digest": manifestDigest(t, listing)})
	if status != http.StatusOK || again["created"] != false || !reflect.DeepEqual(again["inventory"], inventory) {
		t.Fatalf("repeat = %d %v", status, again)
	}

	// It reads back as it was answered, alone and in every list that holds it.
	status, got := record.call(t, http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || !reflect.DeepEqual(got, inventory) {
		t.Fatalf("getInventory = %d %v", status, got)
	}
	for _, query := range []string{"", "storage=fixture-gcs", "storage=" + storageID, "status=completed"} {
		page := record.inventories(t, query)
		if page["total"] != float64(1) || page["next_cursor"] != nil || !reflect.DeepEqual(page["items"], []any{inventory}) {
			t.Fatalf("listInventories %q = %v", query, page)
		}
	}
	if page := record.inventories(t, "status=failed"); page["total"] != float64(0) || len(page["items"].([]any)) != 0 {
		t.Fatalf("listInventories failed = %v", page)
	}

	// Varve read the listing and wrote nothing beside it.
	if after := folderBytes(t, listing); !reflect.DeepEqual(after, before) {
		t.Fatal("the import changed the listing's folder")
	}
}

func TestImportInventoryOfAFilesystemIsAListingOfItsRoot(t *testing.T) {
	record := newWiredRecord(t)
	created, root := v1Over(t, record.backend, record.home).inventoryFilesystem(t)
	work := created.ID

	status, answer := record.importing(t, work, map[string]any{"location": localDatasetAt(t, localFixture, root+"-other"), "use": false})
	wantError(t, "a listing of another root", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"})
	status, answer = record.importing(t, work, map[string]any{"location": gcsListing(t), "use": false})
	wantError(t, "a Bucket's listing", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"})

	status, imported := record.importing(t, work, map[string]any{"location": localDatasetAt(t, localFixture, root), "use": false})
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
	record.addGCSBucket(t, "fixture-gcs")
	excluded := gcsListing(t)
	editManifest(t, excluded, func(manifest map[string]any) {
		swathExtension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})

	status, imported := record.importing(t, "fixture-gcs", map[string]any{"location": excluded, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	if result := imported["inventory"].(map[string]any)["result"].(map[string]any); result["coverage"] != "truncated" {
		t.Fatalf("result = %v", result)
	}
}

func TestImportInventoryRefusesByTheContractsOrder(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.addGCSBucket(t, "fixture-gcs")
	varveInventories := record.home.InventoriesDirectory()
	if err := os.MkdirAll(filepath.Join(varveInventories, storageID), 0o700); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	linkedIn := filepath.Join(outside, "linked")
	linkedOut := filepath.Join(outside, "linked-out")

	noEnd := gcsListing(t)
	editManifest(t, noEnd, func(manifest map[string]any) {
		delete(swathExtension(manifest)["coverage"].(map[string]any), "listing_finished_at")
	})
	partOutside := gcsListing(t)
	otherBucket := gcsListing(t)
	setSwathSourceBucket(t, otherBucket, "another-bucket")
	scoped := gcsListing(t)
	editManifest(t, scoped, func(manifest map[string]any) {
		swathExtension(manifest)["scope"] = map[string]any{"kind": "prefix", "prefix": ""}
	})
	localListing := localDatasetAt(t, localFixture, "/")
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
		{"a member in another case", "fixture-gcs", map[string]any{"location": gcsListing(t), "USE": false}, http.StatusBadRequest, "INVALID_REQUEST", nil},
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
		{"another digest", "fixture-gcs", map[string]any{"location": gcsListing(t), "use": false, "expected_manifest_digest": wrongDigest}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "digest_mismatch"}},
		{"another bucket", "fixture-gcs", map[string]any{"location": otherBucket, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a Filesystem's listing", "fixture-gcs", map[string]any{"location": localListing, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "other_storage"}},
		{"a listing of a prefix", "fixture-gcs", map[string]any{"location": scoped, "use": false}, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "scoped"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			switch test.name {
			case "a link into Varve's own folder":
				testtemp.DirectoryLink(t, filepath.Join(varveInventories, storageID), linkedIn)
			case "a link to a listing elsewhere":
				testtemp.DirectoryLink(t, gcsListing(t), linkedOut)
			case "a part linked from outside":
				part := filepath.Join(partOutside, "data", "part-00000.parquet")
				copied := filepath.Join(outside, "part.parquet")
				if err := os.Rename(part, copied); err != nil {
					t.Fatal(err)
				}
				testtemp.Symlink(t, copied, part)
			}

			status, answer := record.importing(t, test.storage, test.members)
			wantError(t, test.name, status, answer, test.status, test.code, test.details)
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
	if page := record.inventories(t, ""); page["total"] != float64(0) {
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
	storageID := record.addGCSBucket(t, "fixture-gcs")

	for _, location := range []string{"gs://fixture-gcs/a/../", "gs://fixture-gcs/archive//", "gs://fixture-gcs/./"} {
		status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
		wantError(t, location, status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing", "storage_id": storageID, "location": location})
	}
	if page := record.inventories(t, ""); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
}

func TestListInventoriesPagesNewestFirst(t *testing.T) {
	record := newWiredRecord(t)
	record.addGCSBucket(t, "fixture-gcs")
	var ids []string
	var previous time.Time
	for range 3 {
		// Give each import a distinct created_at even on a coarse clock.
		for !time.Now().After(previous) {
			time.Sleep(time.Millisecond)
		}

		status, imported := record.importing(t, "fixture-gcs", map[string]any{"location": gcsListing(t), "use": false})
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
		page := record.inventories(t, query)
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
	first := record.inventories(t, "limit=1")
	next := url.QueryEscape(first["next_cursor"].(string))
	status, answer := record.call(t, http.MethodGet, "/api/v1/inventories?limit=2&cursor="+next, "")
	wantError(t, "another limit", status, answer, http.StatusBadRequest, "INVALID_CURSOR", nil)
	status, answer = record.call(t, http.MethodGet, "/api/v1/inventories?limit=1&status=completed&cursor="+next, "")
	wantError(t, "another filter", status, answer, http.StatusBadRequest, "INVALID_CURSOR", nil)
}

func TestInventoryReadsRefuseWhatNamesNone(t *testing.T) {
	record := newWiredRecord(t)
	for _, name := range []string{"inv_d6jd41gfctc5g3p2m7j0", "archive", "INV_D6JD41GFCTC5G3P2M7J0"} {
		status, answer := record.call(t, http.MethodGet, "/api/v1/inventories/"+name, "")
		wantError(t, "getInventory "+name, status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", map[string]any{"inventory": name})
	}

	status, answer := record.call(t, http.MethodGet, "/api/v1/inventories?storage=nothing", "")
	wantError(t, "listInventories of no storage", status, answer, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": "nothing"})
	status, answer = record.call(t, http.MethodGet, "/api/v1/inventories?storage=bk_d6jc2u0fctc5g3p2m7hg", "")
	wantError(t, "listInventories of no storage ID", status, answer, http.StatusNotFound, "STORAGE_NOT_FOUND", nil)
	status, answer = record.call(t, http.MethodGet, "/api/v1/inventories?status=done", "")
	wantError(t, "listInventories of no status", status, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "status"})
}

// An external inventory is answered unchanged by cancelInventory and
// refused by resumeInventory, whose reason is its status.
func TestAnExternalInventoryIsNeitherCanceledNorResumed(t *testing.T) {
	record := newWiredRecord(t)
	record.addGCSBucket(t, "fixture-gcs")
	_, imported := record.importing(t, "fixture-gcs", map[string]any{"location": gcsListing(t), "use": false})
	id := imported["inventory"].(map[string]any)["id"].(string)

	status, answer := record.call(t, http.MethodPost, "/api/v1/inventories/"+id+"/cancel", "")
	inventory := inventoryFromChange(t, status, answer, false)
	cancelRequestedAt, hasCancelRequestedAt := inventory["cancel_requested_at"]
	if inventory["status"] != "completed" || !hasCancelRequestedAt || cancelRequestedAt != nil {
		t.Fatalf("cancelInventory of an external inventory = %d %v", status, answer)
	}
	status, answer = record.call(t, http.MethodPost, "/api/v1/inventories/"+id+"/resume", "")
	wantError(t, "resumeInventory of an external inventory", status, answer, http.StatusConflict, "INVENTORY_NOT_RESUMABLE", map[string]any{"inventory_id": id, "status": "completed", "reason": "status"})
	status, answer = record.call(t, http.MethodPost, "/api/v1/inventories/inv_dc46f7nsj62t4oh4oing/cancel", "")
	wantError(t, "cancelInventory of no inventory", status, answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", nil)
	if page := record.inventories(t, ""); page["total"] != float64(1) {
		t.Fatalf("listInventories = %v", page)
	}
}

// The listing in the record's home is never read as external, even when
// a request names it through a path that only reaches it after "..".
func TestImportInventoryCleansTheLocationAsText(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.addGCSBucket(t, "fixture-gcs")
	inside := filepath.Join(record.home.InventoriesDirectory(), storageID, "copy")
	if err := os.MkdirAll(filepath.Dir(inside), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(inside, os.DirFS(swathFixture(t, gcsFixture))); err != nil {
		t.Fatal(err)
	}

	spelled := filepath.Join(string(record.home), "elsewhere") + "/../inventories/" + storageID + "/copy"
	status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": spelled, "use": false})
	wantError(t, "importInventory", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store", "location": inside})
	if !bytes.Contains([]byte(answer["error"].(map[string]any)["message"].(string)), []byte("Varve")) {
		t.Errorf("message = %v", answer)
	}
}
