// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/testtemp"
)

// testListingManifest names one part, as swath's manifest does.
const testListingManifest = `{"parts":[{"path":"data/part-00000.parquet","rows":1}]}`

// writeTestListing writes what the lister writes for files, over attempts
// attempts: a run folder holding swath's listing of a small tree (its
// manifest and part), a part the manifest does not name, swath's
// workspace and its other files, and beside it the locks, reports and
// logs.
func writeTestListing(t *testing.T, files InventoryFiles, attempts int64) {
	t.Helper()
	listTestTree(t, files)
	run := files.Folder()
	entries := map[string]string{
		filepath.Join(run, "data", "part-00001.parquet"):                                           "unpublished in the manifest",
		filepath.Join(run, ".swath", "lock"):                                                       "",
		filepath.Join(run, ".swath", "journal"):                                                    "journal",
		filepath.Join(run, ".swath", ".progress.json.0123.tmp"):                                    "{}",
		filepath.Join(run, ".swath", "stacks-stuck.txt"):                                           "stacks",
		filepath.Join(run, ".swath", "stacks-forced-exit.txt"):                                     "stacks",
		filepath.Join(run, ".swath", "parts", "part-00002.parquet"):                                "unpublished",
		filepath.Join(run, ".swath", "parts", "part-00003.parquet.claimed"):                        "claimed",
		filepath.Join(run, ".swath", "spill", "00000001.spill"):                                    "spill",
		filepath.Join(run, ".swath", "spill", "durable", "ledger"):                                 "ledger",
		filepath.Join(run, ".swath", "spill", "durable", "0123456789abcdef0123456789abcdef.spill"): "durable",
		filepath.Join(run, "run.json"):                                                             "{}",
		filepath.Join(run, ".run.json.0123.tmp"):                                                   "{}",
		files.OwnerPath():                                                                          "",
		files.SupervisorPath():                                                                     "",
	}
	for attempt := int64(1); attempt <= attempts; attempt++ {
		entries[files.ReportPath(attempt)] = "{}"
		entries[files.LogPath(attempt)] = "log"
	}
	for path, content := range entries {
		writeTestFile(t, path, content)
	}
}

// testDir is a new temporary folder named by a path without a link, as a
// home's path is.
func testDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// listTestTree lists, with swath, a new tree of three files into the run
// folder of files.
func listTestTree(t *testing.T, files InventoryFiles) {
	t.Helper()
	source := t.TempDir()
	for _, name := range []string{"a/one", "a/two", "b/three"} {
		writeTestFile(t, filepath.Join(source, filepath.FromSlash(name)), name)
	}
	if err := os.MkdirAll(filepath.Dir(files.Folder()), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: source, Output: files.Folder(), Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// testTree is every entry under root, folders with a trailing slash.
func testTree(t *testing.T, root string) []string {
	t.Helper()
	var tree []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			relative += "/"
		}
		tree = append(tree, relative)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(tree)
	return tree
}

func TestRemoveInventoryFilesRemovesOnlyTheListersFiles(t *testing.T) {
	inventories := filepath.Join(testDir(t), "inventories")
	files := NewInventoryFiles(inventories, "fs_one", "inv_one")
	other := NewInventoryFiles(inventories, "fs_one", "inv_two")
	writeTestListing(t, files, 2)
	writeTestListing(t, other, 1)
	writeTestFile(t, filepath.Join(files.Folder(), "a-note-of-mine.txt"), "mine")
	writeTestFile(t, filepath.Join(files.Folder(), "data", "mine.txt"), "mine")
	for _, name := range []string{"12345.parquet", "part-.parquet", "part-12a45.parquet"} {
		writeTestFile(t, filepath.Join(files.Folder(), "data", name), "mine")
	}
	writeTestFile(t, filepath.Join(inventories, "fs_one", "inv_one.notes"), "mine")
	otherBefore := testTree(t, other.Folder())

	for range 2 {
		if err := RemoveInventoryFiles(t.Context(), files, 2); err != nil {
			t.Fatal(err)
		}
	}

	got := testTree(t, filepath.Join(inventories, "fs_one"))
	var left []string
	for _, entry := range got {
		if !strings.HasPrefix(entry, "inv_two") {
			left = append(left, entry)
		}
	}
	want := []string{
		"inv_one.notes",
		"inv_one/",
		"inv_one/a-note-of-mine.txt",
		"inv_one/data/",
		"inv_one/data/12345.parquet",
		"inv_one/data/mine.txt",
		"inv_one/data/part-.parquet",
		"inv_one/data/part-12a45.parquet",
	}
	if !slices.Equal(left, want) {
		t.Fatalf("left after the removal = %q, want %q", left, want)
	}
	if after := testTree(t, other.Folder()); !slices.Equal(after, otherBefore) {
		t.Fatalf("the other listing = %q, want %q", after, otherBefore)
	}
	if _, err := os.Lstat(other.OwnerPath()); err != nil {
		t.Fatalf("the other listing's lock: %v", err)
	}
}

func TestRemoveInventoryFilesRemovesAnEmptiedFolderAndKeepsTheStorages(t *testing.T) {
	inventories := filepath.Join(testDir(t), "inventories")
	files := NewInventoryFiles(inventories, "fs_one", "inv_one")
	writeTestListing(t, files, 3)

	if err := RemoveInventoryFiles(t.Context(), files, 3); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}

// TestRemoveInventoryFilesWithNothingThere repeats a removal a crash cut
// short: with the run folder gone, the files beside it are still removed.
// With the whole inventories folder gone there is nothing to observe but a
// nil error and no folder made.
func TestRemoveInventoryFilesWithNothingThere(t *testing.T) {
	base := testDir(t)
	inventories := filepath.Join(base, "inventories")
	files := NewInventoryFiles(inventories, "fs_one", "inv_one")
	writeTestListing(t, files, 1)
	if err := os.RemoveAll(files.Folder()); err != nil {
		t.Fatal(err)
	}
	if err := RemoveInventoryFiles(t.Context(), files, 1); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}

	missing := NewInventoryFiles(filepath.Join(base, "missing"), "fs_one", "inv_one")
	if err := RemoveInventoryFiles(t.Context(), missing, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(base, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the missing inventories folder: %v, want it still missing", err)
	}
}

// TestRemoveInventoryFilesKeepsAFileInTheWorkspace puts a person's files in
// swath's workspace, named near the names swath writes there: they stay,
// and so do the folders that hold them.
func TestRemoveInventoryFilesKeepsAFileInTheWorkspace(t *testing.T) {
	files := NewInventoryFiles(filepath.Join(testDir(t), "inventories"), "fs_one", "inv_one")
	writeTestListing(t, files, 1)
	mine := []string{
		".swath/notes.txt",
		".swath/stacks-notes.txt",
		".swath/spill/notes.spill",
		".swath/spill/durable/notes.spill",
	}
	for _, name := range mine {
		writeTestFile(t, filepath.Join(files.Folder(), filepath.FromSlash(name)), "mine")
	}

	if err := RemoveInventoryFiles(t.Context(), files, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{
		".swath/",
		".swath/notes.txt",
		".swath/spill/",
		".swath/spill/durable/",
		".swath/spill/durable/notes.spill",
		".swath/spill/notes.spill",
		".swath/stacks-notes.txt",
	}
	if got := testTree(t, files.Folder()); !slices.Equal(got, want) {
		t.Fatalf("the run folder after the removal = %q, want %q", got, want)
	}
}

func TestRemoveInventoryFilesKeepsNearMatchNames(t *testing.T) {
	files := NewInventoryFiles(filepath.Join(testDir(t), "inventories"), "fs_one", "inv_one")
	writeTestListing(t, files, 1)
	names := []string{
		"data/part-0000x.parquet",
		"data/part-0000٢.parquet",
		".swath/parts/part-0000x.parquet.claimed",
		".swath/parts/part-00002.parquet.claimed.claimed",
		".swath/spill/1234567x.spill",
		".swath/spill/durable/0123456789abcdef0123456789abcdaF.spill",
	}
	if runtime.GOOS != "windows" {
		names = append(names, "data/part-00000.parquet\n")
	}
	for _, name := range names {
		writeTestFile(t, filepath.Join(files.Folder(), name), "mine")
	}

	if err := RemoveInventoryFiles(t.Context(), files, 1); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		got, err := os.ReadFile(filepath.Join(files.Folder(), name))
		if err != nil || string(got) != "mine" {
			t.Errorf("personal file %q after cleanup = %q, %v, want mine", name, got, err)
		}
	}
}

// TestRemoveInventoryFilesKeepsAFileTheManifestNames rewrites the manifest
// to name a person's file in data: the manifest removes nothing, and the
// file stays. Swath refuses that manifest before the versions are removed,
// so the removal says so and every file stays where it is.
func TestRemoveInventoryFilesKeepsAFileTheManifestNames(t *testing.T) {
	inventories := filepath.Join(testDir(t), "inventories")
	files := NewInventoryFiles(inventories, "fs_one", "inv_one")
	writeTestListing(t, files, 1)
	writeTestFile(t, filepath.Join(files.Folder(), "data", "notes.txt"), "mine")
	writeTestFile(t, filepath.Join(files.Folder(), manifestName), `{"parts":[{"path":"data/notes.txt"}]}`)
	before := testTree(t, inventories)

	if err := RemoveInventoryFiles(t.Context(), files, 1); err == nil {
		t.Fatal("removal of a listing whose manifest swath refuses succeeded")
	}
	if after := testTree(t, inventories); !slices.Equal(after, before) {
		t.Fatalf("left after the refused removal = %q, want all of %q", after, before)
	}
}

// TestRemoveInventoryFilesRefusesARedirectedHome replaces the home, after
// its path is known, with a link to a copy holding the same inventory: the
// removal is refused and the copy's files stay.
func TestRemoveInventoryFilesRefusesARedirectedHome(t *testing.T) {
	base := testDir(t)
	home := filepath.Join(base, "home")
	files := NewInventoryFiles(filepath.Join(home, "inventories"), "fs_one", "inv_one")
	writeTestListing(t, files, 1)

	copied := filepath.Join(base, "copy")
	writeTestListing(t, NewInventoryFiles(filepath.Join(copied, "inventories"), "fs_one", "inv_one"), 1)
	copiedBefore := testTree(t, copied)
	if err := os.Rename(home, filepath.Join(base, "home.moved")); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, copied, home)

	if err := RemoveInventoryFiles(t.Context(), files, 1); !errors.Is(err, errNotOwnFolder) {
		t.Fatalf("removal through a linked home: %v, want it refused", err)
	}
	if after := testTree(t, copied); !slices.Equal(after, copiedBefore) {
		t.Fatalf("the copy after the removal = %q, want %q", after, copiedBefore)
	}
}

// TestRemoveInventoryFilesFollowsNoLink puts links where the lister's
// folders belong, to another listing and to a folder outside the home: no
// file behind any of them is removed, and each link is left or removed as
// a link where swath writes a file.
func TestRemoveInventoryFilesFollowsNoLink(t *testing.T) {
	base := testDir(t)
	inventories := filepath.Join(base, "inventories")
	outside := filepath.Join(base, "outside")
	writeTestFile(t, filepath.Join(outside, "part-00000.parquet"), "outside")
	writeTestFile(t, filepath.Join(outside, "journal"), "outside")
	writeTestFile(t, filepath.Join(outside, manifestName), testListingManifest)

	other := NewInventoryFiles(inventories, "fs_one", "inv_two")
	writeTestListing(t, other, 1)
	otherBefore := testTree(t, other.Folder())

	linked := NewInventoryFiles(inventories, "fs_one", "inv_one")
	testtemp.DirectoryLink(t, other.Folder(), linked.Folder())
	if err := RemoveInventoryFiles(t.Context(), linked, 1); err != nil {
		t.Fatal(err)
	}
	if after := testTree(t, other.Folder()); !slices.Equal(after, otherBefore) {
		t.Fatalf("the listing behind a linked run folder = %q, want %q", after, otherBefore)
	}

	inner := NewInventoryFiles(inventories, "fs_one", "inv_three")
	writeTestFile(t, filepath.Join(inner.Folder(), "run.json"), "{}")
	for _, name := range []string{"data", ".swath", manifestName} {
		target := outside
		if name == manifestName {
			target = filepath.Join(outside, manifestName)
		}
		testtemp.Symlink(t, target, filepath.Join(inner.Folder(), name))
	}
	if err := RemoveInventoryFiles(t.Context(), inner, 1); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, outside); !slices.Equal(got, []string{"journal", manifestName, "part-00000.parquet"}) {
		t.Fatalf("outside after the removal = %q", got)
	}
	if got := testTree(t, inner.Folder()); !slices.Equal(got, []string{".swath", "data"}) {
		t.Fatalf("the run folder after the removal = %q, want the folder links alone", got)
	}
}

// TestRemoveCopiedInventoryRemovesItWhole removes a copy whose parts have
// names of their own, and links among them: to a file, to a folder and to
// another inventory. What they lead to stays, and so does the inventory
// beside it.
func TestRemoveCopiedInventoryRemovesItWhole(t *testing.T) {
	base := testDir(t)
	inventories := filepath.Join(base, "inventories")
	outside := filepath.Join(base, "outside")
	writeTestFile(t, filepath.Join(outside, "kept"), "outside")
	copied, other := NewInventoryFiles(inventories, "fs_one", "inv_one"), NewInventoryFiles(inventories, "fs_one", "inv_two")
	for _, name := range []string{manifestName, "rows.parquet", "data/part-00000.parquet", "a/b/c/part", ".swath/own", "note.txt"} {
		writeTestFile(t, filepath.Join(copied.Folder(), filepath.FromSlash(name)), "x")
	}
	writeTestFile(t, copied.OwnerPath(), "")
	writeTestFile(t, filepath.Join(other.Folder(), manifestName), "x")
	writeTestFile(t, other.OwnerPath(), "")
	testtemp.Symlink(t, filepath.Join(outside, "kept"), filepath.Join(copied.Folder(), "a", "link"))
	testtemp.DirectoryLink(t, outside, filepath.Join(copied.Folder(), "a", "b", "outside"))
	testtemp.DirectoryLink(t, other.Folder(), filepath.Join(copied.Folder(), "other"))

	for range 2 { // A removal can be made again.
		if err := RemoveCopiedInventory(copied); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"inventories/", "inventories/fs_one/", "inventories/fs_one/inv_two.owner", "inventories/fs_one/inv_two/", "inventories/fs_one/inv_two/manifest.json", "outside/", "outside/kept"}
	if got := testTree(t, base); !slices.Equal(got, want) {
		t.Fatalf("after the removal = %q, want %q", got, want)
	}
}

// TestRemoveCopiedInventoryLeavesAnotherDevice mounts a folder in a copy: it
// stays with all in it, and the rest goes.
func TestRemoveCopiedInventoryLeavesAnotherDevice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file information names no device")
	}
	files := NewInventoryFiles(filepath.Join(testDir(t), "inventories"), "fs_one", "inv_one")
	for _, name := range []string{manifestName, "a/part", "a/mount/kept"} {
		writeTestFile(t, filepath.Join(files.Folder(), filepath.FromSlash(name)), "x")
	}
	ops := cleanupOps{deviceOf: placeOnAnotherDevice(t, filepath.Join(files.Folder(), "a", "mount"))}
	if err := ops.removeCopiedInventory(files); err != nil {
		t.Fatal(err)
	}
	if got, want := testTree(t, files.Folder()), []string{"a/", "a/mount/", "a/mount/kept"}; !slices.Equal(got, want) {
		t.Fatalf("after the removal = %q, want %q", got, want)
	}
}

// TestRemoveStorageFolderRemovesOnlyAnEmptyFolder removes three storage
// folders: an empty one goes; one holding a person's note stays with it;
// a link in a storage folder's place stays, and so does the folder it
// points to. A storage folder already gone, or a missing inventories
// folder, is no error.
func TestRemoveStorageFolderRemovesOnlyAnEmptyFolder(t *testing.T) {
	base := testDir(t)
	inventories := filepath.Join(base, "inventories")
	if err := os.MkdirAll(filepath.Join(inventories, "fs_empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(inventories, "fs_kept", "a-note-of-mine.txt"), "mine")
	if err := os.MkdirAll(filepath.Join(base, "elsewhere"), 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, filepath.Join(base, "elsewhere"), filepath.Join(inventories, "fs_linked"))

	for _, id := range []string{"fs_empty", "fs_kept", "fs_linked", "fs_gone"} {
		if err := RemoveStorageFolder(inventories, id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if got, want := testTree(t, base), []string{"elsewhere/", "inventories/", "inventories/fs_kept/", "inventories/fs_kept/a-note-of-mine.txt", "inventories/fs_linked"}; !slices.Equal(got, want) {
		t.Fatalf("left = %q, want %q", got, want)
	}
	if err := RemoveStorageFolder(filepath.Join(base, "missing"), "fs_empty"); err != nil {
		t.Fatalf("a missing inventories folder: %v", err)
	}
}

// TestRemoveInventoryFilesLeavesAnotherDevice places three of swath's
// folders on another device, as mounts would be: data, the workspace's
// spill folder one descent further down, and an empty suspect folder.
// The device comes from cleanupOps.deviceOf, which the test drives because it
// cannot mount a file system. Nothing on another device is removed, nor is
// the empty folder in a mount point's place; the rest is.
func TestRemoveInventoryFilesLeavesAnotherDevice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file information names no device")
	}
	files := NewInventoryFiles(filepath.Join(testDir(t), "inventories"), "fs_one", "inv_one")
	writeTestListing(t, files, 1)
	if err := os.Mkdir(filepath.Join(files.Folder(), ".swath", "suspect"), 0o700); err != nil {
		t.Fatal(err)
	}

	ops := cleanupOps{deviceOf: placeOnAnotherDevice(t,
		filepath.Join(files.Folder(), "data"),
		filepath.Join(files.Folder(), ".swath", "spill"),
		filepath.Join(files.Folder(), ".swath", "suspect"),
	)}

	if err := ops.removeInventoryFiles(t.Context(), files, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{
		".swath/",
		".swath/spill/",
		".swath/spill/00000001.spill",
		".swath/spill/durable/",
		".swath/spill/durable/0123456789abcdef0123456789abcdef.spill",
		".swath/spill/durable/ledger",
		".swath/suspect/",
		"data/",
		"data/part-00000.parquet",
		"data/part-00001.parquet",
	}
	if got := testTree(t, files.Folder()); !slices.Equal(got, want) {
		t.Fatalf("the run folder after the removal = %q, want %q", got, want)
	}
}

// placeOnAnotherDevice returns a device-lookup function that reports each
// folder in mounts, and every folder under it, on another device than the
// folder that holds it, as a file system mounted there would be. The test
// injects this device lookup because it cannot mount a file system.
func placeOnAnotherDevice(t *testing.T, mounts ...string) func(fs.FileInfo) (uint64, bool) {
	t.Helper()
	var mounted []fs.FileInfo
	for _, mount := range mounts {
		err := filepath.WalkDir(mount, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			info, err := os.Stat(path)
			mounted = append(mounted, info)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	return func(info fs.FileInfo) (uint64, bool) {
		device, known := fileDevice(info)
		if slices.ContainsFunc(mounted, func(folder fs.FileInfo) bool { return os.SameFile(info, folder) }) {
			device++
		}
		return device, known
	}
}

// TestRemoveInventoryFilesLeavesAMountedManagedFolder mounts, in turn, the
// inventories folder and the storage's folder below the home: nothing of
// the inventory in the mount is removed, its owner lock included.
func TestRemoveInventoryFilesLeavesAMountedManagedFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file information names no device")
	}
	for _, mount := range []string{"inventories", filepath.Join("inventories", "fs_one")} {
		t.Run(mount, func(t *testing.T) {
			home := testDir(t)
			files := NewInventoryFiles(filepath.Join(home, "inventories"), "fs_one", "inv_one")
			writeTestListing(t, files, 1)
			ops := cleanupOps{deviceOf: placeOnAnotherDevice(t, filepath.Join(home, mount))}
			before := testTree(t, home)

			if err := ops.removeInventoryFiles(t.Context(), files, 1); err != nil {
				t.Fatal(err)
			}
			if after := testTree(t, home); !slices.Equal(after, before) {
				t.Fatalf("the home after the removal = %q, want %q", after, before)
			}
		})
	}
}

// TestRemoveStorageFolderLeavesAMountedInventoriesFolder mounts the
// inventories folder holding an empty storage folder: it stays.
func TestRemoveStorageFolderLeavesAMountedInventoriesFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file information names no device")
	}
	home := testDir(t)
	inventories := filepath.Join(home, "inventories")
	if err := os.MkdirAll(filepath.Join(inventories, "fs_empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	ops := cleanupOps{deviceOf: placeOnAnotherDevice(t, inventories)}

	if err := ops.removeStorageFolder(inventories, "fs_empty"); err != nil {
		t.Fatal(err)
	}
	if got, want := testTree(t, home), []string{"inventories/", "inventories/fs_empty/"}; !slices.Equal(got, want) {
		t.Fatalf("the home after the removal = %q, want %q", got, want)
	}
}

// TestClearUnfinishedRunLeavesAMount mounts, in turn, the inventories
// folder, the storage's folder and the run folder, each holding an
// unfinished run's run.json and no journal or manifest: clearing the run
// leaves it, through a workspace opened after the mount.
func TestClearUnfinishedRunLeavesAMount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file information names no device")
	}
	for _, mount := range []string{"inventories", "inventories/fs_one", "inventories/fs_one/inv_one"} {
		t.Run(mount, func(t *testing.T) {
			home := testDir(t)
			run := filepath.Join(home, "inventories", "fs_one", "inv_one")
			writeTestFile(t, filepath.Join(run, "run.json"), "{}")
			deviceOf := placeOnAnotherDevice(t, filepath.Join(home, filepath.FromSlash(mount)))

			workspace, err := (workspaceOps{deviceOf: deviceOf}).openWorkspace(home, "inventories", "fs_one", false)
			if err != nil {
				t.Fatal(err)
			}
			defer workspace.Close()
			if err := workspace.clearUnfinishedRun(workspace.Files("inv_one"), cleanupOps{deviceOf: deviceOf}); err != nil {
				t.Fatal(err)
			}
			if got := testTree(t, run); !slices.Equal(got, []string{"run.json"}) {
				t.Fatalf("the run folder after clearing = %q, want run.json kept", got)
			}
		})
	}
}
