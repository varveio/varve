// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// runFolderEvidence is the evidence of a new inventory's run folder under
// home, holding a complete listing of a new Filesystem root kept to one
// filesystem, with the binding of that root and the folder's path.
func runFolderEvidence(t *testing.T, home Home) (workspaceEvidence, storage.RefreshBinding, string) {
	t.Helper()
	root := t.TempDir()
	binding, err := storage.NewFilesystemRefreshBinding((&url.URL{Scheme: "file", Path: root}).String())
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	workspace, err := swathlist.OpenWorkspace(string(home), inventoriesDirectoryName, id.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	files := workspace.Files(extid.NewInventoryID(extid.Payload{}).String())
	folder := files.Folder()
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, root))); err != nil {
		t.Fatal(err)
	}
	return workspaceEvidence{workspace: workspace, files: files}, binding, folder
}

// TestManifestReadsNoPartOffTheRunFolder settles a complete listing kept to
// one filesystem, in its run folder, whose every directory is on its
// root's device: it left nothing out. Settlement reads its parts only in
// the folder opened rooted from the home: with the run folder replaced by
// a link to a folder on another device, it reads no part, so it does not
// show that the listing left nothing out.
func TestManifestReadsNoPartOffTheRunFolder(t *testing.T) {
	home := Home(t.TempDir())
	evidence, binding, folder := runFolderEvidence(t, home)

	read, err := evidence.ReadListing(t.Context(), binding)
	if err != nil || !read.Full {
		t.Fatalf("the run folder as written = (%+v, %v), want full", read, err)
	}

	secondDeviceDir := os.Getenv("VARVE_TEST_SECOND_DEVICE_DIR")
	if secondDeviceDir == "" {
		secondDeviceDir = "/dev/shm"
	}
	if !otherDevices(t, string(home), secondDeviceDir) {
		t.Skipf("%s is not another device than the run folder here", secondDeviceDir)
	}
	elsewhere, err := os.MkdirTemp(secondDeviceDir, "varve-run-")
	if err != nil {
		t.Skipf("a folder on %s: %v", secondDeviceDir, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(elsewhere) })
	moved := filepath.Join(elsewhere, "run")
	if err := os.CopyFS(moved, os.DirFS(folder)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, folder); err != nil {
		t.Fatal(err)
	}

	read, err = evidence.ReadListing(t.Context(), binding)
	if !errors.Is(err, storage.ErrNotAListing) || read.Full {
		t.Fatalf("a run folder linked to another device = (%+v, %v), want refused listing", read, err)
	}
}

// A listing whose data folder cannot be searched is not a listing that is
// absent: the read returns the permission error, so that settlement
// leaves the inventory to a later read, which reads the listing whole
// once the folder can be searched again.
func TestListingReadKeepsAPermissionError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the superuser searches any folder")
	}
	evidence, binding, folder := runFolderEvidence(t, Home(t.TempDir()))

	data := filepath.Join(folder, "data")
	if err := os.Chmod(data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(data, 0o700) })

	read, err := evidence.ReadListing(t.Context(), binding)
	if !errors.Is(err, fs.ErrPermission) || errors.Is(err, storage.ErrNotAListing) {
		t.Fatalf("a data folder that cannot be searched = (%+v, %v), want the permission error", read, err)
	}

	if err := os.Chmod(data, 0o700); err != nil {
		t.Fatal(err)
	}
	read, err = evidence.ReadListing(t.Context(), binding)
	if err != nil || !read.Full {
		t.Fatalf("the data folder searchable again = (%+v, %v), want full", read, err)
	}
}

// emptyFolders makes the folders one and two, empty, in a new tree, and
// returns its root.
func emptyFolders(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"one", "two"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestManagedListingOfEmptyFoldersIsFull lists a tree of empty folders on
// one device through the lister of the production backend: no row shows
// the root's device, which the root as opened gives, so it settles full.
func TestManagedListingOfEmptyFoldersIsFull(t *testing.T) {
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), emptyFolders(t))

	ended := listOnce(t, record)
	if coverage := ended["result"].(map[string]any)["coverage"]; coverage != "full" {
		t.Fatalf("coverage = %v, want full", coverage)
	}
}

// TestRequestedInventoryOfEmptyFoldersIsFull requests an inventory of a
// tree of empty folders on one device through the production backend: no
// row shows the root's device, which the root as opened gives, so it is
// full.
func TestRequestedInventoryOfEmptyFoldersIsFull(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one", "two"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), root)

	settled := requestInventory(t, record)
	if coverage := settledCoverage(settled); coverage != "full" {
		t.Fatalf("coverage = %v, want full", coverage)
	}
}

// TestAListingWhoseManifestCannotBeOpenedNowIsLeftForTheNextRead records
// an inventory no process carries, its folder holding a finished listing
// whose manifest this process is denied: a read answers the failure and
// settles nothing, and the next read, the manifest readable again,
// settles the inventory from the listing.
func TestAListingWhoseManifestCannotBeOpenedNowIsLeftForTheNextRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a permission is not denied to root")
	}
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String(), id)
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, record.work))); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(folder, "manifest.json")
	if err := os.Chmod(manifest, 0); err != nil {
		t.Fatal(err)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusInternalServerError {
		t.Fatalf("getInventory with the manifest denied = %d %v", status, answer)
	}

	if err := os.Chmod(manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if settled := record.inventory(t, id); settled["status"] != "completed" {
		t.Fatalf("settled once the manifest is readable = %v", settled)
	}
}

// TestAListingWhoseManifestLinksToItselfIsSettledWithoutIt records an
// inventory no process carries, its folder holding a finished listing
// whose manifest is a link to itself: no read will open it, so the first
// read settles the inventory without a listing.
func TestAListingWhoseManifestLinksToItselfIsSettledWithoutIt(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String(), id)
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, record.work))); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(folder, "manifest.json")
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("manifest.json", manifest); err != nil {
		t.Fatal(err)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || answer["status"] != "interrupted" {
		t.Fatalf("getInventory with the manifest a link to itself = %d %v", status, answer)
	}
}

// TestAListingWhosePartLinksToTooLongANameIsSettledWithoutIt records an
// inventory no process carries, its folder holding a finished listing one
// of whose parts is a link to a name longer than the filesystem allows:
// no read will open it, so the first read settles the inventory without a
// listing.
func TestAListingWhosePartLinksToTooLongANameIsSettledWithoutIt(t *testing.T) {
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String(), id)
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, record.work))); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(folder, "data", "part-00001.parquet")
	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(strings.Repeat("n", 256), part); err != nil {
		t.Fatal(err)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusOK || answer["status"] != "interrupted" {
		t.Fatalf("getInventory with a part a link to too long a name = %d %v", status, answer)
	}
}

// TestAListingWhoseFolderCannotBeLookedInNowIsLeftForTheNextRead records
// an inventory no process carries, its folder holding a finished listing,
// the folder one this process may open but not look in: a read answers
// the failure and settles nothing, and the next read, the folder
// searchable again, settles the inventory from the listing.
func TestAListingWhoseFolderCannotBeLookedInNowIsLeftForTheNextRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a permission is not denied to root")
	}
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String(), id)
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, record.work))); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })

	status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusInternalServerError {
		t.Fatalf("getInventory with the folder not searchable = %d %v", status, answer)
	}

	if err := os.Chmod(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if settled := record.inventory(t, id); settled["status"] != "completed" {
		t.Fatalf("settled once the folder is searchable = %v", settled)
	}
}

// TestAListingWhosePartCannotBeOpenedNowIsLeftForTheNextRead records an
// inventory no process carries, its folder holding a finished listing one
// of whose parts this process is denied: a read answers the failure and
// settles nothing, and the next read, the part readable again, settles
// the inventory from the listing.
func TestAListingWhosePartCannotBeOpenedNowIsLeftForTheNextRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a permission is not denied to root")
	}
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	folder := filepath.Join(record.home.InventoriesDirectory(), record.workID(t).String(), id)
	if err := os.CopyFS(folder, os.DirFS(oneFilesystemListing(t, record.work))); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(folder, "data", "part-00001.parquet")
	if err := os.Chmod(part, 0); err != nil {
		t.Fatal(err)
	}

	status, answer := record.serve(http.MethodGet, "/api/v1/inventories/"+id, "")
	if status != http.StatusInternalServerError {
		t.Fatalf("getInventory with a part denied = %d %v", status, answer)
	}

	if err := os.Chmod(part, 0o600); err != nil {
		t.Fatal(err)
	}
	if settled := record.inventory(t, id); settled["status"] != "completed" {
		t.Fatalf("settled once the part is readable = %v", settled)
	}
}
