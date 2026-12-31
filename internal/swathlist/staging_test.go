// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

const (
	receiveStorage = "fs_d6jc2vgfctc5g3p2m7jg"
	// otherStorage is a storage beside receiveStorage.
	otherStorage = "fs_d6jg0q8fctc5g3p2m7n0"
)

// changedAt sets the time that each file and folder under path was changed.
func changedAt(t *testing.T, path string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(path, func(name string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(name, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// everyStorage has every storage in the record.
func everyStorage(context.Context, extid.StorageID) (bool, error) { return true, nil }

// noneGivenUp has no inventory given up.
func noneGivenUp(context.Context, extid.StorageID, extid.Payload) (bool, error) { return false, nil }

// TestSweepAbandonedStagingGoesByTheLastWrite leaves folders that no process
// holds, each made over an hour ago. The one that was written within the hour
// stays, and so does an inventory's folder.
func TestSweepAbandonedStagingGoesByTheLastWrite(t *testing.T) {
	home := testDir(t)
	now := time.Now()
	for _, storage := range []string{receiveStorage, otherStorage} {
		folder := filepath.Join(home, "inventories", storage)
		for _, name := range []string{
			".received-10-aa/data/part-00000.parquet", ".received-10-aa.lock",
			".received-10-bb/data/part-00000.parquet",
			".received-10-cc.lock",
			".received-10-dd/deep/er/part", ".received-10-dd.lock",
			"inv_d6jg0q8fctc5g3p2m7n0/manifest.json",
		} {
			writeTestFile(t, filepath.Join(folder, filepath.FromSlash(name)), "x")
		}
		changedAt(t, folder, now.Add(-61*time.Minute))
		written := now.Add(-59 * time.Minute)
		if err := os.Chtimes(filepath.Join(folder, ".received-10-dd", "deep", "er", "part"), written, written); err != nil {
			t.Fatal(err)
		}
	}
	if err := NewListingInbox(home, "inventories", nil).SweepAll(t.Context(), everyStorage, noneGivenUp); err != nil {
		t.Fatal(err)
	}
	want := []string{
		".received-10-dd.lock", ".received-10-dd/", ".received-10-dd/deep/", ".received-10-dd/deep/er/", ".received-10-dd/deep/er/part",
		"inv_d6jg0q8fctc5g3p2m7n0/", "inv_d6jg0q8fctc5g3p2m7n0/manifest.json",
	}
	for _, storage := range []string{receiveStorage, otherStorage} {
		if tree := testTree(t, filepath.Join(home, "inventories", storage)); !slices.Equal(tree, want) {
			t.Errorf("after the sweep the folder of %s holds %q, want %q", storage, tree, want)
		}
	}
}

// TestSweepInSweepsTheFolderHeld gives the name of the held home to another
// before the sweep. The other has the same abandoned folder, which stays.
func TestSweepInSweepsTheFolderHeld(t *testing.T) {
	home := filepath.Join(testDir(t), "home")
	moved := home + "-moved"
	now := time.Now()
	storage := filepath.Join(home, "inventories", receiveStorage)
	writeTestFile(t, filepath.Join(storage, ".received-10-aa", "part"), "x")
	writeTestFile(t, filepath.Join(storage, ".received-10-aa.lock"), "")
	changedAt(t, storage, now.Add(-61*time.Minute))

	held, err := localfs.OpenFolder(home)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := os.Rename(home, moved); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	if err := os.CopyFS(home, os.DirFS(moved)); err != nil {
		t.Fatal(err)
	}
	changedAt(t, storage, now.Add(-61*time.Minute))

	if err := NewListingInboxIn(held, "inventories", nil).SweepAll(t.Context(), everyStorage, noneGivenUp); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, filepath.Join(moved, "inventories", receiveStorage)); len(tree) != 0 {
		t.Errorf("the sweep left %q in the held folder, want nothing", tree)
	}
	want := []string{".received-10-aa.lock", ".received-10-aa/", ".received-10-aa/part"}
	if tree := testTree(t, storage); !slices.Equal(tree, want) {
		t.Errorf("the folder that took the name holds %q, want %q", tree, want)
	}
}

// TestSweepLeavesAStagingFolderThatIsHeld sweeps three hours after a folder
// was made and last written. It stays while its lock is held, and goes once
// the process that held it has stopped.
func TestSweepLeavesAStagingFolderThatIsHeld(t *testing.T) {
	home := testDir(t)
	folder := filepath.Join(home, "inventories", receiveStorage)
	staged, err := newStaging(home, "inventories", receiveStorage)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(staged.Path(), "data", "part"), "x")
	want := []string{staged.name + ".lock", staged.name + "/", staged.name + "/data/", staged.name + "/data/part"}
	later := time.Now().Add(3 * time.Hour)
	if err := SweepAbandonedStaging(home, "inventories", receiveStorage, later); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, folder); !slices.Equal(tree, want) {
		t.Fatalf("the sweep left %q of a folder that is held, want %q", tree, want)
	}

	// A process that stops gives back its locks alone.
	if err := staged.lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(staged.root.Close(), staged.closeAncestors()); err != nil {
		t.Fatal(err)
	}
	if err := SweepAbandonedStaging(home, "inventories", receiveStorage, later); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, folder); len(tree) != 0 {
		t.Fatalf("the sweep left %q of a folder that nothing holds", tree)
	}
}

// TestStagingLeavesNothing discards a staging folder: its lock goes too.
func TestStagingLeavesNothing(t *testing.T) {
	home := testDir(t)
	staged, err := newStaging(home, "inventories", receiveStorage)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(staged.Path(), "a", "b"), "x")
	if err := staged.Discard(); err != nil {
		t.Fatal(err)
	}
	if tree := testTree(t, filepath.Join(home, "inventories", receiveStorage)); len(tree) != 0 {
		t.Fatalf("the storage's folder holds %q", tree)
	}
	if err := staged.Discard(); err != nil {
		t.Errorf("a second Discard = %v", err)
	}
}

// TestListingInboxInStaysBoundAfterRename verifies that NewListingInboxIn
// stages, reads, keeps, and sweeps inside the held home folder even after the
// home path is renamed and replaced by a symlink on disk.
func TestListingInboxInStaysBoundAfterRename(t *testing.T) {
	base := testDir(t)
	homeDir := filepath.Join(base, "home")
	movedDir := filepath.Join(base, "home-moved")
	decoyDir := filepath.Join(base, "decoy")
	for _, dir := range []string{homeDir, decoyDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	storageID, err := extid.ParseStorageID(receiveStorage)
	if err != nil {
		t.Fatal(err)
	}

	// Seed an abandoned staging folder and an unrecorded inventory in both homeDir and decoyDir.
	oldTime := time.Now().Add(-2 * time.Hour)
	givenUpID := extid.NewInventoryID(extid.Payload{5}).String()
	for _, dir := range []string{homeDir, decoyDir} {
		sdir := filepath.Join(dir, "inventories", receiveStorage)
		writeTestFile(t, filepath.Join(sdir, ".received-10-aa", "part"), "x")
		writeTestFile(t, filepath.Join(sdir, ".received-10-aa.lock"), "")
		writeTestFile(t, filepath.Join(sdir, givenUpID, manifestName), "old")
		writeTestFile(t, filepath.Join(sdir, givenUpID+".owner"), "")
		changedAt(t, sdir, oldTime)
	}

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	var readManifest string
	inbox := NewListingInboxIn(held, "inventories", func(_ context.Context, open func() (*os.Root, error), _ storage.RefreshBinding, _ storage.ManifestCheck) (storage.ImportedListing, error) {
		root, err := open()
		if err != nil {
			return storage.ImportedListing{}, err
		}
		defer root.Close()
		raw, err := root.ReadFile(manifestName)
		if err != nil {
			return storage.ImportedListing{}, err
		}
		readManifest = string(raw)
		return storage.ImportedListing{}, nil
	})

	if err := os.Rename(homeDir, movedDir); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	drop, _, parts := newFolderDrop(t, [2]string{"data/part-00000.parquet", "rows"})
	copied, err := inbox.Copy(t.Context(), storageID, drop)
	if err != nil {
		t.Fatalf("inbox.Copy: %v", err)
	}
	if err := copied.CopyParts(t.Context(), parts); err != nil {
		_ = copied.Discard()
		t.Fatalf("CopyParts: %v", err)
	}
	if _, err := copied.Read(t.Context(), storage.RefreshBinding{}, nil); err != nil {
		_ = copied.Discard()
		t.Fatalf("Read: %v", err)
	}
	if readManifest != copiedManifest {
		t.Fatalf("Read saw manifest %q, want %q", readManifest, copiedManifest)
	}
	keptPayload := extid.Payload{8}
	keptID := extid.NewInventoryID(keptPayload).String()
	if err := copied.Keep(t.Context(), keptPayload); err != nil {
		t.Fatalf("Keep: %v", err)
	}

	if err := inbox.Sweep(t.Context(), storageID, func(_ context.Context, _ extid.StorageID, id extid.Payload) (bool, error) {
		return id != keptPayload, nil
	}); err != nil {
		t.Fatalf("Sweep: %v", err)
	}

	// Moved real home must hold the kept listing and have swept the stale ones.
	movedWant := []string{
		keptID + ".owner",
		keptID + "/",
		keptID + "/data/",
		keptID + "/data/part-00000.parquet",
		keptID + "/" + manifestName,
	}
	if got := testTree(t, filepath.Join(movedDir, "inventories", receiveStorage)); !slices.Equal(got, movedWant) {
		t.Fatalf("moved home holds %q, want %q", got, movedWant)
	}

	// Decoy behind the symlink must remain untouched (no new listing, nothing swept).
	decoyWant := []string{
		".received-10-aa.lock",
		".received-10-aa/",
		".received-10-aa/part",
		givenUpID + ".owner",
		givenUpID + "/",
		givenUpID + "/" + manifestName,
	}
	if got := testTree(t, filepath.Join(decoyDir, "inventories", receiveStorage)); !slices.Equal(got, decoyWant) {
		t.Fatalf("decoy holds %q, want %q", got, decoyWant)
	}
}

func TestIsStagingEntry(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{".received-67a00000-0123456789abcdef", true},
		{".received-67a00000-0123456789abcdef.lock", true},
		{".received-nothex-0123", false},
		{".received-67a00000", false},
		{"inv_0123456789abcdef", false},
		{"", false},
	} {
		if got := IsStagingEntry(tc.name); got != tc.want {
			t.Errorf("IsStagingEntry(%q) = %t, want %t", tc.name, got, tc.want)
		}
	}
}
