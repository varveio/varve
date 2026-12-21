// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// diskRecord is a record on a machine whose mount table is made up: each
// folder in tops is the top of a mount, and any other folder is on the
// mount of the deepest top above it, or on / when none is. Markers are
// read and written on the real disk, by the server's own marker reader, so
// a test makes and inspects real .varveio-fs files at the tops.
type diskRecord struct {
	handler  http.Handler
	database string
	dir      string
	tops     map[string]bool
	creates  *markerCreates
	adds     *pausedAdds
}

// pausedAdds is the record's store with steps run during an add: after,
// once each Filesystem add has committed and before the add does anything
// more; ownFolders, as the server's registration of Varve's own folders
// after each add; and published, after each first observation the add's
// folder gets is published and before the add answers.
type pausedAdds struct {
	*sqlite.Store
	after      func()
	ownFolders func(context.Context, extid.StorageID)
	published  func()
}

func (store *pausedAdds) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	added, err := store.Store.AddFilesystem(ctx, addition)
	if err == nil && store.after != nil {
		store.after()
	}

	return added, err
}

func (store *pausedAdds) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	published, err := store.Store.PublishRegistrationObservation(ctx, id, path, claim, record, replace)
	if err == nil && published && store.published != nil {
		store.published()
	}

	return published, err
}

// filesystemAdded runs ownFolders, when the test set it.
func (store *pausedAdds) filesystemAdded(ctx context.Context, id extid.StorageID) {
	if store.ownFolders != nil {
		store.ownFolders(ctx, id)
	}
}

// markerCreates stands in front of the marker reader and writer: fail
// refuses every creation with an error, as a read-only mount does, before
// runs just before one, afterRead runs just after each read of the top of
// a mount, and syncFail and synced stand in front of each sync.
type markerCreates struct {
	fail      error
	before    func(directory string)
	afterRead func(directory string)
	// syncFail fails every sync of a marker found in place, and synced
	// lists the directory of each one asked for.
	syncFail error
	synced   []string

	// volumeID substitutes a known identity for the host probe's result.
	volumeID *storage.VolumeID
}

// stagedDisk is the server's marker reader and writer with markerCreates in
// front of its writes.
type stagedDisk struct {
	localfs.MarkerDisk
	creates *markerCreates
}

func (disk stagedDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	top, err := disk.MarkerDisk.ReadTop(ctx, directory)
	if err == nil && top.Top() && disk.creates.volumeID != nil {
		top.VolumeID = disk.creates.volumeID
	}
	if disk.creates.afterRead != nil {
		disk.creates.afterRead(directory)
	}

	return top, err
}

func (disk stagedDisk) CreateMarker(ctx context.Context, directory, mount, id string) (storage.TopMarker, error) {
	if disk.creates.fail != nil {
		return storage.TopMarker{}, disk.creates.fail
	}
	if disk.creates.before != nil {
		disk.creates.before(directory)
	}

	return disk.MarkerDisk.CreateMarker(ctx, directory, mount, id)
}

func (disk stagedDisk) SyncMarker(ctx context.Context, directory, id string) error {
	disk.creates.synced = append(disk.creates.synced, directory)
	if disk.creates.syncFail != nil {
		return disk.creates.syncFail
	}

	return disk.MarkerDisk.SyncMarker(ctx, directory, id)
}

func newDiskRecord(t *testing.T, tops ...string) diskRecord {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(t.TempDir(), "varve.db")
	store, err := sqlite.Open(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	record := diskRecord{dir: dir, database: database, tops: map[string]bool{}, creates: &markerCreates{}, adds: &pausedAdds{Store: store}}
	for _, top := range tops {
		record.mount(t, top)
	}
	locate := func(_ context.Context, directory string) (mounts.Location, error) {
		return record.locate(directory), nil
	}
	service := teststorage.New(record.adds, storage.Machine{
		Files:    localfs.Inspector{},
		Children: localfs.NewSource("test"),
		Locate:   locate,
		Markers: stagedDisk{
			MarkerDisk: localfs.MarkerDisk{Locate: func(ctx context.Context, _ *os.File, directory string) (mounts.Location, error) {
				return locate(ctx, directory)
			}},
			creates: record.creates,
		},
	}, storage.Readers{}, nil, nil)

	refresher := storage.NewRefresher(record.adds, liveFilesystem{localfs.NewSource("test")}, service, nil)
	record.handler = responsecheck.Handler(t, NewHandler(Backend{Service: service, Store: store, Observer: refresher, FilesystemAdded: record.adds.filesystemAdded}))

	return record
}

// mount makes the folder name of the test directory, and the top of a
// mount.
func (record diskRecord) mount(t *testing.T, name string) string {
	t.Helper()
	top := record.path(t, name)
	record.tops[top] = true
	return top
}

// unmount makes a top an ordinary folder of the mount above it.
func (record diskRecord) unmount(name string) {
	delete(record.tops, filepath.Join(record.dir, name))
}

// path makes the folder name of the test directory and returns its
// absolute path.
func (record diskRecord) path(t *testing.T, name string) string {
	t.Helper()
	folder := filepath.Join(record.dir, name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	return folder
}

// diskTestURI gives the expected URI of a local disk fixture.
func diskTestURI(path string) string {
	wirePath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		wirePath = "/" + wirePath
	}
	return (&url.URL{Scheme: "file", Path: wirePath}).String()
}

// locate is the made-up mount table's answer for directory: the root of
// its drive, "/" on Unix, unless a top holds it.
func (record diskRecord) locate(directory string) mounts.Location {
	point := filepath.VolumeName(directory) + string(filepath.Separator)
	for top := range record.tops {
		if (directory == top || strings.HasPrefix(directory, top+string(filepath.Separator))) && len(top) > len(point) {
			point = top
		}
	}
	inside := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(directory, point)), "/")

	return mounts.Location{Point: point, Path: inside, Mount: "mount:" + point}
}

// serve sends one request and answers the status and the decoded body.
func (record diskRecord) serve(t *testing.T, method, target, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(method, target, http.NoBody)
	if body != "" {
		request = httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if method == http.MethodPatch {
			request.Header.Set("Content-Type", "application/merge-patch+json")
		}
	}
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)

	var decoded map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s %s: %s: %v", method, target, response.Body, err)
	}
	return response.Code, decoded
}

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
JOIN storage_resources AS resources ON resources.storage_pk = paths.storage_pk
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

func body(members string) string {
	return "{" + members + "}"
}

func folder(path string, more ...string) string {
	members := append([]string{`"path": ` + quote(path)}, more...)
	return `"kind": "filesystem", "settings": {` + strings.Join(members, ", ") + `}`
}

func quote(text string) string {
	data, _ := json.Marshal(text)
	return string(data)
}

// storageOf is the storage of an answer of createStorage.
func storageOf(answer map[string]any) map[string]any {
	stored, _ := answer["storage"].(map[string]any)
	return stored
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
	wantJSON(t, without(work, "id", "created_at", "updated_at", "settings"), `{"slug": "work", "kind": "filesystem",
		"uri": `+quote(diskTestURI(disk))+`, "description": null, "tags": {"site": "lab-2"}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
		"protocol": null, "cloud_account_id": null, "pricing": null}`)
	wantJSON(t, without(work["settings"].(map[string]any), "machine_id"), `{"path": `+quote(disk)+`, "marker_required": false, "boot_volume_group": null, "volume_id": `+wantFilesystemVolumeID+`}`)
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
		{body(folder("disk/lab")), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`},
		{body(folder(link)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`},
		{body(folder(filepath.Join(link, "deeper"))), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`},
		{body(folder(filepath.Join(record.dir, "missing"))), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`},
		{body(`"slug": "Work", ` + folder(lab)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`},
		{body(`"tags": {"varve.x": "y"}, ` + folder(lab)), http.StatusBadRequest, "INVALID_KEY", `{"key": "varve.x", "reason": "reserved"}`},
		{body(folder(lab, `"other": true`)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.other"}`},
	} {
		record.refused(t, http.MethodPost, "/api/v1/storage", test.body, test.status, test.code, test.details)
	}
	if got := record.marker(t, disk); got != "" {
		t.Fatalf("an add without write_marker left a marker %q", got)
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
		wantJSON(t, shown["settings"].(map[string]any)["path"], quote(filepath.Join(record.dir, top)))
		ids = append(ids, added["id"].(string))
	}
	if ids[0] == ids[1] || ids[1] == ids[2] || ids[0] == ids[2] {
		t.Fatalf("IDs = %v, want three", ids)
	}

	other := storageOf(record.add(t, body(`"slug": null, `+folder(filepath.Join(record.dir, "other"))), http.StatusCreated))
	wantJSON(t, other["slug"], `null`)
	record.refused(t, http.MethodPost, "/api/v1/storage", `{"slug": null, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example", "region": "eu-west-1"}}`,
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
	wantJSON(t, storageOf(added)["settings"].(map[string]any)["path"], quote(root))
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
	machineID := added["settings"].(map[string]any)["machine_id"].(string)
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
	machinePath := "/" + strings.TrimPrefix(filepath.ToSlash(one), "/")
	want := "the marker " + marker + " names the Filesystem " + machine["slug"].(string) + ":" + machinePath + ", which is recorded at " + one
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
	machine := work["settings"].(map[string]any)["machine_id"].(string)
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

// TestCreateFilesystemMarkerInPlace makes a Filesystem whose own marker is
// found in place require it, on any answered repeat, and refuses a repeat
// at a mount whose top lost the marker the Filesystem requires.
func TestCreateFilesystemMarkerInPlace(t *testing.T) {
	record := newDiskRecord(t, "one")
	one := filepath.Join(record.dir, "one")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))
	id := work["id"].(string)

	putMarker(t, one, id+"\n")
	repeat := storageOf(record.add(t, body(folder(one)), http.StatusOK))
	wantJSON(t, repeat["settings"].(map[string]any)["marker_required"], `true`)
	if repeat["updated_at"] == work["updated_at"] {
		t.Fatal("finding the marker in place did not move updated_at")
	}

	removeMarker(t, one)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(record.path(t, "one/lab"))),
		http.StatusConflict, "STORAGE_UNREACHABLE", `{"storage_id": "`+id+`", "reason": "marker_missing"}`)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(one, `"write_marker": true`)),
		http.StatusConflict, "STORAGE_UNREACHABLE", `{"storage_id": "`+id+`", "reason": "marker_missing"}`)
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
	wantJSON(t, storageOf(added)["settings"].(map[string]any)["marker_required"], `true`)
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
	wantJSON(t, storageOf(failed)["settings"].(map[string]any)["marker_required"], `false`)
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
	wantJSON(t, storageOf(lost)["settings"].(map[string]any)["marker_required"], `false`)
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

	record.refused(t, http.MethodPost, "/api/v1/storage", body(`"slug": "work", `+folder(through, `"write_marker": true`)), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`)
	record.add(t, body(`"slug": "work", `+folder(filepath.Join(record.dir, "two"))), http.StatusCreated)
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", `{"kind": "filesystem", "settings": {"path": `+quote(through)+`}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`)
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

	record.handler = responsecheck.Handler(t, NewHandler(Backend{Service: service, Store: store}))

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

// TestAddFilesystemMarksOnlyThePlaceItStillHas moves a Filesystem whose
// add asked for its marker after the add committed and before the marker
// is written. The add writes no marker at the old place and records no
// requirement on the Filesystem at its new one, which stays reachable.
func TestAddFilesystemMarksOnlyThePlaceItStillHas(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	record.adds.after = func() {
		record.adds.after = nil
		if status, moved := record.serve(t, http.MethodPatch, "/api/v1/storage/work", `{"kind": "filesystem", "settings": {"path": `+quote(two)+`}}`); status != http.StatusOK {
			t.Fatalf("move during the add: %d %v", status, moved)
		}
	}

	added := record.add(t, body(`"slug": "work", `+folder(one, `"write_marker": true`)), http.StatusCreated)
	outcome := added["marker"].(map[string]any)
	if outcome["outcome"] != "failed" {
		t.Fatalf("marker = %v, want failed", outcome)
	}
	wantJSON(t, []any{outcome["error"].(map[string]any)["code"], outcome["error"].(map[string]any)["details"].(map[string]any)["reason"]},
		`["MARKER_CONFLICT", "not_writable"]`)
	filesystem := storageOf(added)["settings"].(map[string]any)
	wantJSON(t, []any{filesystem["path"], filesystem["marker_required"]}, `[`+quote(two)+`, false]`)
	if got := record.marker(t, one); got != "" {
		t.Fatalf("marker at the old place = %q", got)
	}
	if status, moved := record.serve(t, http.MethodPatch, "/api/v1/storage/work", `{"kind": "filesystem", "settings": {"path": `+quote(one)+`}}`); status != http.StatusOK {
		t.Fatalf("move back: %d %v", status, moved)
	}
}

// TestWriteStorageMarkerLosingTheRaceAnswersInItsTransaction lets another
// writer put a second recorded Filesystem's marker in place between the
// read and the create. The refusal names that Filesystem, read through the
// write transaction the call holds on the record's one connection, and
// does not wait on that transaction until the request's deadline.
func TestWriteStorageMarkerLosingTheRaceAnswersInItsTransaction(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one := filepath.Join(record.dir, "one")
	record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated)
	other := storageOf(record.add(t, body(`"slug": "other", `+folder(filepath.Join(record.dir, "two"))), http.StatusCreated))
	record.creates.before = func(directory string) { putMarker(t, directory, other["id"].(string)+"\n") }

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/storage/work/marker", http.NoBody)
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)

	var answer map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s: %v", response.Body, err)
	}
	failure, _ := answer["error"].(map[string]any)
	details, _ := failure["details"].(map[string]any)
	if response.Code != http.StatusConflict || failure["code"] != "MARKER_CONFLICT" || details["reason"] != "recorded_elsewhere" {
		t.Fatalf("a lost race = %d %v, want 409 MARKER_CONFLICT recorded_elsewhere", response.Code, answer)
	}
}

// TestAFoundMarkerIsRequiredOnlyOnceSynced finds the Filesystem's own
// marker, as another call that published it and did not sync it leaves
// it, and makes the Filesystem require it only once it is synced: a marker
// that cannot be synced leaves the Filesystem not requiring it, whether a
// marker write, an add or a move found it.
func TestAFoundMarkerIsRequiredOnlyOnceSynced(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	id := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))["id"].(string)
	markerOne := filepath.Join(one, ".varveio-fs")
	notWritable := `{"reason": "not_writable", "marker_path": ` + quote(markerOne) + `, "marker_id": null, "found_path": ` + quote(one) + `}`
	record.creates.syncFail = syscall.EIO

	// Another call publishes the marker as this one writes it.
	record.creates.before = func(directory string) { putMarker(t, directory, id+"\n") }
	status, answer := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", "")
	failure, _ := answer["error"].(map[string]any)
	if status != http.StatusConflict || failure["code"] != "MARKER_CONFLICT" {
		t.Fatalf("a write that finds its marker unsynced = %d %v, want 409 MARKER_CONFLICT", status, answer)
	}
	wantJSON(t, failure["details"], notWritable)
	record.creates.before = nil

	// The marker is in place when the write, the add and the move read it.
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", "", http.StatusConflict, "MARKER_CONFLICT", notWritable)
	record.refused(t, http.MethodPost, "/api/v1/storage", body(folder(one)), http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)
	putMarker(t, two, id+"\n")
	removeMarker(t, one)
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", `{"kind": "filesystem", "settings": {"path": `+quote(two)+`}}`, http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)
	if len(record.creates.synced) != 4 {
		t.Fatalf("syncs asked for = %v, want one per request", record.creates.synced)
	}

	record.creates.syncFail = nil
	status, answer = record.serve(t, http.MethodPatch, "/api/v1/storage/work", `{"kind": "filesystem", "settings": {"path": `+quote(two)+`}}`)
	if status != http.StatusOK {
		t.Fatalf("a move once the marker syncs = %d %v", status, answer)
	}
	wantJSON(t, answer["settings"].(map[string]any)["marker_required"], `true`)
}

// TestWriteStorageMarker writes a Filesystem's marker at its place, finds
// its own there, and refuses in the contract's order.
func TestWriteStorageMarker(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))
	id := work["id"].(string)
	record.add(t, body(`"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}`), http.StatusCreated)
	markerOne := filepath.Join(one, ".varveio-fs")

	record.refused(t, http.MethodPost, "/api/v1/storage/archive/marker", "", http.StatusBadRequest, "INVALID_REQUEST", `{}`)
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", `{"Force": true}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "Force"}`)

	// A file that cannot be created leaves the Filesystem as it was.
	record.creates.fail = syscall.EACCES
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", "", http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "not_writable", "marker_path": `+quote(markerOne)+`, "marker_id": null, "found_path": `+quote(one)+`}`)
	record.creates.fail = nil

	status, written := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", "")
	if status != http.StatusOK {
		t.Fatalf("write: %d %v", status, written)
	}
	wantJSON(t, written["marker"], `{"path": `+quote(markerOne)+`, "outcome": "written", "error": null}`)
	wantJSON(t, storageOf(written)["settings"].(map[string]any)["marker_required"], `true`)
	if got := record.marker(t, one); got != id+"\n" {
		t.Fatalf("marker = %q", got)
	}
	_, present := record.serve(t, http.MethodPost, "/api/v1/storage/"+id+"/marker", `{}`)
	wantJSON(t, present["marker"], `{"path": `+quote(markerOne)+`, "outcome": "present", "error": null}`)
	wantJSON(t, storageOf(present), jsonText(t, storageOf(written)))

	// The marker the Filesystem requires is gone: written again only on the
	// caller's word.
	removeMarker(t, one)
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": false}`, http.StatusConflict, "STORAGE_UNREACHABLE",
		`{"storage_id": "`+id+`", "reason": "marker_missing"}`)
	_, forced := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": true}`)
	wantJSON(t, forced["marker"].(map[string]any)["outcome"], `"written"`)

	// force never replaces a marker that is there.
	putMarker(t, one, "fs_d6jc2s8fctc5g3p2m7g0\n")
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": true}`, http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "unknown_id", "marker_path": `+quote(markerOne)+`, "marker_id": "fs_d6jc2s8fctc5g3p2m7g0", "found_path": `+quote(one)+`}`)

	// Nothing is mounted at the Filesystem's place now.
	record.unmount("one")
	record.refused(t, http.MethodPost, "/api/v1/storage/work/marker", "", http.StatusConflict, "STORAGE_UNREACHABLE",
		`{"storage_id": "`+id+`", "reason": "not_a_mount"}`)

	// A Filesystem of another machine, before any disk is read.
	other := storageOf(record.add(t, body(`"slug": "other", `+folder(two)), http.StatusCreated))["id"].(string)
	record.moveToOtherMachine(t, other)
	record.creates.before = func(string) { t.Fatal("a marker was written for another machine") }
	record.refused(t, http.MethodPost, "/api/v1/storage/other/marker", `{"force": true}`, http.StatusConflict, "ON_OTHER_MACHINE",
		`{"machine_id": `+quote(record.machineOf(t, other))+`, "storage_id": `+quote(other)+`}`)
}

// moveToOtherMachine records the Filesystem id on another machine of the
// record, rig.
func (record diskRecord) moveToOtherMachine(t *testing.T, id string) {
	t.Helper()
	db := record.db(t)
	stamp := "2026-11-26T12:00:00.000000000Z"
	if _, err := db.Exec(`INSERT OR IGNORE INTO machines (
  machine_id,
  name,
  created_at,
  updated_at
) VALUES (randomblob(12), 'rig', ?, ?)`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	value := storageValue(t, id)
	if _, err := db.Exec(`UPDATE storage_resources
SET machine_pk = (SELECT machine_pk FROM machines WHERE name = 'rig')
WHERE storage_id = ?`, value); err != nil {
		t.Fatal(err)
	}
}

// machineOf is the ID of the machine the Filesystem id is recorded on.
func (record diskRecord) machineOf(t *testing.T, id string) string {
	t.Helper()
	_, stored := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	return stored["settings"].(map[string]any)["machine_id"].(string)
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
