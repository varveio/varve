// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package service

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"golang.org/x/sys/unix"
)

// splitDeviceOverlay mounts an overlayfs whose upper layer is a tmpfs and
// whose lower layer is the test's own disk, without the inode numbering
// that hides the layers. A file made in it reports the tmpfs device,
// while every directory reports the overlay's own. The test is skipped
// where the host cannot mount one or reports one device for both.
func splitDeviceOverlay(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	layers, lower, merged := filepath.Join(base, "layers"), filepath.Join(base, "lower"), filepath.Join(base, "merged")
	for _, directory := range []string{layers, lower, merged} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := unix.Mount("tmpfs", layers, "tmpfs", 0, "size=16m"); err != nil {
		t.Skipf("test host cannot mount a tmpfs: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(layers, 0); err != nil {
			t.Errorf("unmount the overlay's layers: %v", err)
		}
	})
	upper, work := filepath.Join(layers, "upper"), filepath.Join(layers, "work")
	for _, directory := range []string{upper, work} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	options := "lowerdir=" + lower + ",upperdir=" + upper + ",workdir=" + work + ",xino=off"
	if err := unix.Mount("overlay", merged, "overlay", 0, options); err != nil {
		t.Skipf("test host cannot mount an overlayfs: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(merged, 0); err != nil {
			t.Errorf("unmount the overlay: %v", err)
		}
	})

	probe := filepath.Join(merged, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !otherDevices(t, merged, probe) {
		t.Skip("a file in this overlayfs reports its directory's device")
	}
	return merged
}

// A listing is read where its folder is, whatever device its files
// report: on an overlayfs whose files report another device than the
// directories that hold them, an import folder opens the manifest and a
// part, and the listing Varve made in its own store is read back whole.
// Stopping at another device is the rule of a walk of a Filesystem.
func TestListingFilesOnAnotherDeviceThanTheirFolderAreRead(t *testing.T) {
	overlay := splitDeviceOverlay(t)

	t.Run("an import folder", func(t *testing.T) {
		listing := filepath.Join(overlay, "listing")
		if err := os.CopyFS(listing, os.DirFS(gcsListing(t))); err != nil {
			t.Fatal(err)
		}
		parts, err := filepath.Glob(filepath.Join(listing, "data", "*.parquet"))
		if err != nil || len(parts) == 0 {
			t.Fatalf("the fixture's parts = %v, %v", parts, err)
		}
		if !otherDevices(t, filepath.Dir(parts[0]), parts[0]) {
			t.Fatal("the part reports its directory's device")
		}

		folder, err := openImportFolder(t.Context(), listing)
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

	t.Run("the managed store", func(t *testing.T) {
		home := filepath.Join(overlay, "home")
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		evidence, binding, folder := runFolderEvidence(t, Home(home))
		if !otherDevices(t, folder, filepath.Join(folder, "manifest.json")) {
			t.Fatal("the manifest reports its folder's device")
		}

		read, err := evidence.ReadListing(t.Context(), binding)
		if err != nil || !read.Full {
			t.Fatalf("the run folder on the overlay = (%+v, %v), want full", read, err)
		}
	})
}

// A listing of a folder not kept to one filesystem, with a row on another
// device than the folder's, is refused as scoped with no cause: a listing
// kept to one filesystem still lists that row, so listing again with
// --one-file-system would not mend it (importScopeDevices). The file in
// the overlay's folder reports another device, as the top of a nested
// mount does.
func TestImportOfAFolderWithAnotherDeviceInsideHasNoCause(t *testing.T) {
	overlay := splitDeviceOverlay(t)
	record := openV1Record(t)
	folder := filepath.Join(overlay, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "a"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	disk := record.addFilesystem(t, overlay)
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: filesystemListingTier(),
	}); err != nil {
		t.Fatal(err)
	}

	_, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset, Use: new(false)})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "scoped" || refusal.Details()["cause"] != nil {
		t.Fatalf("import error = %v, want INVALID_INVENTORY scoped with no cause", err)
	}
}

// A folder that is Varve's own by its identity is refused as in Varve's
// store, however it is spelled: here a bind mount of it, which no symbolic
// link leads to, as another letter case does on a disk that ignores case.
func TestImportInventoryKnowsVarvesStoreByItsIdentity(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.addGCSBucket(t, "fixture-gcs")
	own := filepath.Join(record.home.InventoriesDirectory(), storageID, "copy")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(own, os.DirFS(swathFixture(t, gcsFixture))); err != nil {
		t.Fatal(err)
	}

	alias := t.TempDir()
	if err := unix.Mount(record.home.InventoriesDirectory(), alias, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("test host cannot bind-mount a folder: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(alias, 0); err != nil {
			t.Errorf("unmount alias: %v", err)
		}
	})

	location := filepath.Join(alias, storageID, "copy")
	status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": location, "use": false})
	wantError(t, "Varve's folder under another name", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store", "location": location})
}

// A managed listing's own folder, bind-mounted at a path outside the
// record, is still Varve's: it is refused as in Varve's store, not
// recorded as an external inventory.
func TestImportInventoryKnowsAManagedListingByItsIdentity(t *testing.T) {
	record := newWiredRecord(t)
	storageID := record.addGCSBucket(t, "fixture-gcs")
	own := filepath.Join(record.home.InventoriesDirectory(), storageID, "inv_managed")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(own, os.DirFS(swathFixture(t, gcsFixture))); err != nil {
		t.Fatal(err)
	}

	alias := t.TempDir()
	if err := unix.Mount(own, alias, "", unix.MS_BIND, ""); err != nil {
		t.Skipf("test host cannot bind-mount a folder: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(alias, 0); err != nil {
			t.Errorf("unmount alias: %v", err)
		}
	})

	status, answer := record.importing(t, "fixture-gcs", map[string]any{"location": alias, "use": false})
	wantError(t, "a managed listing under another name", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "in_varve_store", "location": alias})
	if page := record.inventories(t, ""); page["total"] != float64(0) {
		t.Fatalf("listInventories = %v", page)
	}
}
