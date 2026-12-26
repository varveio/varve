// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// linkedHome is a record whose home is reached through a symbolic link,
// composed by the production constructor, with one Filesystem listed as a
// whole and its folder dir registered unmeasured.
type linkedHome struct {
	selected  *v1Record
	base      string
	link      string
	resolved  string
	storage   extid.StorageID
	inventory string
}

func listedUnderALinkedHome(t *testing.T) linkedHome {
	t.Helper()
	base := t.TempDir()
	resolved := filepath.Join(base, "real")
	if err := os.Mkdir(resolved, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "home")
	testtemp.Symlink(t, resolved, link)

	selected := openV1RecordAt(t, Home(link))
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, selected.AddFilesystem(t, root))
	inventory := requestListing(t, selected, id)
	if _, err := selected.Register(t.Context(), id.String(), apiv1.CreatePathRequest{Path: "dir", Refresh: new(false)}); err != nil {
		t.Fatalf("register dir = %v", err)
	}

	return linkedHome{selected: selected, base: base, link: link, resolved: resolved, storage: id, inventory: inventory}
}

// namedRefresh refreshes dir from the listing named.
func (home linkedHome) namedRefresh(t *testing.T) error {
	t.Helper()
	_, err := home.selected.Refresh(t.Context(), home.storage.String(), "dir", apiv1.RefreshRequest{InventoryID: &home.inventory})
	return err
}

// putInUse takes the listing out of use and puts it in use again, which
// reads it.
func (home linkedHome) putInUse(t *testing.T) error {
	t.Helper()
	if _, err := home.selected.UpdateStorage(t.Context(), home.storage.String(), apiv1.StoragePatch{InventoryID: wire.Null[string]()}); err != nil {
		t.Fatalf("take out of use = %v", err)
	}
	_, err := home.selected.UpdateStorage(t.Context(), home.storage.String(), apiv1.StoragePatch{InventoryID: wire.Of(home.inventory)})
	return err
}

func wantUnreadable(t *testing.T, operation string, err error) {
	t.Helper()
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code() != apierr.CodeInventoryNotUsable || refused.Details()["reason"] != "unreadable" {
		t.Fatalf("%s = %v, want INVENTORY_NOT_USABLE unreadable", operation, err)
	}
}

// A named refresh under a home reached through a symlink reads the
// listing from the resolved home, and is refused once the storage's folder
// of inventories below the resolved home is a link to a folder holding the
// same bytes.
func TestANamedRefreshUnderALinkedHomeFollowsNoLinkBelow(t *testing.T) {
	home := listedUnderALinkedHome(t)
	if err := home.namedRefresh(t); err != nil {
		t.Fatalf("named refresh = %v", err)
	}

	folder := filepath.Join(home.resolved, "inventories", home.storage.String())
	if err := os.Rename(folder, folder+"-moved"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, filepath.Base(folder)+"-moved", folder)

	wantUnreadable(t, "named refresh through a link", home.namedRefresh(t))
}

// The home's link is retargeted, after the backend is composed, to a
// folder holding a byte-identical copy of the listing. Put in use and a
// named refresh go on reading the listing below the home resolved at
// composition, and once that listing is gone they are refused: neither
// reads the new target.
func TestARetargetedHomeLinkServesNoListingFromItsNewTarget(t *testing.T) {
	home := listedUnderALinkedHome(t)

	original := filepath.Join(home.resolved, "inventories")
	target := filepath.Join(home.base, "other")
	if err := os.CopyFS(filepath.Join(target, "inventories"), os.DirFS(original)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(home.link); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, target, home.link)

	if err := home.putInUse(t); err != nil {
		t.Fatalf("put in use with the original listing in place = %v", err)
	}
	if err := home.namedRefresh(t); err != nil {
		t.Fatalf("named refresh with the original listing in place = %v", err)
	}

	if err := os.RemoveAll(filepath.Join(original, home.storage.String())); err != nil {
		t.Fatal(err)
	}
	wantUnreadable(t, "put in use with only the new target's copy", home.putInUse(t))
	wantUnreadable(t, "named refresh with only the new target's copy", home.namedRefresh(t))
}

// TestAMovedHomeReadsItsManagedListingInUse puts a managed listing in use,
// moves the home to another folder and reads the Filesystem's contents
// through the listing from the record opened at the new place: what the
// record holds of a managed listing in use names no folder of the old home.
func TestAMovedHomeReadsItsManagedListingInUse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	parent := t.TempDir()
	first := Home(filepath.Join(parent, "first"))
	backend, closeRecord, err := OpenBackendWith(ctx, first, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = closeRecord()
		}
	})

	selected := v1Over(t, backend, first)
	id, root := selected.InventoryFilesystemID(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("aa"), 0o600); err != nil {
		t.Fatal(err)
	}
	settled := selected.ListInventory(t, id.String())
	if settled.Status != apiv1.InventoryStatusCompleted || !settled.InUse {
		t.Fatalf("settled inventory = %+v", settled)
	}

	closed = true
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}
	moved := Home(filepath.Join(parent, "moved"))
	if err := os.Rename(string(first), string(moved)); err != nil {
		t.Fatal(err)
	}

	reopened := openV1RecordAt(t, moved)
	page, err := reopened.Entries(ctx, id.String(), apiv1.ListEntriesParams{Source: new(apiv1.SourceInventory)})
	if err != nil {
		t.Fatalf("contents from the inventory in use after the home moved: %v", err)
	}
	var names []string
	for _, child := range page.Items {
		names = append(names, child.DisplayName)
	}
	if page.Listing.Source != apiv1.SourceInventory || !slices.Equal(names, []string{"a.txt"}) {
		t.Fatalf("contents after the home moved = %q from %+v, want a.txt from the inventory", names, page.Listing)
	}
}
