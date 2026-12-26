// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestAFolderMovedAsideBetweenItsLookAndItsOpenIsNotAbsent moves a
// workspace's folder aside between its look and its open and puts a link
// in its place, to nothing or to the folder moved. Neither link is taken
// for the folder, and the folder, which may still be in use, is not said
// to be absent.
func TestAFolderMovedAsideBetweenItsLookAndItsOpenIsNotAbsent(t *testing.T) {
	for _, test := range []struct{ name, target string }{
		{"a link to nothing", "missing"},
		{"a link to the folder", "fs_one.aside"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home, ops := movedAsideAtOpen(t, func(folder string) {
				testtemp.Symlink(t, test.target, folder)
			})
			requireNotRealFolder(t, inspectFolder(home, ops))
		})
	}
}

// movedAsideAtOpen makes the workspace fs_one in the home it returns, and
// returns workspaceOps that move its folder to fs_one.aside and run replace
// at its path between look and open.
func movedAsideAtOpen(t *testing.T, replace func(folder string)) (string, workspaceOps) {
	t.Helper()
	home := t.TempDir()
	workspace, err := OpenWorkspace(home, "inventories", "fs_one")
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}

	folder := filepath.Join(home, "inventories", "fs_one")
	ops := workspaceOps{
		beforeOpen: func(name string) {
			if name != "fs_one" {
				return
			}
			if err := os.Rename(folder, folder+".aside"); err != nil {
				t.Error(err)
				return
			}
			replace(folder)
		},
	}
	return home, ops
}

// inspectFolder is the error of inspecting the workspace fs_one in home.
func inspectFolder(home string, ops workspaceOps) error {
	inspected, err := ops.openWorkspace(home, "inventories", "fs_one", false)
	if err == nil {
		_ = inspected.Close()
	}
	return err
}

func requireNotRealFolder(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrNotRealFolder) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inspect a folder moved aside = %v, want ErrNotRealFolder and not fs.ErrNotExist", err)
	}
}

func TestAttemptLogCollision(t *testing.T) {
	for _, entry := range []string{"regular", "symlink"} {
		t.Run(entry, func(t *testing.T) {
			home := t.TempDir()
			workspace, err := OpenWorkspace(home, "inventories", "fs_one")
			if err != nil {
				t.Fatal(err)
			}
			defer workspace.Close()
			files := NewInventoryFiles(filepath.Join(home, "inventories"), "fs_one", "inv_one")
			ownership, err := workspace.CreateOwnership(files)
			if err != nil {
				t.Fatal(err)
			}
			defer ownership.Release()

			target := files.LogPath(2)
			if entry == "symlink" {
				target = files.LogPath(1)
				testtemp.Symlink(t, filepath.Base(target), files.LogPath(2))
			}
			const contents = "previous attempt output\n"
			if err := os.WriteFile(target, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}

			child, err := workspace.StartInventory(files, 2, FilesystemListing(t.TempDir()), thisChild(t), ownership, 0)
			if child != nil {
				_ = child.Stop()
				<-child.Done()
				t.Error("launched child despite log collision")
			}
			if !errors.Is(err, fs.ErrExist) {
				t.Errorf("start error = %v, want fs.ErrExist", err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != contents {
				t.Errorf("existing log = %q, %v; want %q", got, err, contents)
			}
		})
	}
}

// TestWorkspaceInAndListingFilesStayBoundAfterRename verifies that
// OpenWorkspaceIn, InspectWorkspaceIn, and ListingFiles with a held Home stay
// anchored to the held folder descriptor after the home path is renamed and
// replaced by a symlink on disk.
func TestWorkspaceInAndListingFilesStayBoundAfterRename(t *testing.T) {
	base := testDir(t)
	homeDir := filepath.Join(base, "home")
	movedDir := filepath.Join(base, "home-moved")
	decoyDir := filepath.Join(base, "decoy")
	for _, dir := range []string{homeDir, decoyDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	if err := os.Rename(homeDir, movedDir); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	storageID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{7}}}
	invPayload := extid.Payload{9}
	invID := extid.NewInventoryID(invPayload).String()

	ws, err := OpenWorkspaceIn(held, "inventories", storageID.String())
	if err != nil {
		t.Fatalf("OpenWorkspaceIn: %v", err)
	}
	files := ws.Files(invID)
	owned, err := ws.CreateOwnership(files)
	if err != nil {
		_ = ws.Close()
		t.Fatalf("CreateOwnership: %v", err)
	}
	if err := ws.MakeFolder(files); err != nil {
		_ = owned.Release()
		_ = ws.Close()
		t.Fatalf("MakeFolder: %v", err)
	}
	if err := owned.Release(); err != nil {
		t.Fatal(err)
	}
	if err := ws.Close(); err != nil {
		t.Fatal(err)
	}

	inspected, err := InspectWorkspaceIn(held, "inventories", storageID.String())
	if err != nil {
		t.Fatalf("InspectWorkspaceIn: %v", err)
	}
	runRoot, err := inspected.OpenFolder(inspected.Files(invID))
	if err != nil {
		_ = inspected.Close()
		t.Fatalf("OpenFolder: %v", err)
	}
	_ = runRoot.Close()
	_ = inspected.Close()

	// Created workspace and inventory folder must live in movedDir, not decoyDir.
	if _, err := os.Stat(filepath.Join(movedDir, "inventories", storageID.String(), invID)); err != nil {
		t.Fatalf("moved home missing inventory folder: %v", err)
	}
	if entries, err := os.ReadDir(decoyDir); err != nil || len(entries) != 0 {
		t.Fatalf("decoy directory holds %v, %v; want empty", entries, err)
	}

	remover := ListingFiles{Home: held, InventoriesDir: "inventories"}
	if err := remover.RemoveListings(t.Context(), []storage.ListingFiles{{StorageID: storageID, InventoryID: invPayload, Attempts: 1}}); err != nil {
		t.Fatalf("RemoveListings: %v", err)
	}
	if err := remover.RemoveStorageFolder(t.Context(), storageID); err != nil {
		t.Fatalf("RemoveStorageFolder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(movedDir, "inventories", storageID.String())); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("moved storage folder still exists after removal: %v", err)
	}
	if entries, err := os.ReadDir(decoyDir); err != nil || len(entries) != 0 {
		t.Fatalf("decoy directory holds %v, %v after removal; want empty", entries, err)
	}
}

// TestClearUnfinishedRun checks that ClearUnfinishedRun leaves a run folder
// untouched when it holds .swath/journal or manifest.json, and clears a
// genuine unfinished run folder without either while preserving .swath/lock
// and the run folder itself.
func TestClearUnfinishedRun(t *testing.T) {
	unfinishedFiles := map[string]string{
		"run.json":                        "{}",
		"data/part-00000.parquet":         "part",
		".swath/lock":                     "",
		".swath/parts/part-00001.parquet": "unpublished",
		".swath/spill/00000001.spill":     "spill",
	}

	for _, test := range []struct {
		name        string
		extra       map[string]string
		wantTree    []string
		wantContent map[string]string
	}{
		{
			name:  "preserves folder with journal",
			extra: map[string]string{".swath/journal": "journal-state"},
			wantTree: []string{
				".swath/",
				".swath/journal",
				".swath/lock",
				".swath/parts/",
				".swath/parts/part-00001.parquet",
				".swath/spill/",
				".swath/spill/00000001.spill",
				"data/",
				"data/part-00000.parquet",
				"run.json",
			},
			wantContent: map[string]string{
				".swath/journal": "journal-state",
				"run.json":       "{}",
			},
		},
		{
			name:  "preserves folder with manifest",
			extra: map[string]string{"manifest.json": testListingManifest},
			wantTree: []string{
				".swath/",
				".swath/lock",
				".swath/parts/",
				".swath/parts/part-00001.parquet",
				".swath/spill/",
				".swath/spill/00000001.spill",
				"data/",
				"data/part-00000.parquet",
				"manifest.json",
				"run.json",
			},
			wantContent: map[string]string{
				"manifest.json": testListingManifest,
				"run.json":      "{}",
			},
		},
		{
			name: "clears unfinished run without journal or manifest",
			wantTree: []string{
				".swath/",
				".swath/lock",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			workspace, err := OpenWorkspace(testDir(t), "inventories", "fs_one")
			if err != nil {
				t.Fatal(err)
			}
			defer workspace.Close()

			files := workspace.Files("inv_one")
			if err := workspace.MakeFolder(files); err != nil {
				t.Fatal(err)
			}
			for rel, content := range unfinishedFiles {
				writeTestFile(t, filepath.Join(files.Folder(), filepath.FromSlash(rel)), content)
			}
			for rel, content := range test.extra {
				writeTestFile(t, filepath.Join(files.Folder(), filepath.FromSlash(rel)), content)
			}

			if err := workspace.ClearUnfinishedRun(files); err != nil {
				t.Fatalf("ClearUnfinishedRun = %v, want nil", err)
			}
			if info, err := os.Stat(files.Folder()); err != nil || !info.IsDir() {
				t.Fatalf("run folder after ClearUnfinishedRun = %v, %v; want directory kept", info, err)
			}
			if got := testTree(t, files.Folder()); !slices.Equal(got, test.wantTree) {
				t.Fatalf("run folder after ClearUnfinishedRun = %q, want %q", got, test.wantTree)
			}
			for rel, want := range test.wantContent {
				got, err := os.ReadFile(filepath.Join(files.Folder(), filepath.FromSlash(rel)))
				if err != nil || string(got) != want {
					t.Errorf("%s after ClearUnfinishedRun = %q, %v; want %q", rel, got, err, want)
				}
			}
		})
	}
}
