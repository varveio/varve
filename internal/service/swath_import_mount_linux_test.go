// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package service

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
)

// A listing is read where its folder is, whatever device its files
// report: on an overlayfs whose files report another device than the
// directories that hold them, an import folder opens the manifest and a
// part. Stopping at another device is the rule of a walk of a Filesystem.
// The listing Varve made in its own store is listingrun's
// TestARunFolderOnAnotherDeviceThanItsFilesIsRead.
func TestListingFilesOnAnotherDeviceThanTheirFolderAreRead(t *testing.T) {
	overlay := swathtest.SplitDeviceOverlay(t)

	t.Run("an import folder", func(t *testing.T) {
		listing := filepath.Join(overlay, "listing")
		if err := os.CopyFS(listing, os.DirFS(swathtest.GCSListing(t))); err != nil {
			t.Fatal(err)
		}
		parts, err := filepath.Glob(filepath.Join(listing, "data", "*.parquet"))
		if err != nil || len(parts) == 0 {
			t.Fatalf("the fixture's parts = %v, %v", parts, err)
		}
		if !swathtest.OtherDevices(t, filepath.Dir(parts[0]), parts[0]) {
			t.Fatal("the part reports its directory's device")
		}

		folder, err := listingread.OpenImportFolder(t.Context(), listing)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = folder.Close() }()
		for _, member := range []string{"manifest.json", "data/" + filepath.Base(parts[0])} {
			file, err := folder.Open(t.Context(), member)
			if err != nil {
				t.Fatalf("%s: %v", member, err)
			}
			_ = file.Close()
		}
	})
}

// importOverlayFolder imports, into a Filesystem registered at a
// split-device overlay, a listing of its folder lab, checks that nothing
// was recorded and returns the import's error. The folder holds the file
// a, which reports another device than lab's, and each named
// subdirectory, which reports lab's own. The listing is kept to one
// filesystem, so that only its rows show the other device.
func importOverlayFolder(t *testing.T, subdirectories ...string) error {
	t.Helper()
	overlay := swathtest.SplitDeviceOverlay(t)
	record := openV1Record(t)
	folder := filepath.Join(overlay, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "a")
	if err := os.WriteFile(file, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !swathtest.OtherDevices(t, folder, file) {
		t.Fatal("the file reports its folder's device")
	}
	for _, name := range subdirectories {
		subdirectory := filepath.Join(folder, name)
		if err := os.Mkdir(subdirectory, 0o755); err != nil {
			t.Fatal(err)
		}
		if swathtest.OtherDevices(t, folder, subdirectory) {
			t.Fatal("the subdirectory reports another device than its folder")
		}
	}
	disk := record.AddFilesystem(t, overlay)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}

	_, err := record.ImportListing(t.Context(), disk.ID, swathtest.Import{Location: dataset, Use: new(false)})
	if recorded := record.inventoriesOf(t, disk.ID); len(recorded) != 0 {
		t.Errorf("inventories after the import = %+v, want none", recorded)
	}
	return err
}

// A listing of a folder with an entry on another device than the folder's
// beside entries that record the folder's is refused as scoped with no
// cause: it was kept to one filesystem already. The empty
// subdirectory records the folder's device; the file beside it reports
// another, as the top of a nested mount does.
func TestImportOfAFolderWithAnotherDeviceInsideHasNoCause(t *testing.T) {
	err := importOverlayFolder(t, "sub")
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "scoped" || refusal.Details()["cause"] != nil {
		t.Fatalf("import error = %v, want INVALID_INVENTORY scoped with no cause", err)
	}
}

// "One none of whose entries records that device [...] is
// `other_storage`" (commitInventory-prefix): the folder holds only a
// file that reports another device, so no entry of its listing records
// the folder's.
func TestImportOfAFolderWithOnlyAnotherDeviceInsideIsOfAnotherStorage(t *testing.T) {
	err := importOverlayFolder(t)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "other_storage" {
		t.Fatalf("import error = %v, want INVALID_INVENTORY other_storage", err)
	}
}
