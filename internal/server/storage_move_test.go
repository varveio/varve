// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/testtemp"
)

// TestMoveFilesystem moves a Filesystem to the top of another mount,
// checking in the contract's order, and writes nothing to the disk: a
// refused move changes nothing, and a made one keeps every registered
// path's path.
func TestMoveFilesystem(t *testing.T) {
	record := newDiskRecord(t, "one", "two", "three", "four")
	record.creates.volumeID = &testFilesystemVolumeID
	one, two, three, four := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two"), filepath.Join(record.dir, "three"), filepath.Join(record.dir, "four")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(record.path(t, "one/lab"))), http.StatusCreated))
	id := work["id"].(string)
	machine := work["settings"].(map[string]any)["machine_id"].(string)
	scratch := storageOf(record.add(t, body(`"slug": "scratch", `+folder(three)), http.StatusCreated))
	marker := func(top string) string { return filepath.Join(top, ".varveio-fs") }
	move := func(path string) string { return `{"kind": "filesystem", "settings": {"path": ` + quote(path) + `}}` }

	// Not the top of a mount, or not a folder.
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(record.path(t, "two/sub")), http.StatusConflict, "NOT_A_MOUNT",
		`{"path": `+quote(filepath.Join(two, "sub"))+`, "mount_path": `+quote(two)+`, "path_in_mount": "sub"}`)
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move("two"), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`)

	// Its own place is no move.
	status, same := record.serve(t, http.MethodPatch, "/api/v1/storage/work", move(one+"/"))
	if status != http.StatusOK {
		t.Fatalf("own place: %d %v", status, same)
	}
	wantJSON(t, same, jsonText(t, work))

	// Another Filesystem's place, whatever marker is there.
	putMarker(t, three, id+"\n")
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(three), http.StatusConflict, "STORAGE_CONFLICT",
		`{"storage_id": "`+scratch["id"].(string)+`", "slug": "scratch", "field": "settings.path"}`)

	// A marker that is not work's own.
	putMarker(t, two, scratch["id"].(string)+"\n")
	failure := record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "recorded_elsewhere", "marker_path": `+quote(marker(two))+`, "marker_id": "`+scratch["id"].(string)+`",
		"found_path": `+quote(two)+`, "storage_id": "`+scratch["id"].(string)+`", "slug": "scratch", "machine_id": "`+machine+`",
		"recorded_path": `+quote(three)+`}`)
	if message := failure["message"].(string); message == "" {
		t.Fatal("no message")
	}
	putMarker(t, two, "fs_d6jc2s8fctc5g3p2m7g0\n")
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "unknown_id", "marker_path": `+quote(marker(two))+`, "marker_id": "fs_d6jc2s8fctc5g3p2m7g0", "found_path": `+quote(two)+`}`)
	removeMarker(t, two)
	testtemp.Symlink(t, marker(three), marker(two))
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "unreadable", "marker_path": `+quote(marker(two))+`, "marker_id": null, "found_path": `+quote(two)+`}`)
	removeMarker(t, two)

	// No marker, and work requires none: moved on the caller's word, with
	// the rest of the patch, and nothing written to the disk.
	moved := record.patchOK(t, "work", `{"slug": "disk", "kind": "filesystem", "settings": {"path": `+quote(two)+`}}`)
	wantJSON(t, []any{moved["id"], moved["slug"], moved["uri"], moved["settings"]},
		`["`+id+`", "disk", `+quote(fileuri.FromPath(two))+`, {"machine_id": "`+machine+`", "path": `+quote(two)+`, "marker_required": false, "boot_volume_group": null, "volume_id": `+wantFilesystemVolumeID+`}]`)
	if record.marker(t, two) != "" || record.marker(t, one) != "" {
		t.Fatal("the move wrote a marker")
	}
	_, lab := record.serve(t, http.MethodGet, "/api/v1/storage/disk/path?path=lab", "")
	wantJSON(t, lab["path"], `"lab"`)

	// work's own marker at the new place: moved, and requiring it from then
	// on; the old place's marker is never looked at, present or absent.
	putMarker(t, one, id+"\n")
	putMarker(t, four, id+"\n")
	backHome := record.patchOK(t, "disk", move(four))
	wantJSON(t, backHome["settings"].(map[string]any)["marker_required"], `true`)
	removeMarker(t, four)
	putMarker(t, two, id+"\n")
	wantJSON(t, record.patchOK(t, "disk", move(two))["settings"].(map[string]any)["path"], quote(two))

	// No marker where a Filesystem that requires its own is moved: refused,
	// with the old place's marker present or not.
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move(four), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "missing", "marker_path": `+quote(marker(four))+`, "marker_id": null, "found_path": `+quote(four)+`, "storage_id": "`+id+`", "slug": "disk"}`)
	removeMarker(t, two)
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move(four), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "missing", "marker_path": `+quote(marker(four))+`, "marker_id": null, "found_path": `+quote(four)+`, "storage_id": "`+id+`", "slug": "disk"}`)

	// A Filesystem of another machine, before any disk of the server's is
	// looked at: even a path that is no folder here.
	record.moveToOtherMachine(t, id)
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move("/no/such/folder"), http.StatusConflict, "ON_OTHER_MACHINE",
		`{"machine_id": "`+record.machineOf(t, id)+`", "storage_id": "`+id+`"}`)
}

// patchOK applies a patch and fails unless it is answered 200.
func (record diskRecord) patchOK(t *testing.T, storageParam, patch string) map[string]any {
	t.Helper()
	status, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+storageParam, patch)
	if status != http.StatusOK {
		t.Fatalf("patch %s %s: %d %v", storageParam, patch, status, answer)
	}
	return answer
}

// TestMoveFilesystemOffTheBootDataVolume moves a Filesystem recorded with a
// boot volume group to an ordinary mount: the group, and with it the
// firmlinks, stays behind.
func TestMoveFilesystemOffTheBootDataVolume(t *testing.T) {
	record := newDiskRecord(t, "Data", "disk")
	data := storageOf(record.add(t, body(`"slug": "data", `+folder(record.path(t, "Data"))), http.StatusCreated))
	id := data["id"].(string)
	group := `{"root": "/", "firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`
	if _, err := record.db(t).Exec(`UPDATE storage_resources SET boot_volume_group = ? WHERE storage_id = ?`, group, storageValue(t, id)); err != nil {
		t.Fatal(err)
	}
	_, recorded := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	wantJSON(t, recorded["settings"].(map[string]any)["boot_volume_group"], `{"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`)

	record.patchOK(t, "data", `{"kind": "filesystem", "settings": {"path": `+quote(filepath.Join(record.dir, "disk"))+`}}`)
	_, moved := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	wantJSON(t, moved["settings"].(map[string]any)["boot_volume_group"], `null`)
}
