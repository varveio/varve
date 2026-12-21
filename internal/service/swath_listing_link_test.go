// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// importedAt is a Filesystem work and a listing of its root imported, not
// in use, from base/real/dataset, a location with no link in it.
func importedAt(t *testing.T, base string) (wiredRecord, string) {
	t.Helper()
	record := newWiredRecord(t)
	root := t.TempDir()
	if status, body := record.call(t, http.MethodPost, "/api/v1/storage", fmt.Sprintf(`{"slug": "work", "kind": "filesystem", "settings": {"path": %q}}`, root)); status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, body)
	}

	location := filepath.Join(base, "real", "dataset")
	if err := os.CopyFS(location, os.DirFS(oneFilesystemListing(t, root))); err != nil {
		t.Fatal(err)
	}
	status, imported := record.importing(t, "work", map[string]any{"location": location, "use": false})
	if status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, imported)
	}
	return record, imported["inventory"].(map[string]any)["id"].(string)
}

// An imported listing is read again, when it is put in use, through the
// production constructor's reader: at its plain location it reads as at
// import, and once a component of its location is a link to a folder
// holding the same bytes, the read is refused and serves nothing.
func TestImportedListingLaterReadFollowsNoLink(t *testing.T) {
	t.Run("plain", func(t *testing.T) {
		record, inventory := importedAt(t, t.TempDir())

		status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`)
		if status != http.StatusOK || answer["inventory_id"] != inventory {
			t.Fatalf("updateStorage = %d %v", status, answer)
		}
		if observation := record.observation(t, ""); observation["inventory_id"] != inventory {
			t.Fatalf("root observation = %v", observation)
		}
	})

	t.Run("intermediate directory link", func(t *testing.T) {
		base := t.TempDir()
		record, inventory := importedAt(t, base)
		if err := os.Rename(filepath.Join(base, "real"), filepath.Join(base, "moved")); err != nil {
			t.Fatal(err)
		}
		testtemp.Symlink(t, "moved", filepath.Join(base, "real"))

		status, answer := record.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`)
		wantError(t, "a later read through a link", status, answer, http.StatusConflict, "INVENTORY_NOT_USABLE", map[string]any{"reason": "unreadable"})
		if status, got := record.call(t, http.MethodGet, "/api/v1/storage/work", ""); status != http.StatusOK || got["inventory_id"] != nil {
			t.Fatalf("getStorage = %d %v, want none in use", status, got)
		}
		if observation := record.observation(t, ""); observation != nil {
			t.Fatalf("root observation = %v, want none", observation)
		}
	})
}

// A home reached through a symlink lists a Filesystem, and the listing it
// made is put in use again through the server, read from the resolved
// home. Once the storage's folder of inventories below the resolved home
// is a link to a folder holding the same bytes, putting the listing in
// use is refused and leaves none in use.
func TestAHomeReachedThroughASymlinkReadsItsListingFollowingNoLinkBelow(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	resolved := filepath.Join(base, "real")
	if err := os.Mkdir(resolved, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "home")
	testtemp.Symlink(t, resolved, link)

	home := Home(link)
	backend, closeRecord, err := OpenBackend(ctx, home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeRecord != nil {
			if err := closeRecord(); err != nil {
				t.Error(err)
			}
		}
	}()
	selected := v1Over(t, backend, home)
	id, _ := selected.inventoryFilesystemID(t)
	inventory := requestListing(t, selected, id)

	clear := func() {
		t.Helper()
		if _, err := selected.updateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: wire.Null[string]()}); err != nil {
			t.Fatalf("take out of use = %v", err)
		}
	}
	putInUse := func() error {
		clear()
		_, err := selected.updateStorage(ctx, id.String(), apiv1.StoragePatch{InventoryID: wire.Of(inventory)})
		return err
	}
	if err := putInUse(); err != nil {
		t.Fatalf("put in use again = %v", err)
	}

	folder := filepath.Join(resolved, "inventories", id.String())
	selected = substituteListingFolder(t, selected, &closeRecord, folder)

	var refused *apierr.Error
	if err := putInUse(); !errors.As(err, &refused) || refused.Code() != apierr.CodeInventoryNotUsable || refused.Details()["reason"] != "unreadable" {
		t.Fatalf("put in use through a link = %v, want INVENTORY_NOT_USABLE unreadable", err)
	}
	read, err := selected.getStorage(ctx, id.String())
	if err != nil || read.InventoryID != nil {
		t.Fatalf("storage = (%v, %v), want none in use", read.InventoryID, err)
	}
}

// A dataset whose location is gone, or holds no manifest, is still the
// missing dataset its handle's errors name.
func TestOpenDatasetMissing(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	empty := t.TempDir()
	for name, location := range map[string]string{"gone": gone, "no manifest": empty} {
		listing, err := openDataset(t.Context(), location, nil, nil, datasetReads{})
		if !errors.Is(err, errDatasetMissing) {
			_ = listing.Close()
			t.Errorf("%s: openDataset = %v, want errDatasetMissing", name, err)
		}
	}
}

// linkListingFolder replaces the listing folder with a link to the same contents.
func linkListingFolder(t *testing.T, folder string) {
	t.Helper()
	if err := os.Rename(folder, folder+"-moved"); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, filepath.Base(folder)+"-moved", folder)
}
