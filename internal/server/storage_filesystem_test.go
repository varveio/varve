// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// add posts a createStorage body for the folder and fails unless it is
// answered with status.
func (record diskRecord) add(t *testing.T, members string, status int) map[string]any {
	t.Helper()
	got, answer := record.serve(t, http.MethodPost, "/api/v1/storage", members)
	if got != status {
		t.Fatalf("add %s: got %d %v, want %d", members, got, answer, status)
	}
	return answer
}

// refused fails unless the request is refused with status, code and
// details, and leaves every storage and path of the record, and every
// marker at a top, as they were.
func (record diskRecord) refused(t *testing.T, method, target, body string, status int, code, details string) map[string]any {
	t.Helper()
	before := record.state(t)
	got, answer := record.serve(t, method, target, body)
	failure, _ := answer["error"].(map[string]any)
	if got != status || failure["code"] != code {
		t.Fatalf("%s %s %s: got %d %v, want %d %s", method, target, body, got, answer, status, code)
	}
	wantJSON(t, failure["details"], details)
	wantJSON(t, record.state(t), jsonText(t, before))

	return failure
}

// state is every storage, every registered path and every marker at a top.
func (record diskRecord) state(t *testing.T) map[string]any {
	t.Helper()
	_, listed := record.serve(t, http.MethodGet, "/api/v1/storage", "")
	markers := map[string]string{}
	for top := range record.tops {
		markers[top] = record.marker(t, top)
	}

	return map[string]any{"storage": listed, "paths": record.paths(t), "markers": markers}
}

// paths is every registered path of the record, with its storage and the
// times it was registered and last changed, read from the database.
func (record diskRecord) paths(t *testing.T) []string {
	t.Helper()
	rows, err := record.db(t).Query(`SELECT
  hex(resources.storage_id),
  paths.path,
  paths.registered_at,
  paths.updated_at
FROM paths
JOIN storages AS resources ON resources.storage_pk = paths.storage_pk
ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var paths []string
	for rows.Next() {
		var id, path, registered, updated string
		if err := rows.Scan(&id, &path, &registered, &updated); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, strings.Join([]string{id, path, registered, updated}, " "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return paths
}

// marker is what the marker at top is: its content, "symlink", "folder", or
// "" when there is none.
func (record diskRecord) marker(t *testing.T, top string) string {
	t.Helper()
	file := filepath.Join(top, ".varveio-fs")
	info, err := os.Lstat(file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ""
	case err != nil:
		t.Fatal(err)
	case info.Mode()&os.ModeSymlink != 0,
		runtime.GOOS == "windows" && info.Mode()&os.ModeIrregular != 0:
		// Windows also reports junctions as irregular entries.
		return "symlink"
	case info.IsDir():
		return "folder"
	}
	content, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// putMarker writes a marker holding content at top, as a person does.
func putMarker(t *testing.T, top, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(top, ".varveio-fs"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeMarker(t *testing.T, top string) {
	t.Helper()
	if err := os.Remove(filepath.Join(top, ".varveio-fs")); err != nil {
		t.Fatal(err)
	}
}

const testFilesystemUUID = "11111111-1111-4111-8111-111111111111"

const wantFilesystemVolumeID = `{"kind":"fs_uuid","value":"` + testFilesystemUUID + `"}`

var testFilesystemVolumeID = storage.VolumeID{Kind: swathlocal.VolumeIDFSUUID, Value: testFilesystemUUID}

// TestCreateFilesystem adds the mount that holds a folder, registers the
// folder in it with a first look, repeats safely, and refuses what the
// contract names before it writes anything, to the record or the disk.
func TestCreateFilesystem(t *testing.T) {
	record := newDiskRecord(t, "disk")
	record.creates.volumeID = &testFilesystemVolumeID
	disk := filepath.Join(record.dir, "disk")
	lab := record.path(t, "disk/lab")
	if err := os.WriteFile(filepath.Join(lab, "a.txt"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}

	added := record.add(t, body(`"slug": "work", "tags": {"site": "lab-2"}, `+folder(lab)), http.StatusCreated)
	work := storageOf(added)
	wantJSON(t, without(work, "id", "created_at", "updated_at", "filesystem"), `{"slug": "work", "kind": "filesystem",
		"uri": `+quote(diskTestURI(disk))+`, "description": null, "tags": {"site": "lab-2"}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": null, "inventory_id": null, "inventory_use": null,
		"protocol": null, "options": null, "pricing_settings": null, "cloud_account_id": null, "pricing": null}`)
	wantJSON(t, without(work["filesystem"].(map[string]any), "machine_id"), `{"path": `+quote(disk)+`, "marker_required": false, "boot_volume_group": null, "volume_id": `+wantFilesystemVolumeID+`}`)
	registration := added["registration_result"].(map[string]any)
	wantJSON(t, []any{added["created"], added["marker"], registration["created"], registration["changed"], registration["refresh"].(map[string]any)["outcome"]},
		`[true, null, true, true, "succeeded"]`)
	wantJSON(t, registration["registration"].(map[string]any)["path"], `"lab"`)
	wantJSON(t, registration["registration"].(map[string]any)["observation"].(map[string]any)["subtree"].(map[string]any)["file_count"], `1`)

	// A repeat adds nothing and reads nothing; another folder of the disk
	// is registered in the same Filesystem.
	repeat := record.add(t, body(folder(lab)), http.StatusOK)
	wantJSON(t, storageOf(repeat), jsonText(t, work))
	wantJSON(t, []any{repeat["created"], repeat["registration_result"].(map[string]any)["created"], repeat["registration_result"].(map[string]any)["refresh"].(map[string]any)["outcome"]},
		`[false, false, "skipped"]`)
	other := record.add(t, body(`"slug": "work", `+folder(record.path(t, "disk/other"))), http.StatusOK)
	wantJSON(t, storageOf(other), jsonText(t, work))
	wantJSON(t, other["registration_result"].(map[string]any)["registration"].(map[string]any)["path"], `"other"`)
	top := record.add(t, body(folder(disk)), http.StatusOK)
	wantJSON(t, top["registration"], `null`)

	// A repeat that differs is refused before its folder is registered.
	id := work["id"].(string)
	third := record.path(t, "disk/third")
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "second", `+folder(third)),
		http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+id+`", "slug": "work", "field": "slug"}`)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"tags": {"site": "lab-2", "team": "x"}, `+folder(third)),
		http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+id+`", "slug": "work", "field": "tags.team"}`)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"live_listing": false, `+folder(third)),
		http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+id+`", "slug": "work", "field": "live_listing"}`)

	// What the request boundary and the disk refuse.
	record.path(t, "disk/lab/deeper")
	link := filepath.Join(record.dir, "link")
	testtemp.Symlink(t, lab, link)
	for _, test := range []struct {
		body    string
		status  int
		code    string
		details string
	}{
		{body(folder(lab, `"mount_only": true`)), http.StatusConflict, "NOT_A_MOUNT", `{"path": ` + quote(lab) + `, "mount_path": ` + quote(disk) + `, "path_in_mount": "lab"}`},
		{body(`"cloud_account_id": "ca_d6jc2tgfctc5g3p2m7h0", ` + folder(lab)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{body(folder("disk/lab")), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{body(folder(link)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{body(folder(filepath.Join(link, "deeper"))), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{body(folder(filepath.Join(record.dir, "missing"))), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{body(`"slug": "Work", ` + folder(lab)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`},
		{body(`"tags": {"varve.x": "y"}, ` + folder(lab)), http.StatusBadRequest, "INVALID_KEY", `{"key": "varve.x", "reason": "reserved"}`},
		{body(folder(lab, `"other": true`)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.other"}`},
	} {
		record.refused(t, http.MethodPost, "/api/v1/storage", test.body, test.status, test.code, test.details)
	}
	if got := record.marker(t, disk); got != "" {
		t.Fatalf("an add without write_marker left a marker %q", got)
	}
}

// TestCreateStorageInAnotherSpelling adds a storage, then the same one by
// another spelling of its address: the record holds one row, and its schema
// compares addresses as text.
func TestCreateStorageInAnotherSpelling(t *testing.T) {
	record := newDiskRecord(t, "disk")
	disk := filepath.Join(record.dir, "disk")
	machine, _ := record.add(t, body(folder(disk)), http.StatusCreated)["storage"].(map[string]any)
	if repeated := storageOf(record.add(t, body(folder(disk+string(filepath.Separator))), http.StatusOK)); repeated["id"] != machine["id"] {
		t.Errorf("the folder with a separator at its end is %v, want %v", repeated["id"], machine["id"])
	}

	remote := func(uri string) string { return `"uri": "` + uri + `"` }
	external := func(uri string) string { return `"filesystem": {"external_uri": "` + uri + `"}` }
	bucket := func(endpoint string) string {
		return `"uri": "s3://example", "options": {"region": "us-east-1", "endpoint_url": "` + endpoint + `"}`
	}
	for _, test := range []struct {
		slug, plain string
		same        []string
		// other adds the address import-only when plain does not, and the
		// other way round.
		other []string
	}{
		{"listed", remote("hdfs://t1/"), []string{remote("hdfs://t1"), remote("hdfs://T1"), remote("hdfs://t1:8020/")}, []string{external("hdfs://t1/"), external("HDFS://T1")}},
		{"imported", external("hdfs://t2/"), []string{external("hdfs://t2"), external("hdfs://T2:8020")}, []string{remote("hdfs://t2/"), remote("hdfs://T2")}},
		{"minio", bucket("https://MinIO.example:443/"), []string{bucket("https://minio.example"), bucket("https://minio.example//")}, nil},
	} {
		slug := `"slug": "` + test.slug + `", `
		added := storageOf(record.add(t, body(slug+test.plain), http.StatusCreated))
		for _, same := range test.same {
			if repeated := storageOf(record.add(t, body(slug+same), http.StatusOK)); repeated["id"] != added["id"] {
				t.Errorf("%s added %v, want the storage of %s, %v", same, repeated["id"], test.plain, added["id"])
			}
		}
		for _, other := range test.other {
			record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "other", `+other), http.StatusConflict, "STORAGE_CONFLICT",
				`{"storage_id": "`+added["id"].(string)+`", "slug": "`+test.slug+`", "field": "protocol"}`)
		}
	}
}

// TestCreateFilesystemWithoutASlug adds a Filesystem with no slug whatever
// its mount point is called, a capital, a space, a letter outside ASCII or
// a lowercase word, and reads it back with a null slug; slug null is
// omission for a Filesystem only. A slug that is given is kept, and one in
// use is refused, a Filesystem's too.
func TestCreateFilesystemWithoutASlug(t *testing.T) {
	record := newDiskRecord(t, "scratch", "Data", "Données A", "other")
	var ids []string
	for _, top := range []string{"Data", "Données A", "scratch"} {
		added := storageOf(record.add(t, body(folder(filepath.Join(record.dir, top))), http.StatusCreated))
		wantJSON(t, added["slug"], `null`)
		status, shown := record.serve(t, http.MethodGet, "/api/v1/storage/"+added["id"].(string), "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %v", added["id"], status, shown)
		}
		wantJSON(t, shown["slug"], `null`)
		wantJSON(t, shown["filesystem"].(map[string]any)["path"], quote(filepath.Join(record.dir, top)))
		ids = append(ids, added["id"].(string))
	}
	if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
		t.Fatalf("IDs = %v, want three", ids)
	}

	other := storageOf(record.add(t, body(`"slug": null, `+folder(filepath.Join(record.dir, "other"))), http.StatusCreated))
	wantJSON(t, other["slug"], `null`)
	record.refused(t, http.MethodPost, "/api/v1/storage", `{"slug": null, "uri": "s3://example", "options": {"region": "eu-west-1"}}`,
		http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)

	repeat := storageOf(record.add(t, body(folder(filepath.Join(record.dir, "Data"))), http.StatusOK))
	wantJSON(t, repeat["slug"], `null`)
	status, named := record.serve(t, http.MethodPatch, "/api/v1/storage/"+ids[0], `{"slug": "scratch"}`)
	if status != http.StatusOK {
		t.Fatalf("PATCH %s = %d %v", ids[0], status, named)
	}
	wantJSON(t, named["slug"], `"scratch"`)
	record.refused(t, http.MethodPatch, "/api/v1/storage/"+ids[1], `{"slug": "scratch"}`,
		http.StatusConflict, "SLUG_IN_USE", `{"slug": "scratch", "resource": "filesystem", "id": "`+ids[0]+`"}`)
}

// TestCreateFilesystemOnADiskAtTheRoot adds the disk mounted at /, which
// has no slug, the folder is the whole path below /, and the
// marker is /.varveio-fs, which this test never writes.
func TestCreateFilesystemOnADiskAtTheRoot(t *testing.T) {
	record := newDiskRecord(t)
	root := filepath.VolumeName(record.dir) + string(filepath.Separator)
	rootMarker := filepath.Join(root, ".varveio-fs")
	if _, err := os.Lstat(rootMarker); err == nil {
		t.Skipf("the machine's %s holds a .varveio-fs", root)
	}
	lab := record.path(t, "lab")
	record.creates.fail = syscall.EROFS

	added := record.add(t, body(folder(lab, `"write_marker": true`)), http.StatusCreated)
	wantJSON(t, storageOf(added)["slug"], `null`)
	wantJSON(t, storageOf(added)["filesystem"].(map[string]any)["path"], quote(root))
	wantJSON(t, storageOf(added)["uri"], quote(diskTestURI(root)))
	wantJSON(t, added["registration_result"].(map[string]any)["registration"].(map[string]any)["path"], quote(filepath.ToSlash(strings.TrimPrefix(lab, root))))
	marker := added["marker"].(map[string]any)
	wantJSON(t, []any{marker["path"], marker["outcome"]}, `[`+quote(rootMarker)+`, "failed"]`)
	wantJSON(t, marker["error"].(map[string]any)["details"], `{"reason": "not_writable", "marker_path": `+quote(rootMarker)+`, "marker_id": null, "found_path": `+quote(root)+`}`)
}

// TestMarkerConflictNamesAFilesystemWithoutASlugByItsRoot: a refusal's
// message names a Filesystem that has no slug by its machine and the path
// it is recorded at, and its details by its ID with a null slug.
func TestMarkerConflictNamesAFilesystemWithoutASlugByItsRoot(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	added := storageOf(record.add(t, body(folder(one)), http.StatusCreated))
	id := added["id"].(string)
	machineID := added["filesystem"].(map[string]any)["machine_id"].(string)
	status, machine := record.serve(t, http.MethodGet, "/api/v1/machines/"+machineID, "")
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %v", machineID, status, machine)
	}

	putMarker(t, two, id+"\n")
	marker := filepath.Join(two, ".varveio-fs")
	failure := record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(two)),
		http.StatusConflict, "MARKER_CONFLICT", `{"reason": "recorded_elsewhere", "marker_path": `+quote(marker)+`,
		"marker_id": "`+id+`", "found_path": `+quote(two)+`, "storage_id": "`+id+`", "slug": null, "machine_id": "`+machineID+`",
		"recorded_path": `+quote(one)+`}`)
	want := "the marker " + marker + " names the Filesystem " + machine["slug"].(string) + ":" + one + ", which is recorded at " + one
	if message := failure["message"].(string); message != want {
		t.Fatalf("message = %q, want %q", message, want)
	}
}

// TestCreateFilesystemMarkers refuses a mount whose top holds a marker that
// is not the recorded Filesystem's own, and writes nothing, to the record
// or the disk.
func TestCreateFilesystemMarkers(t *testing.T) {
	record := newDiskRecord(t, "one", "two", "three")
	one, two, three := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two"), filepath.Join(record.dir, "three")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))
	id := work["id"].(string)
	machine := work["filesystem"].(map[string]any)["machine_id"].(string)
	marker := func(top string) string { return filepath.Join(top, ".varveio-fs") }

	// A second record's marker, or a clone's: the ID is unknown here.
	putMarker(t, two, "fs_d6jc2s8fctc5g3p2m7g0\n")
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "two", `+folder(two, `"write_marker": true`)),
		http.StatusConflict, "MARKER_CONFLICT", `{"reason": "unknown_id", "marker_path": `+quote(marker(two))+`,
		"marker_id": "fs_d6jc2s8fctc5g3p2m7g0", "found_path": `+quote(two)+`}`)

	// work's own marker at another mount: the disk is work, recorded at one.
	putMarker(t, two, id+"\n")
	failure := record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(record.path(t, "two/lab"))),
		http.StatusConflict, "MARKER_CONFLICT", `{"reason": "recorded_elsewhere", "marker_path": `+quote(marker(two))+`,
		"marker_id": "`+id+`", "found_path": `+quote(two)+`, "storage_id": "`+id+`", "slug": "work", "machine_id": "`+machine+`",
		"recorded_path": `+quote(one)+`}`)
	// The message names no command: the command line builds the step for its own shell.
	if message, want := failure["message"].(string), "the marker "+marker(two)+" names the Filesystem work, which is recorded at "+one; message != want {
		t.Fatalf("message = %q, want %q", message, want)
	}

	// A marker that cannot be used: a symbolic link (to work's own marker),
	// a folder, two IDs, or no ID.
	putMarker(t, one, id+"\n")
	removeMarker(t, two)
	testtemp.Symlink(t, marker(one), marker(two))
	unreadable := `{"reason": "unreadable", "marker_path": ` + quote(marker(two)) + `, "marker_id": null, "found_path": ` + quote(two) + `}`
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "two", `+folder(two, `"write_marker": true`)), http.StatusConflict, "MARKER_CONFLICT", unreadable)
	removeMarker(t, two)
	if err := os.Mkdir(marker(two), 0o755); err != nil {
		t.Fatal(err)
	}
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "two", `+folder(two, `"write_marker": true`)), http.StatusConflict, "MARKER_CONFLICT", unreadable)
	if err := os.Remove(marker(two)); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{id + "\n" + id + "\n", "not an ID\n", ""} {
		putMarker(t, two, content)
		record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "two", `+folder(two)), http.StatusConflict, "MARKER_CONFLICT", unreadable)
	}

	// A marker of a Filesystem of another machine.
	putMarker(t, three, id+"\n")
	record.moveToOtherMachine(t, id)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "three", `+folder(three)),
		http.StatusConflict, "MARKER_CONFLICT", `{"reason": "other_machine", "marker_path": `+quote(marker(three))+`,
		"marker_id": "`+id+`", "found_path": `+quote(three)+`, "storage_id": "`+id+`", "slug": "work", "machine_id": "`+record.machineOf(t, id)+`",
		"recorded_path": `+quote(one)+`}`)
}

// TestCreateFilesystemWritesItsMarker creates the marker only when asked,
// only where there is none, exclusively; a file that cannot be created
// leaves the Filesystem added, and one that appears first is never
// replaced.
func TestCreateFilesystemWritesItsMarker(t *testing.T) {
	record := newDiskRecord(t, "one", "two", "three")
	one, two, three := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two"), filepath.Join(record.dir, "three")

	added := record.add(t, body(`"slug": "work", `+folder(record.path(t, "one/lab"), `"write_marker": true`)), http.StatusCreated)
	id := storageOf(added)["id"].(string)
	wantJSON(t, added["marker"], `{"path": `+quote(filepath.Join(one, ".varveio-fs"))+`, "outcome": "written", "error": null}`)
	wantJSON(t, storageOf(added)["filesystem"].(map[string]any)["marker_required"], `true`)
	if got := record.marker(t, one); got != id+"\n" {
		t.Fatalf("marker = %q", got)
	}
	if got := record.marker(t, filepath.Join(one, "lab")); got != "" {
		t.Fatalf("a marker was written in the folder: %q", got)
	}

	repeat := record.add(t, body(folder(one, `"write_marker": true`)), http.StatusOK)
	wantJSON(t, repeat["marker"], `{"path": `+quote(filepath.Join(one, ".varveio-fs"))+`, "outcome": "present", "error": null}`)
	wantJSON(t, storageOf(repeat), jsonText(t, storageOf(added)))

	// A mount that cannot be written: added all the same, and requiring no
	// marker.
	denyMarkerCreation(t, record, two)
	failed := record.add(t, body(`"slug": "two", `+folder(two, `"write_marker": true`)), http.StatusCreated)
	wantJSON(t, storageOf(failed)["filesystem"].(map[string]any)["marker_required"], `false`)
	outcome := failed["marker"].(map[string]any)
	wantJSON(t, []any{outcome["outcome"], outcome["error"].(map[string]any)["code"], outcome["error"].(map[string]any)["details"]},
		`["failed", "MARKER_CONFLICT", {"reason": "not_writable", "marker_path": `+quote(filepath.Join(two, ".varveio-fs"))+`, "marker_id": null, "found_path": `+quote(two)+`}]`)
	record.refused(t, http.MethodPost, "/api/v1/storage/two/marker", "", http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "not_writable", "marker_path": `+quote(filepath.Join(two, ".varveio-fs"))+`, "marker_id": null, "found_path": `+quote(two)+`}`)
	if got := record.marker(t, two); got != "" {
		t.Fatalf("marker = %q", got)
	}

	// Another writer's file appears between the look and the write: it
	// stays as it is.
	record.creates.fail = nil
	record.creates.before = func(directory string) { putMarker(t, directory, "fs_d6jc2s8fctc5g3p2m7g0\n") }
	lost := record.add(t, body(`"slug": "three", `+folder(three, `"write_marker": true`)), http.StatusCreated)
	outcome = lost["marker"].(map[string]any)
	wantJSON(t, []any{outcome["outcome"], outcome["error"].(map[string]any)["details"].(map[string]any)["reason"]}, `["failed", "unknown_id"]`)
	wantJSON(t, storageOf(lost)["filesystem"].(map[string]any)["marker_required"], `false`)
	if got := record.marker(t, three); got != "fs_d6jc2s8fctc5g3p2m7g0\n" {
		t.Fatalf("marker = %q", got)
	}
}

// TestFilesystemPathRefusesAParentComponent names a folder as
// one/link/.., where link leads to another mount: cleaning the path would
// erase the link and add or move to one. An add and a move refuse it.
func TestFilesystemPathRefusesAParentComponent(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one := filepath.Join(record.dir, "one")
	testtemp.Symlink(t, record.path(t, "two/sub"), filepath.Join(one, "link"))
	through := filepath.Join(one, "link") + "/.."

	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "work", `+folder(through, `"write_marker": true`)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)
	record.add(t, body(`"slug": "work", `+folder(filepath.Join(record.dir, "two"))), http.StatusCreated)
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", `{"filesystem": {"path": `+quote(through)+`}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)
}

func TestAddFilesystemReportsMountCheckSkipped(t *testing.T) {
	record := newDiskRecord(t, "disk")
	top := filepath.Join(record.dir, "disk")
	inside := record.path(t, "disk/inside")
	store := record.adds.Store
	service := teststorage.New(store, storage.Machine{
		Files:   localfs.Inspector{},
		Markers: localfs.MarkerDisk{},
		Locate: func(context.Context, string) (mounts.Location, error) {
			return mounts.Location{}, mounts.ErrNoLookup
		},
	}, storage.Readers{}, nil, nil)

	record.handler = responsecheck.Handler(t, NewHandler(Backend{Service: service, Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store}))

	record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(inside, `"write_marker": true`)),
		http.StatusNotImplemented, "NOT_IMPLEMENTED", `{"mount_check_skipped": true}`)
	if _, err := os.Lstat(filepath.Join(top, ".varveio-fs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("marker must be absent after refusal; stat error: %v", err)
	}
}

// TestAddFilesystemRechecksTheMountBeforeItWrites unmounts the folder's
// mount after the add has read it and before the add's transaction
// writes. The add, new or repeated, is refused and writes nothing.
func TestAddFilesystemRechecksTheMountBeforeItWrites(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	record.add(t, body(`"slug": "two", `+folder(two)), http.StatusCreated)
	record.path(t, "one/inside")
	record.path(t, "two/inside")

	for _, top := range []string{one, two} {
		_, listed := record.serve(t, http.MethodGet, "/api/v1/storage", "")
		paths := record.paths(t)
		record.creates.afterRead = func(string) { record.unmount(filepath.Base(top)) }

		status, answer := record.serve(t, http.MethodPost, "/api/v1/storage", body(folder(filepath.Join(top, "inside"))))
		if failure, _ := answer["error"].(map[string]any); status != http.StatusServiceUnavailable || failure["code"] != "UNAVAILABLE" {
			t.Fatalf("an add whose mount went away: %d %v, want 503 UNAVAILABLE", status, answer)
		}
		_, after := record.serve(t, http.MethodGet, "/api/v1/storage", "")
		wantJSON(t, after, jsonText(t, listed))
		wantJSON(t, record.paths(t), jsonText(t, paths))

		record.creates.afterRead = nil
		record.mount(t, filepath.Base(top))
	}
}

// TestWriteStorageMarker answers writeStorageMarker on the wire: the
// Filesystem with its marker outcome, by slug or by ID, the force member
// read from the body, an unknown member refused, and a refusal with its
// details. internal/storage TestWriteStorageMarker holds the outcomes and
// the order of the refusals.
func TestWriteStorageMarker(t *testing.T) {
	record := newDiskRecord(t, "one")
	one := filepath.Join(record.dir, "one")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))
	id := work["id"].(string)
	markerOne := filepath.Join(one, ".varveio-fs")

	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", `{"Force": true}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "Force"}`)

	record.creates.fail = syscall.EACCES
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", "", http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "not_writable", "marker_path": `+quote(markerOne)+`, "marker_id": null, "found_path": `+quote(one)+`}`)
	record.creates.fail = nil

	status, written := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", "")
	if status != http.StatusOK {
		t.Fatalf("write: %d %v", status, written)
	}
	wantJSON(t, written["marker"], `{"path": `+quote(markerOne)+`, "outcome": "written", "error": null}`)
	wantJSON(t, storageOf(written)["filesystem"].(map[string]any)["marker_required"], `true`)
	if got := record.marker(t, one); got != id+"\n" {
		t.Fatalf("marker = %q", got)
	}
	_, present := record.serve(t, http.MethodPost, "/api/v1/storage/"+id+"/marker", `{}`)
	wantJSON(t, present["marker"], `{"path": `+quote(markerOne)+`, "outcome": "present", "error": null}`)
	wantJSON(t, storageOf(present), jsonText(t, storageOf(written)))

	removeMarker(t, one)
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": false}`, http.StatusConflict, "STORAGE_UNREACHABLE",
		`{"storage_id": "`+id+`", "reason": "marker_missing"}`)
	_, forced := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": true}`)
	wantJSON(t, forced["marker"].(map[string]any)["outcome"], `"written"`)
}

// moveToOtherMachine records the Filesystem id on another machine of the
// record, rig.
func (record diskRecord) moveToOtherMachine(t *testing.T, id string) {
	t.Helper()
	db := record.db(t)
	stamp := time.Now().UnixMicro()
	if _, err := db.Exec(`INSERT OR IGNORE INTO machines (
  machine_id,
  slug,
  created_at,
  updated_at
) VALUES (randomblob(12), 'rig', ?, ?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	value := storageValue(t, id)
	if _, err := db.Exec(`UPDATE storages
SET machine_pk = (SELECT machine_pk FROM machines WHERE slug = 'rig')
WHERE storage_id = ?`, value); err != nil {
		t.Fatal(err)
	}
}

// machineOf is the ID of the machine the Filesystem id is recorded on.
func (record diskRecord) machineOf(t *testing.T, id string) string {
	t.Helper()
	_, stored := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	return stored["filesystem"].(map[string]any)["machine_id"].(string)
}

func (record diskRecord) db(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", record.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// storageValue is the stored bytes of a Filesystem's ID.
func storageValue(t *testing.T, id string) []byte {
	t.Helper()
	parsed, err := extid.ParseStorageID(id)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Payload[:]
}

// TestAFilesystemAddAnswersTheFolderItRegistered adds a Filesystem whose
// folder the add registers; another call removes the folder and registers
// it again, with a description and no refresh, after the add commits and
// before its first observation claims the folder, or after that
// observation is published and before the add answers. Either way the add
// answers the registration it made, never the other call's, and the other
// call's stays unobserved: a first observation that finds the folder
// replaced failed with PATH_NOT_REGISTERED.
func TestAFilesystemAddAnswersTheFolderItRegistered(t *testing.T) {
	for _, published := range []bool{false, true} {
		record := newDiskRecord(t, "disk")
		lab := record.path(t, "disk/lab")
		replace := func() { replaceFolder(t, record, "work", "lab") }
		if published {
			record.adds.published = func() {
				record.adds.published = nil
				replace()
			}
		} else {
			record.adds.after = func() {
				record.adds.after = nil
				replace()
			}
		}

		added := record.add(t, body(`"slug": "work", `+folder(lab)), http.StatusCreated)
		result := added["registration_result"].(map[string]any)
		registration := result["registration"].(map[string]any)
		refresh := result["refresh"].(map[string]any)
		if result["created"] != true || registration["path"] != "lab" || registration["description"] != nil {
			t.Fatalf("published %t: registration = %v, want the folder the add registered", published, result)
		}
		if published && (refresh["outcome"] != "succeeded" || registration["observation"] == nil) {
			t.Fatalf("published %t: refresh %v, observation %v, want the one the add published", published, refresh, registration["observation"])
		}
		if failure, _ := refresh["error"].(map[string]any); !published && (refresh["outcome"] != "failed" || failure["code"] != "PATH_NOT_REGISTERED" || registration["observation"] != nil) {
			t.Fatalf("published %t: refresh %v, observation %v, want failed with PATH_NOT_REGISTERED", published, refresh, registration["observation"])
		}

		_, stored := record.serve(t, http.MethodGet, "/api/v1/storage/work/path?path=lab", "")
		if stored["description"] != "a replacement" || stored["observation"] != nil {
			t.Fatalf("published %t: stored = %v, want the other call's registration, unobserved", published, stored)
		}
	}
}

// TestAFilesystemAddAnswersWhatItsOwnFoldersWrote registers Varve's own
// folders after an add, as the server does: what that writes on the add's
// folder is in the answer, unless it removed the folder and registered it
// again, when the answer is the registration the add made.
func TestAFilesystemAddAnswersWhatItsOwnFoldersWrote(t *testing.T) {
	record := newDiskRecord(t, "disk")
	record.adds.ownFolders = func(_ context.Context, id extid.StorageID) {
		record.adds.ownFolders = nil
		if status, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+id.String()+"/path?path=lab", `{"tags": {"owner": "varve"}}`); status != http.StatusOK {
			t.Errorf("tag the folder: %d %v", status, answer)
		}
	}
	added := record.add(t, body(`"slug": "work", `+folder(record.path(t, "disk/lab"))), http.StatusCreated)
	registration := added["registration_result"].(map[string]any)["registration"].(map[string]any)
	wantJSON(t, registration["tags"], `{"owner": "varve"}`)

	record.adds.ownFolders = func(context.Context, extid.StorageID) {
		record.adds.ownFolders = nil
		replaceFolder(t, record, "work", "other")
	}
	added = record.add(t, body(folder(record.path(t, "disk/other"))), http.StatusOK)
	result := added["registration_result"].(map[string]any)
	refresh := result["refresh"].(map[string]any)
	failure, _ := refresh["error"].(map[string]any)
	if result["registration"].(map[string]any)["description"] != nil || refresh["outcome"] != "failed" || failure["code"] != "PATH_NOT_REGISTERED" {
		t.Fatalf("registration = %v, want the one the add made, its observation failed with PATH_NOT_REGISTERED", result)
	}
}

// replaceFolder removes path from the storage and registers it again with
// a description and no refresh, as a concurrent call could.
func replaceFolder(t *testing.T, record diskRecord, storage, path string) {
	t.Helper()
	if status, answer := record.serve(t, http.MethodDelete, "/api/v1/storage/"+storage+"/path?path="+path+"&force=true", ""); status != http.StatusOK {
		t.Errorf("unregister %s: %d %v", path, status, answer)
	}
	created := `{"path": ` + quote(filepath.ToSlash(path)) + `, "description": "a replacement", "refresh": false}`
	if status, answer := record.serve(t, http.MethodPost, "/api/v1/storage/"+storage+"/paths", created); status != http.StatusCreated {
		t.Errorf("register %s: %d %v", path, status, answer)
	}
}
