// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingrun

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// runFolderEvidence is the evidence of a new inventory's run folder under
// home, holding a complete listing of a new Filesystem root kept to one
// filesystem, with the binding of that root and the folder's path.
func runFolderEvidence(t *testing.T, home string) (workspaceEvidence, storage.RefreshBinding, string) {
	t.Helper()
	root := t.TempDir()
	binding, err := storage.NewFilesystemRefreshBinding((&url.URL{Scheme: "file", Path: root}).String())
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	workspace, err := swathlist.OpenWorkspace(home, inventoriesFolder, id.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	files := workspace.Files(extid.NewInventoryID(extid.Payload{}).String())
	folder := files.Folder()
	if err := os.CopyFS(folder, os.DirFS(swathtest.OneFilesystemListing(t, root))); err != nil {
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
	home := t.TempDir()
	evidence, binding, folder := runFolderEvidence(t, home)

	read, err := evidence.ReadListing(t.Context(), binding, nil)
	if err != nil || !read.Full {
		t.Fatalf("the run folder as written = (%+v, %v), want full", read, err)
	}

	secondDeviceDir := os.Getenv("VARVE_TEST_SECOND_DEVICE_DIR")
	if secondDeviceDir == "" {
		secondDeviceDir = "/dev/shm"
	}
	if !swathtest.OtherDevices(t, home, secondDeviceDir) {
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

	read, err = evidence.ReadListing(t.Context(), binding, nil)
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
	evidence, binding, folder := runFolderEvidence(t, t.TempDir())

	data := filepath.Join(folder, "data")
	if err := os.Chmod(data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(data, 0o700) })

	read, err := evidence.ReadListing(t.Context(), binding, nil)
	if !errors.Is(err, fs.ErrPermission) || errors.Is(err, storage.ErrNotAListing) {
		t.Fatalf("a data folder that cannot be searched = (%+v, %v), want the permission error", read, err)
	}

	if err := os.Chmod(data, 0o700); err != nil {
		t.Fatal(err)
	}
	read, err = evidence.ReadListing(t.Context(), binding, nil)
	if err != nil || !read.Full {
		t.Fatalf("the data folder searchable again = (%+v, %v), want full", read, err)
	}
}
