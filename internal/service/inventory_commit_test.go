// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestCommitCopiesAListing commits a listing by each kind of drop-off and of
// each origin: the copy is the inventory in use, the drop-off's files go, and
// the client's own stay.
func TestCommitCopiesAListing(t *testing.T) {
	for _, test := range []struct{ kind, origin, from string }{
		{"upload", "client", ""},
		{"server_folder", "client", ""},
		{"upload", "imported", ""},
		{"server_folder", "imported", "/archive/2026-11-20"},
	} {
		t.Run(test.kind+" "+test.origin, func(t *testing.T) {
			fixture := newCommitFixture(t)
			listing := fixture.list(t)
			before := folderBytes(t, listing)
			at := fixture.drop(t, "scratch", test.kind, test.origin, listing)
			more, from := map[string]any{}, any(nil)
			if test.from != "" {
				more["imported_from"], from = test.from, test.from
			}
			inventory := committed(t, fixture.record.Handler, at, more, true)

			id := inventory["id"].(string)
			for name, want := range map[string]any{
				"origin": test.origin, "files_kept": "in_record", "refreshable": true, "imported_from": from, "in_use": true,
				"use_error": nil, "scope_prefix": nil, "status": "completed", "storage_id": fixture.id,
				"location": filepath.Join(string(fixture.record.home), "inventories", fixture.id, id),
			} {
				if inventory[name] != want {
					t.Errorf("%s = %v, want %v", name, inventory[name], want)
				}
			}
			result := inventory["result"].(map[string]any)
			if result["coverage"] != "full" || result["file_count"] != 2.0 || result["manifest_digest"] != at.digest {
				t.Errorf("result = %v, want 2 files in full", result)
			}
			// The manifest and what it names, and none of the lister's other files.
			for path, content := range folderBytes(t, inventory["location"].(string)) {
				name, _ := filepath.Rel(inventory["location"].(string), path)
				if name = filepath.ToSlash(name); name != "manifest.json" && name != onePart || content != before[filepath.Join(listing, name)] {
					t.Errorf("the copy has %s, which is not the listing's", name)
				}
			}
			if after := folderBytes(t, listing); !maps.Equal(after, before) {
				t.Error("the client's own files changed")
			}
			if files := fixture.dropOffFiles(t); len(files) != 0 {
				t.Errorf("the drop-off still has %q", files)
			}
			if left := fixture.left(t, fixture.id); !slices.Equal(left, []string{id, id + ".owner"}) {
				t.Errorf("the storage's folder holds %q", left)
			}
		})
	}
}

// TestCommitAgain commits a handle again, over a record opened again too. It
// answers its own inventory while there is one, whatever use says, and with
// another digest never.
func TestCommitAgain(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	at := fixture.drop(t, "scratch", "upload", "imported", listing)
	first := committed(t, fixture.record.Handler, at, map[string]any{"use": false, "imported_from": "/old"}, true)
	other := committed(t, fixture.record.Handler, fixture.drop(t, "scratch", "upload", "imported", listing), nil, true)
	if first["id"] == other["id"] || first["in_use"] != false || other["in_use"] != true {
		t.Fatalf("inventories = %v and %v, want two, the second in use", first, other)
	}

	// The record is opened again, as by a server that starts.
	reopened, closeRecord, err := OpenBackendWith(t.Context(), fixture.record.home, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRecord() }()
	again := NewAPIHandler(reopened)
	for _, test := range []struct {
		handler http.Handler
		// deleted is that the commit deleted none, or null: a server that did not
		// make the commit does not know.
		deleted any
	}{{fixture.record.Handler, []any{}}, {again, nil}} {
		handler := test.handler
		want := maps.Clone(first)
		want["deleted_inventory_ids"] = test.deleted
		repeat := committed(t, handler, at, map[string]any{"use": true, "imported_from": "/new"}, false)
		if !reflect.DeepEqual(repeat, want) {
			t.Fatalf("the repeat = %v, want %v", repeat, want)
		}
		wrong := at
		wrong.digest = "sha256:" + strings.Repeat("0", 64)
		refused(t, handler, wrong, nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "digest_mismatch"})
	}

	mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/inventories/"+first["id"].(string), "", http.StatusOK)
	refused(t, again, at, nil, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
	if left := fixture.left(t, fixture.id); !slices.Equal(left, []string{other["id"].(string), other["id"].(string) + ".owner"}) {
		t.Errorf("the storage's folder holds %q", left)
	}
}

// TestCommitOfAListingOfThisMachine imports a copy of a Filesystem that the
// server reads: a live refresh writes into it, and a repeat of the handle
// goes by the manifest that was committed.
func TestCommitOfAListingOfThisMachine(t *testing.T) {
	fixture := newCommitFixture(t)
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+swathtest.JSONFilesystemPath(fixture.disk)+`}}`, http.StatusCreated)
	status, answer := call(t.Context(), t, fixture.record.Handler, http.MethodPost, "/api/v1/storage/work/drop-offs", "application/json", `{"kind": "upload", "origin": "client"}`)
	wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "storage"})

	at := fixture.drop(t, "work", "upload", "imported", fixture.list(t))
	inventory := committed(t, fixture.record.Handler, at, nil, true)
	if inventory["in_use"] != true || inventory["refreshable"] != true || inventory["storage_id"] != added["storage"].(map[string]any)["id"] {
		t.Fatalf("inventory = %v, want it in use and refreshable", inventory)
	}
	mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage/work/paths", `{"path": "a"}`, http.StatusCreated)
	writeFile(t, filepath.Join(fixture.disk, "a", "g"), "more")
	mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage/work/path/refresh?path=a", `{"source": "live"}`, http.StatusOK)
	repeat := committed(t, fixture.record.Handler, at, nil, false)
	if repeat["id"] != inventory["id"] || repeat["result"].(map[string]any)["file_count"] != 3.0 {
		t.Fatalf("the repeat = %v, want the inventory with the 3 files a refresh found", repeat)
	}
}

// copyFault is one way the listing at a drop-off is refused, by the check of
// api/v1/spec/api/commitInventory-checks.md#check-the-listing. The listing is
// made wrong before it is put there or once it is.
type copyFault struct {
	check  int
	name   string
	listed func(t *testing.T, listing string)
	put    func(t *testing.T, at *namedListing)
	reason string
	more   map[string]any
}

const onePart = "data/part-00000.parquet"

func editPart(t *testing.T, listing string, edit func(part map[string]any)) {
	t.Helper()
	swathtest.EditManifest(t, listing, func(manifest map[string]any) { edit(manifest["parts"].([]any)[0].(map[string]any)) })
}

// movePart gives the listing's part the path to in the folder and in the
// manifest.
func movePart(t *testing.T, listing, to string) {
	t.Helper()
	target := filepath.Join(listing, filepath.FromSlash(to))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(listing, filepath.FromSlash(onePart)), target); err != nil {
		t.Fatal(err)
	}
	editPart(t, listing, func(part map[string]any) { part["path"] = to })
}

// linkTo moves path away and puts a link to it there.
func linkTo(t *testing.T, path string) {
	t.Helper()
	away := filepath.Join(t.TempDir(), "away")
	if err := os.Rename(path, away); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(away)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsDir() {
		testtemp.DirectoryLink(t, away, path)
	} else {
		testtemp.Symlink(t, away, path)
	}
}

func extension(edit func(map[string]any)) func(*testing.T, string) {
	return func(t *testing.T, listing string) {
		swathtest.EditManifest(t, listing, func(manifest map[string]any) { edit(swathtest.Extension(manifest)) })
	}
}

// copyFaults are in the order of the checks. All are of a listing written
// into a server_folder, where the client can put anything.
var copyFaults = []copyFault{
	{check: 2, name: "no manifest", put: func(t *testing.T, at *namedListing) {
		if err := os.Remove(filepath.Join(at.folder, "manifest.json")); err != nil {
			t.Fatal(err)
		}
	}, reason: "not_a_listing"},
	{check: 2, name: "a manifest over 16 MiB", put: func(t *testing.T, at *namedListing) {
		path := filepath.Join(at.folder, "manifest.json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, strings.Repeat(" ", 16_777_217))
	}, reason: "not_a_listing"},
	{check: 3, name: "a manifest that is a link", put: func(t *testing.T, at *namedListing) { linkTo(t, filepath.Join(at.folder, "manifest.json")) }, reason: "not_a_regular_file"},
	{check: 4, name: "another digest", put: func(_ *testing.T, at *namedListing) { at.digest = "sha256:" + strings.Repeat("0", 64) }, reason: "digest_mismatch"},
	{check: 5, name: "a part with no SHA-256", listed: func(t *testing.T, listing string) {
		editPart(t, listing, func(part map[string]any) { delete(part, "sha256") })
	}, reason: "not_a_listing"},
	{check: 5, name: "a part named as the manifest but for case", listed: func(t *testing.T, listing string) {
		editPart(t, listing, func(part map[string]any) { part["path"] = "Manifest.JSON" })
	}, reason: "not_a_listing"},
	{check: 5, name: "a part named as Windows names no file", listed: func(t *testing.T, listing string) { movePart(t, listing, "data/aux.parquet") }, reason: "not_a_listing"},
	{check: 5, name: "began after it ended", listed: extension(func(extension map[string]any) {
		coverage := extension["coverage"].(map[string]any)
		coverage["listing_started_at"], coverage["listing_finished_at"] = "2026-01-01T00:05:01Z", "2026-01-01T00:00:00Z"
	}), reason: "not_a_listing"},
	{check: 5, name: "a store's own report", listed: func(t *testing.T, listing string) {
		swathtest.MakeReport(t, listing, "s3-inventory", "2026-01-01T00:00:00Z")
	}, reason: "not_a_listing"},
	{check: 7, name: "over the drop-off's bound", listed: func(t *testing.T, listing string) {
		editPart(t, listing, func(part map[string]any) { part["bytes"] = 68_719_476_736 })
	}, reason: "too_large", more: map[string]any{"limit_bytes": 68_719_476_736.0}},
	{check: 8, name: "of another folder", listed: extension(func(extension map[string]any) {
		source := extension["source"].(map[string]any)
		source["root"], source["uri"] = "/elsewhere", "file:///elsewhere"
	}), reason: "other_storage"},
	{check: 11, name: "published in the future", listed: extension(func(extension map[string]any) { extension["published_at"] = "2099-01-01T00:00:00Z" }), reason: "ends_in_future"},
	{check: 12, name: "a part that is missing", put: func(t *testing.T, at *namedListing) {
		if err := os.Remove(filepath.Join(at.folder, filepath.FromSlash(onePart))); err != nil {
			t.Fatal(err)
		}
	}, reason: "part_missing", more: map[string]any{"part": onePart}},
	{check: 13, name: "a part that is a link", put: func(t *testing.T, at *namedListing) { linkTo(t, filepath.Join(at.folder, filepath.FromSlash(onePart))) }, reason: "not_a_regular_file", more: map[string]any{"part": onePart}},
	{check: 13, name: "a folder of parts that is a link", put: func(t *testing.T, at *namedListing) { linkTo(t, filepath.Join(at.folder, "data")) }, reason: "not_a_regular_file", more: map[string]any{"part": onePart}},
	{check: 14, name: "a part of another size", put: func(t *testing.T, at *namedListing) {
		if err := os.Truncate(filepath.Join(at.folder, filepath.FromSlash(onePart)), 1); err != nil {
			t.Fatal(err)
		}
	}, reason: "part_mismatch", more: map[string]any{"part": onePart}},
	{check: 14, name: "a part of the same size with another byte", put: func(t *testing.T, at *namedListing) {
		path := filepath.Join(at.folder, filepath.FromSlash(onePart))
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content[len(content)/2] ^= 1
		writeFile(t, path, string(content))
	}, reason: "part_mismatch", more: map[string]any{"part": onePart}},
	{check: 16, name: "a part that is no Parquet file", listed: func(t *testing.T, listing string) {
		path := filepath.Join(listing, filepath.FromSlash(onePart))
		writeFile(t, path, "not Parquet")
		editPart(t, listing, func(part map[string]any) {
			// The SHA-256 of "not Parquet".
			part["bytes"], part["sha256"] = 11, "2eac4491a6038818783df3389267b1f52ecde0f31598d0e446db98e2e59451d3"
		})
	}, reason: "not_a_listing"},
}

// TestCommitGivesTheReasonOfEachCheck makes each listing wrong in one way,
// and wrong for the next check too. Nothing is recorded and no copy left, and
// the handle stays valid.
func TestCommitGivesTheReasonOfEachCheck(t *testing.T) {
	fixture := newCommitFixture(t)
	listed := fixture.list(t)
	wrongIn := func(t *testing.T, want copyFault, faults ...copyFault) {
		listing := swathtest.Copy(t, listed)
		for _, fault := range faults {
			if fault.listed != nil {
				fault.listed(t, listing)
			}
		}
		at := fixture.drop(t, "scratch", "server_folder", "client", listing)
		for _, fault := range faults {
			if fault.put != nil {
				fault.put(t, &at)
			}
		}
		details := map[string]any{"storage_id": fixture.id, "location": nil, "reason": want.reason}
		maps.Copy(details, want.more)
		for range 2 {
			refused(t, fixture.record.Handler, at, nil, http.StatusBadRequest, "INVALID_INVENTORY", details)
		}
		fixture.wantNothing(t, "scratch", fixture.id)
	}
	for i, fault := range copyFaults {
		t.Run(fault.name, func(t *testing.T) { wrongIn(t, fault, fault) })
		next := slices.IndexFunc(copyFaults, func(later copyFault) bool { return later.check > fault.check })
		if next > i {
			t.Run(fault.name+", and the next", func(t *testing.T) { wrongIn(t, fault, copyFaults[next], fault) })
		}
	}
}

// TestCommitTakesPartsByAnyPath commits a listing whose part has a path that
// Swath does not use, and deletes the inventory: nothing of it stays.
func TestCommitTakesPartsByAnyPath(t *testing.T) {
	fixture := newCommitFixture(t)
	for _, name := range []string{"rows", "deep/er/Part 1"} {
		listing := swathtest.Copy(t, fixture.list(t))
		movePart(t, listing, name)
		at := fixture.drop(t, "scratch", "upload", "client", listing)
		inventory := committed(t, fixture.record.Handler, at, unused, true)
		if _, err := os.Stat(filepath.Join(inventory["location"].(string), filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
		mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/inventories/"+inventory["id"].(string), "", http.StatusOK)
		if left := fixture.left(t, fixture.id); len(left) != 0 {
			t.Fatalf("after the deletion the storage's folder holds %q", left)
		}
	}
}

// TestCommitOnceAFileIsAdded refuses a listing whose part has not been sent,
// and takes the same handle once it has.
func TestCommitOnceAFileIsAdded(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	part, err := os.ReadFile(filepath.Join(listing, filepath.FromSlash(onePart)))
	if err != nil {
		t.Fatal(err)
	}
	partial := swathtest.Copy(t, listing)
	if err := os.Remove(filepath.Join(partial, filepath.FromSlash(onePart))); err != nil {
		t.Fatal(err)
	}
	at := fixture.drop(t, "scratch", "upload", "client", partial)
	refused(t, fixture.record.Handler, at, nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "part_missing", "part": onePart})
	fixture.wantNothing(t, "scratch", fixture.id)
	if files, want := fixture.dropOffFiles(t), []string{".swath/lock", ".swath/progress.json", "manifest.json", "run.json"}; !slices.Equal(files, want) {
		t.Errorf("after the refusal the drop-off has %q, want %q", files, want)
	}
	fixture.put(t, at, onePart, string(part))
	committed(t, fixture.record.Handler, at, nil, true)
}

// clientBucket adds the Bucket lake, whose reader is client.
func (fixture commitFixture) clientBucket(t *testing.T) string {
	t.Helper()
	added := mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "lake", "uri": "gs://fixture-gcs", "reader": "client"}`, http.StatusCreated)
	return added["storage"].(map[string]any)["id"].(string)
}

// TestCommitOfOnePrefix takes a listing of one prefix as an imported one
// alone, and puts it in use only where no listing of the whole is. A call that
// tries nothing leaves the use_error as it is.
func TestCommitOfOnePrefix(t *testing.T) {
	fixture := newCommitFixture(t)
	handler := fixture.record.Handler
	lake := fixture.clientBucket(t)
	prefix := swathtest.BucketPrefixDataset(t, "lab/", "gs://fixture-gcs/lab/", true)
	refused(t, handler, fixture.drop(t, "lake", "upload", "client", prefix), nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": lake, "location": nil, "reason": "scoped"})

	alone := committed(t, handler, fixture.drop(t, "lake", "upload", "imported", prefix), nil, true)
	if alone["scope_prefix"] != "lab/" || alone["in_use"] != true || alone["refreshable"] != false || alone["files_kept"] != "in_record" {
		t.Fatalf("the prefix listing = %v, want it in use and not refreshable", alone)
	}
	whole := committed(t, handler, fixture.drop(t, "lake", "upload", "client", swathtest.GCSListing(t)), nil, true)
	if whole["in_use"] != true {
		t.Fatalf("the whole listing = %v, want it in use", whole)
	}
	fixture.listings = folderReader{folder: prefix}
	ofPlace := fixture.over(t, fixture.record.store, nil)
	place := namedListing{storage: "lake", location: "gs://listings/lab/"}
	for _, beside := range []struct {
		handler http.Handler
		at      namedListing
		created bool
	}{{handler, fixture.drop(t, "lake", "upload", "imported", prefix), true}, {ofPlace, place, true}, {ofPlace, place, false}} {
		inventory := committed(t, beside.handler, beside.at, nil, beside.created)
		if inventory["in_use"] != false || inventory["use_error"] != nil || inventory["scope_prefix"] != "lab/" {
			t.Fatalf("a prefix listing beside a whole one = %v, want it not in use and no use_error", inventory)
		}
	}
	if shown := mustCall(t, handler, http.MethodGet, "/api/v1/storage/lake", "", http.StatusOK); shown["inventory_id"] != whole["id"] {
		t.Errorf("in use is %v, want the whole listing %v", shown["inventory_id"], whole["id"])
	}
}

// TestCommitKeepsEightUnusedOfEachOrigin commits nine copies of each origin
// that are not put in use, whatever keeps them from it. The ninth deletes the
// first and names it, except under the retention all, which keeps all.
func TestCommitKeepsEightUnusedOfEachOrigin(t *testing.T) {
	for _, test := range []struct {
		name, useError string
		use, all       bool
		fault          *eventStore
	}{
		{"not asked for", "", false, false, nil},
		{"retention all", "", false, true, nil},
		{"unacknowledged writes", "", false, false, &eventStore{lost: errLostAcknowledgement}},
		{"failed uses", "use_not_finished", true, false, &eventStore{use: func(context.Context) error { return errors.New("the record could not be written") }}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newCommitFixture(t)
			handler := fixture.record.Handler
			if test.fault != nil {
				test.fault.Store = fixture.record.store
				handler = fixture.over(t, *test.fault, nil)
			}
			if test.all {
				mustCall(t, handler, http.MethodPatch, "/api/v1/storage/scratch", `{"inventory_retention": "all"}`, http.StatusOK)
			}
			listing := fixture.list(t)
			var kept []string
			first := map[string]string{}
			for n := range 9 {
				for _, origin := range []string{"client", "imported"} {
					inventory := committed(t, handler, fixture.drop(t, "scratch", "upload", origin, listing), map[string]any{"use": test.use}, true)
					if inventory["in_use"] != false || useErrorOf(inventory) != test.useError {
						t.Fatalf("inventory = %v, want it not in use, with the use_error %q", inventory, test.useError)
					}
					id := inventory["id"].(string)
					if n == 0 {
						first[origin] = id
					}
					if n > 0 || test.all {
						kept = append(kept, id)
					}
					deleted := []any{}
					if n == 8 && !test.all {
						deleted = []any{first[origin]}
					}
					if got, known := inventory["deleted_inventory_ids"].([]any); !known || !slices.Equal(got, deleted) {
						t.Errorf("commit %d of origin %s deleted %v, want %v", n, origin, got, deleted)
					}
				}
			}
			fixture.holds(t, "after nine commits of each origin", kept...)
		})
	}
}

// TestAStorageRemovedDuringACommit is removed before the inventory is
// recorded, and between that and its use. The removal succeeds either way,
// and nothing of the commit is left.
func TestAStorageRemovedDuringACommit(t *testing.T) {
	for _, moment := range []string{"before it is recorded", "as the write's outcome is lost", "once it is recorded"} {
		t.Run(moment, func(t *testing.T) {
			lost := moment == "as the write's outcome is lost"
			test := func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				remove := func(inventories float64) {
					removed := mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/storage/"+at.storage+"?force=true", "", http.StatusOK)
					if removed["inventory_count"] != inventories {
						t.Errorf("removeStorage = %v, want %v inventories", removed, inventories)
					}
				}
				store := eventStore{Store: fixture.record.store, insert: func(context.Context) error {
					remove(0)
					if lost {
						return errLostAcknowledgement
					}
					return nil
				}}
				if moment == "once it is recorded" {
					store.insert = nil
					if fixture.inPlace {
						store.inserted = func() { remove(1) }
					} else {
						store.use = func(context.Context) error { remove(1); return nil }
					}
				}
				refused(t, fixture.over(t, store, nil), at, nil, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": at.storage})
				if files := fixture.dropOffFiles(t); len(files) != 0 {
					t.Errorf("the drop-off still has %q", files)
				}
				if _, err := os.Lstat(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id)); !os.IsNotExist(err) {
					t.Errorf("the storage's folder is still there, with %q", fixture.left(t, fixture.id))
				}
			}
			if lost {
				// For a handle alone, the server then looks for the storage too.
				test(t, newCommitFixture(t))
				return
			}
			bothWays(t, test)
		})
	}
}

// TestTheReaderChangesAroundACommit makes the server the reader of a Bucket
// at each moment of a commit of a listing that a client made of it.
func TestTheReaderChangesAroundACommit(t *testing.T) {
	refusal := map[string]any{"field": "storage"}
	for _, test := range []struct {
		when     string
		refused  bool
		useError string
	}{
		{"before", true, ""},
		{"before it is recorded", true, ""},
		{"before it is in use", false, "use_not_finished"},
		{"after", false, ""},
	} {
		t.Run(test.when, func(t *testing.T) {
			fixture := newCommitFixture(t)
			lake := fixture.clientBucket(t)
			at := fixture.drop(t, "lake", "upload", "client", swathtest.GCSListing(t))
			change := func(context.Context) error {
				mustCall(t, fixture.record.Handler, http.MethodPatch, "/api/v1/storage/lake", `{"reader": "server"}`, http.StatusOK)
				return nil
			}
			store := eventStore{Store: fixture.record.store}
			switch test.when {
			case "before":
				_ = change(t.Context())
			case "before it is recorded":
				store.insert = change
			case "before it is in use":
				store.use = change
			}
			handler := fixture.over(t, store, nil)
			if test.refused {
				refused(t, handler, at, nil, http.StatusBadRequest, "INVALID_REQUEST", refusal)
				fixture.wantNothing(t, "lake", lake)
				if files := fixture.dropOffFiles(t); len(files) == 0 {
					t.Error("the drop-off lost its files")
				}
				return
			}
			inventory := committed(t, handler, at, nil, true)
			if inventory["in_use"] != (test.useError == "") || useErrorOf(inventory) != test.useError {
				t.Fatalf("inventory = %v, want the use_error %q", inventory, test.useError)
			}
			if test.when == "after" {
				_ = change(t.Context())
			}
			if repeat := committed(t, handler, at, nil, false); !reflect.DeepEqual(repeat, inventory) {
				t.Fatalf("the repeat = %v, want %v", repeat, inventory)
			}
		})
	}
}

// TestRequestsDuringACommit holds a commit before it records: the same handle
// is not committed again, nothing is uploaded to it, and with another commit
// beside it no third runs. All are imported, of which retention deletes none.
func TestRequestsDuringACommit(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	held := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
		reached <- struct{}{}
		<-proceed
		return nil
	}}, nil)
	first, second, third := fixture.drop(t, "scratch", "upload", "imported", listing), fixture.drop(t, "scratch", "upload", "imported", listing), fixture.drop(t, "scratch", "upload", "imported", listing)
	answers := make(chan int, 2)
	start := func(at namedListing) {
		go func() {
			status, _ := commit(context.Background(), t, held, at, nil)
			answers <- status
		}()
		<-reached
	}
	busy := func(what string, status int, answer map[string]any) {
		t.Helper()
		if failure, _ := answer["error"].(map[string]any); status != http.StatusServiceUnavailable || failure["code"] != "UNAVAILABLE" {
			t.Errorf("%s = %d %v, want 503 UNAVAILABLE", what, status, answer)
		}
	}
	start(first)
	status, answer := commit(t.Context(), t, fixture.record.Handler, first, nil)
	busy("a second commit of the handle", status, answer)
	status, answer = upload(t, fixture.record.Handler, first, "late", "x")
	busy("an upload to the drop-off", status, answer)
	start(second)
	status, answer = commit(t.Context(), t, fixture.record.Handler, third, nil)
	busy("a third commit", status, answer)

	close(proceed)
	for range 2 {
		if status := <-answers; status != http.StatusCreated {
			t.Errorf("a commit that was held = %d, want 201", status)
		}
	}
	committed(t, fixture.record.Handler, first, nil, false)
	committed(t, fixture.record.Handler, third, nil, true)
}

// TestALaterCommitsRetentionDeletesAnEarlierOnes holds a commit between its
// recording and its use, while a later one of the same client is put in use.
func TestALaterCommitsRetentionDeletesAnEarlierOnes(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	reached, proceed := make(chan struct{}), make(chan struct{})
	held := fixture.over(t, eventStore{Store: fixture.record.store, use: func(context.Context) error {
		close(reached)
		<-proceed
		return nil
	}}, nil)
	first, second := fixture.drop(t, "scratch", "upload", "client", listing), fixture.drop(t, "scratch", "upload", "client", listing)
	type result struct {
		status int
		answer map[string]any
	}
	answers := make(chan result, 1)
	go func() {
		status, answer := commit(context.Background(), t, held, first, nil)
		answers <- result{status, answer}
	}()
	<-reached
	recorded := fixture.inventories(t, "scratch")
	later := committed(t, fixture.record.Handler, second, nil, true)
	close(proceed)

	earlier := <-answers
	if len(recorded) != 1 {
		t.Fatalf("the held commit recorded %q, want one inventory", recorded)
	}
	wantRefusal(t, earlier.status, earlier.answer, http.StatusNotFound, "INVENTORY_NOT_FOUND", map[string]any{"inventory": recorded[0]})
	want := []string{later["id"].(string)}
	if ids, folders := fixture.inventories(t, "scratch"), fixture.folders(t); !slices.Equal(ids, want) || !slices.Equal(folders, want) {
		t.Errorf("there are the inventories %q and the files %q, want %q alone", ids, folders, want)
	}
	if disk := mustCall(t, fixture.record.Handler, http.MethodGet, "/api/v1/storage/scratch", "", http.StatusOK); disk["inventory_id"] != later["id"] {
		t.Errorf("in use is %v, want %v", disk["inventory_id"], later["id"])
	}
	refused(t, fixture.record.Handler, first, nil, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
}

// TestAClientLeavesDuringACommit goes away as the listing is read: nothing is
// recorded, and the same commit is taken. It goes away once the listing has
// passed its checks: the inventory is recorded and put in use.
func TestAClientLeavesDuringACommit(t *testing.T) {
	for _, test := range []struct {
		moment   string
		recorded bool
		handler  func(t *testing.T, fixture commitFixture, leave func()) http.Handler
	}{
		{"as it is read", false, func(t *testing.T, fixture commitFixture, leave func()) http.Handler {
			return fixture.whileRead(t, func(context.Context) { leave() })
		}},
		{"before it is recorded", true, func(t *testing.T, fixture commitFixture, leave func()) http.Handler {
			return fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error { leave(); return nil }}, nil)
		}},
		{"as the write's answer is lost", true, func(t *testing.T, fixture commitFixture, leave func()) http.Handler {
			return fixture.over(t, eventStore{Store: fixture.record.store, inserted: leave, lost: errLostAcknowledgement}, nil)
		}},
	} {
		t.Run(test.moment, func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				ctx, leave := context.WithCancel(t.Context())
				defer leave()
				status, answer := commit(ctx, t, test.handler(t, fixture, leave), at, nil)
				if !test.recorded {
					wantRefusal(t, status, answer, 499, "CANCELED", nil)
					fixture.wantNothing(t, at.storage, fixture.id)
					committed(t, fixture.record.Handler, at, nil, true)
					return
				}
				shown := mustCall(t, fixture.record.Handler, http.MethodGet, "/api/v1/inventories?storage="+at.storage, "", http.StatusOK)["items"].([]any)
				if status != http.StatusCreated || len(shown) != 1 || shown[0].(map[string]any)["in_use"] != true {
					t.Errorf("after %d %v the inventories are %v, want one in use", status, answer, shown)
				}
				if repeat := committed(t, fixture.record.Handler, at, nil, false); repeat["in_use"] != true {
					t.Errorf("the repeat = %v, want it in use", repeat)
				}
			})
		})
	}
}

// TestACommitHasTwoHours lets the time run out at each step. Until the
// inventory is recorded, there is none and the listing is taken again. After
// that, the answer is the inventory, and the storage keeps the one in use. An
// update can then put the new one in use.
func TestACommitHasTwoHours(t *testing.T) {
	for _, test := range []struct {
		during   string
		recorded bool
		took     time.Duration
		store    eventStore
	}{
		{"the read", false, 2 * time.Hour, eventStore{}},
		{"the wait for the record", false, 3 * time.Hour, eventStore{insert: func(context.Context) error { <-time.After(3 * time.Hour); return nil }}},
		{"the write", false, 2 * time.Hour, eventStore{insert: timeEnds}},
		{"the write's answer", true, 3 * time.Hour, eventStore{inserted: func() { <-time.After(3 * time.Hour) }}},
		{"its use", true, 2 * time.Hour, eventStore{use: timeEnds}},
	} {
		t.Run("during "+test.during, func(t *testing.T) {
			bothWaysTimed(t, func(t *testing.T, fixture commitFixture) {
				earlier := committed(t, fixture.record.Handler, fixture.listing(t, "earlier"), nil, true)
				at := fixture.listing(t, "run")
				target, left := "/api/v1/storage/"+at.storage, fixture.left(t, fixture.id)
				// No location is in use here (bothWaysTimed).
				inUse := earlier["id"]
				if fixture.inPlace {
					inUse = nil
				}
				store := test.store
				store.Store = fixture.record.store
				if test.during == "its use" && fixture.inPlace {
					store.usable, store.use = store.use, nil
				}
				handler := fixture.over(t, store, nil)
				if test.during == "the read" {
					handler = fixture.whileRead(t, func(ctx context.Context) { <-ctx.Done() })
				}

				var status int
				var answer map[string]any
				if took := timed(func() { status, answer = commit(t.Context(), t, handler, at, nil) }); took != test.took {
					t.Errorf("the commit took %s, want %s", took, test.took)
				}
				if !test.recorded {
					wantRefusal(t, status, answer, http.StatusRequestTimeout, "INVALID_REQUEST", nil)
					if ids, now := fixture.inventories(t, at.storage), fixture.left(t, fixture.id); !slices.Equal(ids, []string{earlier["id"].(string)}) || !slices.Equal(now, left) {
						t.Errorf("there are the inventories %q and the files %q, want the earlier's alone", ids, now)
					}
					committed(t, fixture.record.Handler, at, nil, true)
					return
				}
				inventory, _ := answer["inventory"].(map[string]any)
				if status != http.StatusCreated || inventory["in_use"] != false || useErrorOf(inventory) != "use_not_finished" {
					t.Fatalf("commitInventory = %d %v, want 201 and the use_error use_not_finished", status, answer)
				}
				if shown := mustCall(t, fixture.record.Handler, http.MethodGet, target, "", http.StatusOK); shown["inventory_id"] != inUse {
					t.Errorf("in use is %v, want %v as before", shown["inventory_id"], inUse)
				}
				if fixture.inPlace {
					return
				}
				if used := mustCall(t, fixture.record.Handler, http.MethodPatch, target, `{"inventory_id": "`+inventory["id"].(string)+`"}`, http.StatusOK); used["inventory_id"] != inventory["id"] {
					t.Errorf("updateStorage = %v, want the inventory in use", used)
				}
			})
		})
	}
	t.Run("during its use, beside eight copies", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fixture := newCommitFixture(t)
			var ids []string
			for range 8 {
				ids = append(ids, committed(t, fixture.record.Handler, fixture.listing(t, "run"), unused, true)["id"].(string))
			}
			inventory := committed(t, fixture.over(t, eventStore{Store: fixture.record.store, use: timeEnds}, nil), fixture.listing(t, "run"), nil, true)
			if inventory["in_use"] != false || useErrorOf(inventory) != "use_not_finished" {
				t.Errorf("inventory = %v, want the use_error use_not_finished", inventory)
			}
			// The oldest of the nine copies goes, and its files
			// (api/v1/spec/api/commitInventory-record.md, What is kept).
			fixture.holds(t, "after the ninth", append(ids[1:], inventory["id"].(string))...)
		})
	})
}

// TestAServerThatStopsDuringACommit finds what one leaves that stopped after
// it recorded the inventory: the drop-off is open and the inventory not in
// use. The handle takes no file and answers the inventory. Once that is
// deleted, it is not valid, though no cleanup has run.
func TestAServerThatStopsDuringACommit(t *testing.T) {
	fixture := newCommitFixture(t)
	at := fixture.listing(t, "run")
	recorded := fixture.recorded(t, at)
	status, answer := upload(t, fixture.record.Handler, at, "late", "x")
	wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
	inventory := committed(t, fixture.record.Handler, at, nil, false)
	if inventory["id"] != recorded || inventory["in_use"] != false || useErrorOf(inventory) != "use_not_finished" {
		t.Fatalf("the repeat = %v, want the inventory recorded, not in use", inventory)
	}
	mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/inventories/"+inventory["id"].(string), "", http.StatusOK)
	refused(t, fixture.record.Handler, at, nil, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
	if files := fixture.dropOffFiles(t); len(files) != 0 {
		t.Errorf("the drop-off still has %q", files)
	}
}

// TestACommitWhoseWriteComesLate loses the write of the row, which is made once
// the commit has failed. The copy is left for it, and the same handle answers
// the inventory, whose use did not finish.
func TestACommitWhoseWriteComesLate(t *testing.T) {
	fixture := newCommitFixture(t)
	earlier := committed(t, fixture.record.Handler, fixture.listing(t, "earlier"), nil, true)
	at := fixture.listing(t, "run")
	var late func() error
	lost := fixture.over(t, uncertainStore{Store: fixture.record.store, insert: func(_ context.Context, _ storage.ExternalInventory, commit func() error) error {
		late = commit
		return errLostAcknowledgement
	}}, nil)
	refused(t, lost, at, nil, http.StatusInternalServerError, "INTERNAL", nil)
	if folders := fixture.folders(t); len(folders) != 2 {
		t.Fatalf("the storage's folder holds %q, want the copy left for a write that may come", folders)
	}
	if err := late(); err != nil {
		t.Fatal(err)
	}
	if repeat := committed(t, fixture.record.Handler, at, nil, false); repeat["id"] == earlier["id"] || useErrorOf(repeat) != "use_not_finished" {
		t.Fatalf("the repeat = %v, want the inventory of the late write", repeat)
	}
}

// TestCommitsAreLogged has one line for a commit and one for a refusal, with
// no handle and no name.
func TestCommitsAreLogged(t *testing.T) {
	fixture := newCommitFixture(t)
	var log bytes.Buffer
	handler := server.NewLoggedHandler(fixture.record.backend, slog.New(slog.NewJSONHandler(&log, nil)))
	at := fixture.listing(t, "run")
	wrong := at
	wrong.digest = "sha256:" + strings.Repeat("0", 64)
	if status, _ := commit(t.Context(), t, handler, wrong, nil); status != http.StatusBadRequest {
		t.Fatalf("commitInventory with another digest = %d", status)
	}
	inventory := committed(t, handler, at, nil, true)
	var lines []map[string]any
	for line := range strings.Lines(log.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		delete(entry, "time")
		lines = append(lines, entry)
	}
	want := []map[string]any{
		{"level": "INFO", "msg": "commit refused", "storage_id": fixture.id, "use": true, "code": "INVALID_INVENTORY"},
		{"level": "INFO", "msg": "inventory committed", "storage_id": fixture.id, "inventory_id": inventory["id"], "origin": "client",
			"created": true, "use": true, "in_use": true, "manifest_sha256": strings.TrimPrefix(at.digest, "sha256:")},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("log = %v, want %v", lines, want)
	}
}
