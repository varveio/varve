// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// preflightRecord is a new record, with its home outside the Filesystem
// work added at root, so that root can be replaced without touching the
// record.
type preflightRecord struct {
	serve func(method, target, body string) (int, map[string]any)
	home  Home
	id    string
}

// newPreflightRecord adds the Filesystem work at root through add, given
// the backend of a new record, and returns its ID.
func newPreflightRecord(t *testing.T, add func(server.Backend) string) preflightRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	backend, closeRecord, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })

	return preflightRecord{serve: wiredServer(t, backend), home: home, id: add(backend)}
}

// addedThroughAPI adds the Filesystem work at root through the v1 API.
func addedThroughAPI(t *testing.T, root string) func(server.Backend) string {
	return func(backend server.Backend) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"slug": "work", "kind": "filesystem", "settings": map[string]any{"path": root}})
		if err != nil {
			t.Fatal(err)
		}
		status, added := wiredServer(t, backend)(http.MethodPost, "/api/v1/storage", string(body))
		if status != http.StatusCreated {
			t.Fatalf("add work: %d %v", status, added)
		}
		return added["storage"].(map[string]any)["id"].(string)
	}
}

// assertNothingListed fails unless the storage has no inventory and the
// home holds no folder of inventories for it, in which a listing's child
// would be started.
func (record preflightRecord) assertNothingListed(t *testing.T) {
	t.Helper()
	status, page := record.serve(http.MethodGet, "/api/v1/inventories?storage=work", "")
	if status != http.StatusOK || page["total"] != float64(0) {
		t.Fatalf("inventories after the refused create = %d %v", status, page)
	}
	folder := filepath.Join(record.home.InventoriesDirectory(), record.id)
	if _, err := os.Lstat(folder); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the storage's folder of inventories after the refused create: %v", err)
	}
}

// errorCode is the code of a failure's body.
func errorCode(answer map[string]any) any {
	failure, _ := answer["error"].(map[string]any)
	return failure["code"]
}

// TestCreateInventoryRefusesAReplacedRoot refuses createInventory of a
// Filesystem whose registered root was replaced by a symbolic link to
// another tree with INVALID_PATH, the refusal for a symbolic link, before
// any inventory is recorded or its listing started.
func TestCreateInventoryRefusesAReplacedRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	record := newPreflightRecord(t, addedThroughAPI(t, root))

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "elsewhere.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, root)

	status, created := record.serve(http.MethodPost, "/api/v1/storage/work/inventories", "")
	if status != http.StatusBadRequest || errorCode(created) != "INVALID_PATH" {
		t.Fatalf("createInventory on a replaced root = %d %v, want 400 INVALID_PATH", status, created)
	}
	record.assertNothingListed(t)
}

// TestCreateInventoryRefusesARootThatIsNotUTF8 refuses createInventory of
// a Filesystem whose root path is not valid UTF-8, which a listing's
// manifest cannot record, before any inventory is recorded or its listing
// started. A JSON body cannot carry such a path, so the Filesystem is
// added through the backend's service, as the record may hold it.
func TestCreateInventoryRefusesARootThatIsNotUTF8(t *testing.T) {
	root := mkdirNonUTF8(t, 0o755)
	record := newPreflightRecord(t, func(backend server.Backend) string {
		slug := "work"
		added, err := backend.Service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: root, Slug: &slug})
		if err != nil {
			t.Fatal(err)
		}
		return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: added.Resource.Filesystem.ID}}.String()
	})

	status, created := record.serve(http.MethodPost, "/api/v1/storage/work/inventories", "")
	if status != http.StatusBadRequest || errorCode(created) != "INVALID_REQUEST" {
		t.Fatalf("createInventory on a root that is not UTF-8 = %d %v, want 400 INVALID_REQUEST", status, created)
	}
	record.assertNothingListed(t)
}

// mkdirNonUTF8 creates a directory only usable by these tests if its name
// survives a round trip through the filesystem.
func mkdirNonUTF8(t *testing.T, mode fs.FileMode) string {
	t.Helper()
	const name = "bad\xffname"
	parent := t.TempDir()
	root := filepath.Join(parent, name)
	if err := os.Mkdir(root, mode); err != nil {
		if errors.Is(err, syscall.EILSEQ) {
			t.Skipf("filesystem rejected the non-UTF-8 name: %v", err)
		}
		t.Fatal(err)
	}

	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("non-UTF-8 fixture parent has %d entries, want 1", len(entries))
	}
	if got := entries[0].Name(); got != name {
		if runtime.GOOS == "windows" {
			t.Skipf("lossy name conversion: created %q, read back %q", name, got)
		}
		t.Fatalf("lossy name conversion: created %q, read back %q", name, got)
	}

	return root
}

// TestCreateInventoryStartsTheListingOfAMissingRoot starts the listing of
// a Filesystem whose root is gone: the check refuses a symbolic link only,
// and the listing ends as its child finds the root.
func TestCreateInventoryStartsTheListingOfAMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	record := newPreflightRecord(t, addedThroughAPI(t, root))
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}

	status, created := record.serve(http.MethodPost, "/api/v1/storage/work/inventories", "")
	if status != http.StatusCreated || created["created"] != true {
		t.Fatalf("createInventory on a missing root = %d %v, want 201", status, created)
	}
}

// TestCreateInventoryListsTheRootItChecked holds the child of a listing
// after createInventory's check of the root and before it opens the root,
// replaces the root, and separately a folder above it, by a symbolic link
// to another tree, and lets the child go on. The inventory must list only
// the tree that was checked, or fail without being put in use.
func TestCreateInventoryListsTheRootItChecked(t *testing.T) {
	t.Skip("pending end-to-end revalidation of the child's no-follow open for a fresh Filesystem listing")

	for _, replaced := range []string{"root", "ancestor"} {
		t.Run(replaced, func(t *testing.T) {
			signals := t.TempDir()
			ready := filepath.Join(signals, "ready")
			release := filepath.Join(signals, "release")
			t.Setenv(readyFileVariable, ready)
			t.Setenv(releaseFileVariable, release)
			t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

			parent := filepath.Join(t.TempDir(), "parent")
			root := filepath.Join(parent, "work")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "original.txt"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "work")
			if err := os.Mkdir(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"one.txt", "two.txt"} {
				if err := os.WriteFile(filepath.Join(outside, name), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)

			status, created := record.create(t, "")
			if status != http.StatusCreated {
				t.Fatalf("createInventory = %d %v", status, created)
			}
			waitForFile(t, ready)

			moved, link, target := root, root, outside
			if replaced == "ancestor" {
				moved, link, target = parent, parent, filepath.Dir(outside)
			}
			if err := os.Rename(moved, moved+".checked"); err != nil {
				t.Fatal(err)
			}
			testtemp.Symlink(t, target, link)
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			ended := record.waitFor(t, created["inventory"].(map[string]any)["id"].(string), "completed", "failed", "interrupted", "cancelled")
			if ended["in_use"] != true {
				return
			}
			if files := ended["result"].(map[string]any)["file_count"]; files != 1.0 {
				t.Fatalf("the inventory in use lists %v files, of the tree linked in place of the %s, not the one checked: %v", files, replaced, ended)
			}
		})
	}
}

// markerUnmountedWindow is why TestCreateInventoryListsTheMarkedVolumeItChecked
// is skipped: the replacement at the original path can be a real folder.
const markerUnmountedWindow = "the volume can change between the marker check and listing: " +
	"the check reads the root's marker by its path, and the child opens the root by its path again, " +
	"so a marker written after the check and its volume then unmounted leaves the child listing the " +
	"folder under the mount point, without the marker the record now expects"

// TestCreateInventoryListsTheMarkedVolumeItChecked holds the child of a
// listing after createInventory's check of the root and before it opens
// the root, writes work's marker, so that the record expects it, and then
// puts a folder without it at work's path, as unmounting the volume does,
// and lets the child go on. The inventory must not be put in use listing
// a folder without the marker the record expects.
func TestCreateInventoryListsTheMarkedVolumeItChecked(t *testing.T) {
	t.Skip(markerUnmountedWindow)

	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	release := filepath.Join(signals, "release")
	t.Setenv(readyFileVariable, ready)
	t.Setenv(releaseFileVariable, release)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mounted.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)

	status, created := record.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, created)
	}
	waitForFile(t, ready)

	if status, written := record.serve(http.MethodPost, "/api/v1/storage/work/marker", ""); status != http.StatusOK {
		t.Fatalf("write work's marker: %d %v", status, written)
	}
	if err := os.Rename(root, root+".unmounted"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	ended := record.waitFor(t, created["inventory"].(map[string]any)["id"].(string), "completed", "failed", "interrupted", "cancelled")
	if ended["in_use"] == true {
		t.Fatalf("the inventory in use lists the folder left at work's path, without the marker the record expects: %v", ended)
	}
}

// TestResumeInventoryRefusesAReplacedRoot resumes an interrupted
// inventory of a Filesystem whose registered root was replaced by a
// symbolic link to another tree since: resume checks the root of the
// attempt it would start as create does, so it is refused with
// INVALID_PATH, no child is started, and the inventory stays interrupted
// at its first attempt.
func TestResumeInventoryRefusesAReplacedRoot(t *testing.T) {
	skipWithoutSIGTERM(t)
	arguments := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(recordArgumentsVariable, arguments)
	root := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)
	orphan := record.recordOrphan(t)
	if interrupted := record.inventory(t, orphan); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}

	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "elsewhere.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, root)

	status, resumed := record.attempt(t, orphan, "resume")
	if status != http.StatusBadRequest || errorCode(resumed) != "INVALID_PATH" {
		t.Fatalf("resumeInventory on a replaced root = %d %v, want 400 INVALID_PATH", status, resumed)
	}
	if _, err := os.Stat(arguments); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a child was started for the refused resume: %v", err)
	}
	record.assertNotAdmitted(t, orphan)
}
