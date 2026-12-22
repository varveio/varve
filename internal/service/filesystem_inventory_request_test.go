// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestFilesystemInventoryRefusesAReplacedRoot refuses to list a Filesystem
// whose registered root was replaced by a symbolic link to another tree, as
// a live refresh of it does, before any inventory is recorded or child
// started.
func TestFilesystemInventoryRefusesAReplacedRoot(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "elsewhere.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, root); err != nil {
		t.Fatal(err)
	}

	_, refreshErr := selected.Refresh(ctx, id.String(), "", apiv1.RefreshRequest{})
	_, err := selected.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{})
	var refused, refreshRefused *apierr.Error
	if !errors.As(err, &refused) || !errors.As(refreshErr, &refreshRefused) || refused.Code() != apierr.CodeInvalidPath || refused.Code() != refreshRefused.Code() || refused.Message() != refreshRefused.Message() {
		t.Fatalf("create on a replaced root = %v, want the live refresh's %v", err, refreshErr)
	}
	page, err := selected.Client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(id.String())})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("inventories after the refused create = (%+v, %v)", page, err)
	}
}

// TestFilesystemInventoryRefusesAPathThatIsNotUTF8 refuses to list a
// Filesystem whose path a manifest cannot record, before anything is
// recorded: its listing could never be shown to be of that Filesystem.
func TestFilesystemInventoryRefusesAPathThatIsNotUTF8(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	root := mkdirNonUTF8(t, 0o700)
	slug := "bad-name"
	created, err := selected.backend.Service.AddFilesystem(ctx, storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: created.Resource.Filesystem.ID}}
	_, err = selected.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{})
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidRequest || refused.Details()["field"] != "storage" {
		t.Fatalf("create on a path that is not UTF-8 = %v, want INVALID_REQUEST", err)
	}
	page, err := selected.Client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(id.String())})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("inventories after the refused create = (%+v, %v)", page, err)
	}
}

// TestFilesystemImportRefusesAFinishTimeItCannotRecord refuses a dataset
// whose listing finished at a time outside the years the record carries,
// at the zero time the record reads as absent, or in the microsecond after
// it, which the record would keep as the zero time; and records nothing.
func TestFilesystemImportRefusesAFinishTimeItCannotRecord(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)

	for _, finished := range []string{"9999-12-31T23:59:59-01:00", "0001-01-01T00:00:00Z", "0001-01-01T00:00:00.000000001Z"} {
		dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
		swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
			swathtest.Extension(manifest)["coverage"].(map[string]any)["listing_finished_at"] = finished
		})

		_, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: dataset})
		var refused *apierr.Error
		if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidInventory || refused.Details()["reason"] != "not_a_listing" {
			t.Errorf("import of a listing finished at %s = %v, want INVALID_INVENTORY/not_a_listing", finished, err)
		}
	}
	page, err := selected.Client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(id.String())})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("inventories after the refused imports = (%+v, %v)", page, err)
	}
}

// TestFilesystemImportIsUsedOnlyWhenUseAdmitsIt imports Filesystem listings
// whose manifests the use checks refuse, though they name the whole tree at
// its end: each is recorded with its use error, and the inventory in use
// stays in use.
func TestFilesystemImportIsUsedOnlyWhenUseAdmitsIt(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	if err := selected.ImportInUse(ctx, id.String(), swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)); err != nil {
		t.Fatal(err)
	}
	before, err := selected.GetStorage(ctx, id.String())
	if err != nil || before.InventoryID == nil {
		t.Fatalf("Filesystem before = (%+v, %v)", before.InventoryID, err)
	}

	for name, change := range map[string]func(coverage map[string]any){
		"complete absent":       func(coverage map[string]any) { delete(coverage, "complete") },
		"a negative unreadable": func(coverage map[string]any) { coverage["complete"], coverage["unreadable"] = false, -1 },
	} {
		dataset := swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)
		swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
			change(swathtest.Extension(manifest)["coverage"].(map[string]any))
		})
		imported, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: dataset})
		item := imported.Inventory
		// v1 reports both coverage faults as unreadable without naming the field.
		if err != nil || !imported.Created || item.InUse || item.UseError == nil || item.UseError.Code != "INVENTORY_NOT_USABLE" || item.UseError.Details["reason"] != "unreadable" {
			t.Errorf("%s: created %t, in use %t, use error %+v, import error %v, want recorded with INVENTORY_NOT_USABLE/unreadable", name, imported.Created, item.InUse, item.UseError, err)
		}
		after, err := selected.GetStorage(ctx, id.String())
		if err != nil || !reflect.DeepEqual(after.InventoryID, before.InventoryID) {
			t.Errorf("%s: Filesystem inventory = (%+v, %v), want %+v", name, after.InventoryID, err, before.InventoryID)
		}
	}
}

// TestFilesystemInventoryIsRequestedAndPutInUse requests an inventory of a
// Filesystem whose tree has a directory the listing cannot read. The
// built-in swath lists the root on one filesystem; the listing reached the
// end of its scope, so it completes and is put in use, and the Filesystem's
// read names the inventory on its attached handle.
func TestFilesystemInventoryIsRequestedAndPutInUse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("aa"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "b.txt"), []byte("bbb"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(root, "locked")
	if runtime.GOOS == "windows" {
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		testtemp.Unreadable(t, locked)
	} else {
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	}

	_, err := selected.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{Anonymous: new(true)})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || portable.Details()["field"] != "anonymous" {
		t.Fatalf("anonymous Filesystem inventory = %v", err)
	}

	started, err := selected.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{})
	if err != nil || !started.Created || started.Inventory.StorageID != id.String() {
		t.Fatalf("create = (%+v, %v)", started, err)
	}
	settled := selected.WaitInventory(t, started.Inventory.ID)
	if settled.Status != apiv1.InventoryStatusCompleted || settled.Result == nil || !settled.InUse {
		t.Fatalf("settled inventory = %+v", settled)
	}
	if settled.Result.Coverage != apiv1.CoverageTruncated || settled.Result.FileCount != 2 || settled.Result.SizeBytes == nil || *settled.Result.SizeBytes != 5 {
		t.Fatalf("result = %+v, want two files and five bytes on one filesystem", settled.Result)
	}

	read, err := selected.GetStorage(ctx, id.String())
	if err != nil || read.InventoryID == nil || *read.InventoryID != settled.ID {
		t.Fatalf("Filesystem after the inventory = (%+v, %v)", read.InventoryID, err)
	}
	page, err := selected.Entries(ctx, id.String(), apiv1.ListEntriesParams{Source: new(apiv1.SourceInventory)})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, child := range page.Items {
		keys = append(keys, child.DisplayName)
	}
	if page.Listing.Source != apiv1.SourceInventory {
		t.Fatalf("root contents evidence = %+v, want the inventory", page.Listing)
	}
	if !slices.Contains(keys, "a.txt") || len(keys) != 3 {
		t.Fatalf("root contents from the inventory = %q", keys)
	}
}

// TestFilesystemImportStaysExternal checks that a listing outside the store can
// be put in use and a refused import inside the store leaves it in place.
func TestFilesystemImportStaysExternal(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	id, root := selected.InventoryFilesystemID(t)

	outside := swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)
	external, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: outside})
	item := external.Inventory
	if err != nil || !external.Created || item.Ownership != apiv1.InventoryOwnershipExternal || *item.Location != outside || !item.InUse || item.Result == nil {
		t.Fatalf("external import = (%+v, %v)", external, err)
	}

	adopted := filepath.Join(home.InventoriesDirectory(), id.String(), "copied-run")
	if err := os.MkdirAll(filepath.Dir(adopted), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(adopted, os.DirFS(swathtest.LocalAt(t, swathtest.LocalNames, root))); err != nil {
		t.Fatal(err)
	}
	_, err = selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: adopted})
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInvalidInventory || refusal.Details()["reason"] != "in_varve_store" {
		t.Fatalf("import inside the managed store = %v", err)
	}
	read, err := selected.GetStorage(ctx, id.String())
	if err != nil || read.InventoryID == nil || *read.InventoryID != item.ID {
		t.Fatalf("Filesystem after refusal = (%+v, %v)", read.InventoryID, err)
	}
}

// TestOtherMachineFilesystemRefusesARequestedInventory refuses to list a
// Filesystem whose tree is on another machine, and still imports a listing
// of it made there.
func TestOtherMachineFilesystemRefusesARequestedInventory(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	home := selected.home
	id, root := selected.InventoryFilesystemID(t)
	db, err := sql.Open("sqlite", home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, id.Payload, "laptop")

	if _, err := selected.CreateInventory(ctx, id.String(), apiv1.CreateInventoryRequest{}); !swathtest.HasCode(err, apierr.CodeOnOtherMachine) {
		t.Fatalf("create on another machine = %v", err)
	}
	page, err := selected.Client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(id.String())})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("inventories after a refused create = (%+v, %v)", page, err)
	}
	imported, err := selected.ImportInventory(ctx, id.String(), apiv1.ImportInventoryRequest{Location: swathtest.RefreshableDatasetAt(t, swathtest.LocalEntries, root)})
	if err != nil || !imported.Inventory.InUse {
		t.Fatalf("import on another machine = (%+v, %v)", imported, err)
	}
	if _, err := selected.Client.ResumeInventoryWithResponse(ctx, imported.Inventory.ID); !swathtest.HasCode(err, apierr.CodeInventoryNotResumable) {
		t.Fatalf("resume of a completed inventory on another machine = %v", err)
	}
}
