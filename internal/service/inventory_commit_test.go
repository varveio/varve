// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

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
	}), reason: "not_a_listing", more: map[string]any{"cause": "began_after_end"}},
	{check: 5, name: "a store's own report", listed: func(t *testing.T, listing string) {
		swathtest.MakeReport(t, listing, "s3-inventory", "2026-01-01T00:00:00Z")
	}, reason: "not_a_listing", more: map[string]any{"cause": "converted_report"}},
	{check: 7, name: "over the drop-off's bound", listed: func(t *testing.T, listing string) {
		editPart(t, listing, func(part map[string]any) { part["bytes"] = 68_719_476_736 })
	}, reason: "too_large", more: map[string]any{"limit_bytes": 68_719_476_736.0}},
	{check: 8, name: "of another folder", listed: extension(func(extension map[string]any) {
		source := extension["source"].(map[string]any)
		source["root"], source["uri"] = "/elsewhere", "file:///elsewhere"
	}), reason: "other_storage"},
	{check: 11, name: "published in the future", listed: extension(func(extension map[string]any) { extension["published_at"] = "2099-01-01T00:00:00Z" }), reason: "ends_in_future", more: map[string]any{"cause": "publication", "time": "2099-01-01T00:00:00.000000000Z"}},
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
// and wrong for the next check too. The inventory fails for it and no copy is
// left, and the handle stays valid.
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
			failed(t, fixture.record.Handler, at, nil, "INVALID_INVENTORY", details)
		}
		fixture.wantNoCopy(t, fixture.id)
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

// TestCommitOnceAFileIsAdded fails a listing whose part has not been sent,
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
	failed(t, fixture.record.Handler, at, nil, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "part_missing", "part": onePart})
	fixture.wantNoCopy(t, fixture.id)
	if files, want := fixture.dropOffFiles(t), []string{".swath/lock", ".swath/progress.json", "manifest.json", "run.json"}; !slices.Equal(files, want) {
		t.Errorf("after the failure the drop-off has %q, want %q", files, want)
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
	failed(t, handler, fixture.drop(t, "lake", "upload", "client", prefix), nil, "INVALID_INVENTORY", map[string]any{"storage_id": lake, "location": nil, "reason": "scoped"})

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
// first and names it, except under the retention all, which keeps all. One that
// failed before them costs none its place, and a repeat deletes nothing.
func TestCommitKeepsEightUnusedOfEachOrigin(t *testing.T) {
	for _, test := range []struct {
		name, useError string
		use, all       bool
	}{
		{"not asked for", "", false, false},
		{"retention all", "", false, true},
		{"failed uses", "use_not_finished", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newCommitFixture(t)
			if test.use {
				fixture.uses = unprepared{fixture.record.backend.Refresher}
			}
			handler := fixture.over(t, fixture.record.store, nil)
			if test.all {
				mustCall(t, handler, http.MethodPatch, "/api/v1/storage/scratch", `{"inventory_retention": "all"}`, http.StatusOK)
			}
			listing := fixture.list(t)
			wrong := fixture.drop(t, "scratch", "upload", "client", listing)
			wrong.digest = "sha256:" + strings.Repeat("0", 64)
			failure := failed(t, handler, wrong, nil, "INVALID_INVENTORY", nil)["id"].(string)
			var kept []string
			var ats []namedListing
			first := map[string]string{}
			for n := range 9 {
				for _, origin := range []string{"client", "imported"} {
					at := fixture.drop(t, "scratch", "upload", origin, listing)
					inventory := committed(t, handler, at, map[string]any{"use": test.use}, true)
					if inventory["in_use"] != false || useErrorOf(inventory) != test.useError {
						t.Fatalf("inventory = %v, want it not in use, with the use_error %q", inventory, test.useError)
					}
					id := inventory["id"].(string)
					if n == 0 {
						first[origin] = id
					}
					if n > 0 || test.all {
						kept, ats = append(kept, id), append(ats, at)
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
			if repeat := committed(t, handler, ats[0], nil, false); repeat["id"] != kept[0] {
				t.Errorf("the repeat = %v, want %s", repeat, kept[0])
			}
			if ids := fixture.inventories(t, "scratch"); !slices.Equal(sortedFolders(ids), sortedFolders(append(slices.Clone(kept), failure))) {
				t.Errorf("there are the inventories %q, want %q and the failed %s", ids, kept, failure)
			}
			if copies := sortedFolders(fixture.folders(t)); !slices.Equal(copies, sortedFolders(kept)) {
				t.Errorf("there are the copies %q, want %q", copies, kept)
			}
		})
	}
}

// TestCommitKeepsEightThatFailed fails one commit ten times. The newest eight
// inventories stay, and the others are deleted as a commit ends.
func TestCommitKeepsEightThatFailed(t *testing.T) {
	bothWays(t, func(t *testing.T, fixture commitFixture) {
		at := fixture.listing(t, "run")
		at.digest = "sha256:" + strings.Repeat("0", 64)
		var ids []string
		for range 10 {
			ids = append(ids, failed(t, fixture.record.Handler, at, nil, "INVALID_INVENTORY", nil)["id"].(string))
		}
		if kept := fixture.inventories(t, at.storage); !slices.Equal(sortedFolders(kept), sortedFolders(slices.Clone(ids[2:]))) {
			t.Errorf("there are the inventories %q, want the newest eight of %q", kept, ids)
		}
	})
}

// TestAStorageRemovedBeforeACommitIsRecorded is removed as the commit is about
// to be recorded: it is refused, and nothing of it is left. One removed once it
// is recorded is refused itself (TestACommitIsAnsweredWhileItsListingIsRead).
func TestAStorageRemovedBeforeACommitIsRecorded(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("the write's outcome lost %t", lost), func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				handler := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
					mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/storage/"+at.storage+"?force=true", "", http.StatusOK)
					if lost {
						return errLostAcknowledgement
					}
					return nil
				}}, nil)
				if lost {
					refused(t, handler, at, nil, http.StatusInternalServerError, "INTERNAL", nil)
				} else {
					refused(t, handler, at, nil, http.StatusNotFound, "STORAGE_NOT_FOUND", map[string]any{"storage": at.storage})
				}
				if files := fixture.dropOffFiles(t); len(files) != 0 {
					t.Errorf("the drop-off still has %q", files)
				}
				fixture.wantNoCopy(t, fixture.id)
			})
		})
	}
}

// TestTheReaderChangesAroundACommit makes the server the reader of a Bucket
// at each moment of a commit of a listing that a client made of it.
func TestTheReaderChangesAroundACommit(t *testing.T) {
	for _, test := range []struct {
		when     string
		refused  bool
		useError string
	}{
		{"before", true, ""},
		{"before it is recorded", true, ""},
		{"before it ends", false, "use_not_finished"},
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
			case "before it ends":
				store.settle = change
			}
			handler := fixture.over(t, store, nil)
			if test.refused {
				refused(t, handler, at, nil, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "storage"})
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

// holding is the fixture's API, whose commits wait as they read their listings:
// reached is sent to as each begins to wait, and closing proceed lets them go on.
func (fixture commitFixture) holding(t *testing.T) (handler http.Handler, reached, proceed chan struct{}) {
	t.Helper()
	reached, proceed = make(chan struct{}), make(chan struct{})
	handler = fixture.whileRead(t, func(ctx context.Context) {
		reached <- struct{}{}
		select {
		case <-proceed:
		case <-ctx.Done():
		}
	})
	return handler, reached, proceed
}

// TestACommitIsAnsweredWhileItsListingIsRead holds a commit as it reads its
// listing. It has been answered with its inventory running, which every reader
// finds. The same commit joins it, and nothing else that would list the storage
// or change the inventory is taken. Once the read goes on, the inventory
// completes and is in use.
func TestACommitIsAnsweredWhileItsListingIsRead(t *testing.T) {
	bothWays(t, func(t *testing.T, fixture commitFixture) {
		at := fixture.listing(t, "run")
		other := fixture.listing(t, "other")
		handler, reached, proceed := fixture.holding(t)
		running := started(t, handler, at, nil, true)
		<-reached
		id := running["id"].(string)
		for name, want := range map[string]any{"status": "running", "attempt": nil, "attempt_started_at": nil, "result": nil, "error": nil, "finished_at": nil, "in_use": false, "storage_id": fixture.id} {
			if running[name] != want {
				t.Errorf("the answer's %s = %v, want %v", name, running[name], want)
			}
		}
		if repeat := started(t, handler, at, nil, false); repeat["id"] != id || repeat["status"] != "running" {
			t.Errorf("the repeat = %v, want %s running", repeat, id)
		}
		if ids := fixture.inventories(t, at.storage); !slices.Equal(ids, []string{id}) {
			t.Errorf("there are the inventories %q, want %s", ids, id)
		}

		busy := map[string]any{"storage_id": fixture.id, "inventory_id": id}
		refused(t, handler, other, nil, http.StatusConflict, "INVENTORY_IN_PROGRESS", busy)
		status, answer := call(t.Context(), t, handler, http.MethodDelete, "/api/v1/inventories/"+id, "", "")
		wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_ACTIVE", busy)
		status, answer = call(t.Context(), t, handler, http.MethodDelete, "/api/v1/storage/"+at.storage+"?force=true", "", "")
		wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_ACTIVE", busy)
		if fixture.inPlace {
			status, answer = call(t.Context(), t, handler, http.MethodPost, "/api/v1/storage/"+at.storage+"/inventories", "application/json", "{}")
			wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_IN_PROGRESS", busy)
		} else {
			status, answer = upload(t, handler, at, "late", "x")
			wantRefusal(t, status, answer, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
			wrong := at
			wrong.digest = "sha256:" + strings.Repeat("0", 64)
			refused(t, handler, wrong, nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "digest_mismatch"})
		}

		close(proceed)
		if inventory := ended(t, handler, id); inventory["status"] != "completed" || inventory["in_use"] != true {
			t.Errorf("the inventory ended as %v, want it completed and in use", inventory)
		}
	})
}

// TestTheSameCommitTenTimesAtOnce sends one commit in ten requests at once: one
// records the inventory, and every other is answered with it, though only two
// commits run at a time.
func TestTheSameCommitTenTimesAtOnce(t *testing.T) {
	bothWays(t, func(t *testing.T, fixture commitFixture) {
		at := fixture.listing(t, "run")
		handler, reached, proceed := fixture.holding(t)
		type answer struct {
			status int
			body   map[string]any
		}
		answers := make(chan answer, 10)
		send := make(chan struct{})
		for range cap(answers) {
			go func() {
				<-send
				status, body := commit(t.Context(), t, handler, at, nil)
				answers <- answer{status, body}
			}()
		}
		close(send)
		statuses, ids := map[int]int{}, map[any]bool{}
		for range cap(answers) {
			got := <-answers
			statuses[got.status]++
			inventory, _ := got.body["inventory"].(map[string]any)
			ids[inventory["id"]] = true
		}
		<-reached
		close(proceed)
		if want := map[int]int{http.StatusCreated: 1, http.StatusOK: 9}; !maps.Equal(statuses, want) || len(ids) != 1 {
			t.Errorf("the answers are %v, of the inventories %v, want %v of one", statuses, ids, want)
		}
		if recorded := fixture.inventories(t, at.storage); len(recorded) != 1 {
			t.Errorf("the record holds the inventories %q, want one", recorded)
		}
	})
}

// TestNoThirdCommitRuns holds the commits of two storages. One to a third is
// refused at once, by a location without a request for it, and is taken once
// they have ended.
func TestNoThirdCommitRuns(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	remote.ServeAlso(t, "other", swathtest.Dataset(t, swathtest.S3Objects))
	fixture := newLocationFixture(t)
	recorded := committed(t, fixture.record.Handler, datasetsRun, nil, true)
	listing := fixture.list(t)
	mustCall(t, fixture.record.Handler, http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+swathtest.JSONFilesystemPath(fixture.disk)+`}}`, http.StatusCreated)
	first, second := fixture.drop(t, "scratch", "upload", "client", listing), fixture.drop(t, "work", "upload", "imported", listing)
	uploads := fixture
	uploads.inPlace = false
	handler, reached, proceed := uploads.holding(t)
	var held []string
	for _, at := range []namedListing{first, second} {
		held = append(held, started(t, handler, at, nil, true)["id"].(string))
		<-reached
	}
	parts := remote.PartReads()
	third := inArchive("s3://datasets/other/")
	refused(t, fixture.record.Handler, third, nil, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
	if repeat := committed(t, fixture.record.Handler, datasetsRun, nil, false); repeat["id"] != recorded["id"] {
		t.Errorf("the repeat = %v, want %v", repeat, recorded["id"])
	}
	if read := remote.PartReads() - parts; read != 0 {
		t.Errorf("the refused commit and the repeat read %d parts, want none", read)
	}
	close(proceed)
	for _, id := range held {
		if inventory := ended(t, handler, id); inventory["status"] != "completed" {
			t.Errorf("a commit that was held ended as %v", inventory)
		}
	}
	committed(t, fixture.record.Handler, third, nil, true)
}

// TestACommitThatIsCanceled cancels one as it reads its listing: it ends
// canceled and leaves no copy. The same commit is taken again.
func TestACommitThatIsCanceled(t *testing.T) {
	bothWays(t, func(t *testing.T, fixture commitFixture) {
		at := fixture.listing(t, "run")
		handler, reached, _ := fixture.holding(t)
		id := started(t, handler, at, nil, true)["id"].(string)
		<-reached
		canceled := mustCall(t, handler, http.MethodPost, "/api/v1/inventories/"+id+"/cancel", "", http.StatusOK)
		if canceled["changed"] != true {
			t.Errorf("cancelInventory = %v, want it changed", canceled)
		}
		if inventory := ended(t, handler, id); inventory["status"] != "canceled" || inventory["cancel_requested_at"] == nil || inventory["result"] != nil {
			t.Errorf("the inventory ended as %v, want it canceled", inventory)
		}
		fixture.wantNoCopy(t, fixture.id)
		if again := committed(t, fixture.record.Handler, at, nil, true); again["id"] == id || again["in_use"] != true {
			t.Errorf("the same commit again = %v, want another inventory, in use", again)
		}
	})
}

// TestAClientLeavesDuringACommit goes away before the inventory is recorded:
// there is none. Once the write is on its way, the commit goes on without it.
func TestAClientLeavesDuringACommit(t *testing.T) {
	for _, test := range []struct {
		moment   string
		recorded bool
		store    func(leave func()) eventStore
	}{
		{"before it is recorded", false, func(leave func()) eventStore {
			return eventStore{insert: func(context.Context) error { leave(); return nil }}
		}},
		{"as the write's answer is lost", true, func(leave func()) eventStore {
			return eventStore{lost: errLostAcknowledgement, get: func(context.Context) error { leave(); return nil }}
		}},
	} {
		t.Run(test.moment, func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				ctx, leave := context.WithCancel(t.Context())
				defer leave()
				store := test.store(leave)
				store.Store = fixture.record.store
				handler := fixture.over(t, store, nil)
				status, answer := commit(ctx, t, handler, at, nil)
				if !test.recorded {
					wantRefusal(t, status, answer, 499, "CANCELED", nil)
					fixture.wantNothing(t, at.storage, fixture.id)
					committed(t, fixture.record.Handler, at, nil, true)
					return
				}
				ids := fixture.inventories(t, at.storage)
				if status != http.StatusCreated || len(ids) != 1 {
					t.Fatalf("commitInventory = %d %v with the inventories %q, want one", status, answer, ids)
				}
				if inventory := ended(t, handler, ids[0]); inventory["status"] != "completed" || inventory["in_use"] != true {
					t.Errorf("the inventory ended as %v, want it completed and in use", inventory)
				}
			})
		})
	}
}

// TestAServerThatStopsDuringACommit stops a server that reads a listing. The
// inventory reads interrupted, for the reason that the server that stopped
// gives, or that another finds when the first could not say. The same commit is
// taken again, and its copy is the one left.
func TestAServerThatStopsDuringACommit(t *testing.T) {
	for _, reason := range []string{"stopped", "process_lost"} {
		t.Run(reason, func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				var id string
				if reason == "stopped" {
					handler, reached, _ := fixture.holding(t)
					id = started(t, handler, at, nil, true)["id"].(string)
					<-reached
					if err := fixture.record.backend.Lister.Close(t.Context()); err != nil {
						t.Fatal(err)
					}
				} else {
					// The row alone is what a process that was killed leaves.
					handler := fixture.over(t, eventStore{Store: fixture.record.store, lost: errLostAcknowledgement, get: func(context.Context) error { return errors.New("the record could not be read") }}, nil)
					refused(t, handler, at, nil, http.StatusInternalServerError, "INTERNAL", nil)
				}

				reopened, closeRecord, err := OpenBackendWith(t.Context(), fixture.record.home, "test", testOptions())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = closeRecord() }()
				reopened.Service.SetPlacement(ownClient)
				again := NewAPIHandler(reopened)
				if id == "" {
					id = fixture.inventories(t, at.storage)[0]
				}
				if inventory := ended(t, again, id); inventory["status"] != "interrupted" || inventory["interruption_reason"] != reason || inventory["result"] != nil {
					t.Errorf("the inventory ended as %v, want it interrupted, %s", inventory, reason)
				}
				inventory := committed(t, again, at, nil, true)
				if inventory["id"] == id || inventory["in_use"] != true {
					t.Errorf("the same commit again = %v, want another inventory, in use", inventory)
				}
				if !fixture.inPlace {
					if got, want := fixture.folders(t), []string{inventory["id"].(string)}; !slices.Equal(got, want) {
						t.Errorf("the storage's folder holds %q, want %q", got, want)
					}
				}
			})
		})
	}
}

// TestCommitsAreLogged has one line for the answer of a commit, one for its end
// and one for a refusal, with no handle and no name.
func TestCommitsAreLogged(t *testing.T) {
	fixture := newCommitFixture(t)
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	fixture.record.backend.Lister.(*storage.InventoryLister).LoggingTo(logger)
	// The commit reads once its answer is logged.
	answered := make(chan struct{})
	backend := fixture.record.backend
	backend.Receiver = fixture.receiver(fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
		return faultInbox{ListingInbox: inbox, copying: func(context.Context) { <-answered }}
	})
	handler := server.NewLoggedHandler(backend, logger)
	at := fixture.listing(t, "run")
	inventory := started(t, handler, at, nil, true)
	close(answered)
	ended(t, fixture.record.Handler, inventory["id"].(string))
	wrong := at
	wrong.digest = "sha256:" + strings.Repeat("0", 64)
	if status, _ := commit(t.Context(), t, handler, wrong, nil); status != http.StatusBadRequest {
		t.Fatalf("commitInventory with another digest = %d", status)
	}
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
		{"level": "INFO", "msg": "commit answered", "storage_id": fixture.id, "inventory_id": inventory["id"], "origin": "client",
			"created": true, "use": true, "status": "running", "manifest_digest": at.digest},
		{"level": "INFO", "msg": "commit ended", "storage_id": fixture.id, "inventory_id": inventory["id"], "status": "completed"},
		{"level": "INFO", "msg": "commit refused", "storage_id": fixture.id, "use": true, "code": "INVALID_INVENTORY"},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Fatalf("log = %v, want %v", lines, want)
	}
}
