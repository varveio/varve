// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestRefreshPathFromTheInventoryIsTheReadersTally makes an inventory of a
// real tree with the built-in swath and puts it in use, then refreshes two
// registered folders from it through the production handler. Each gets the
// figures listEntries gives the same folder from the same inventory, lane
// AD's reader: a hard link counted once within the folder, as du -s counts
// it, and a symbolic link not followed. The observations name the
// inventory, which the answer names too, and were observed at the end of
// its listing. A refresh that expects another inventory is refused.
func TestRefreshPathFromTheInventoryIsTheReadersTally(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	opened := openV1Record(t)
	created, root := opened.inventoryFilesystem(t)
	id, home := storageIDOf(t, created), opened.home
	top := filepath.Join(root, "top")
	pair := filepath.Join(top, "pair")
	if err := os.MkdirAll(pair, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{"top/short.txt": "hello", "top/pair/one.txt": "hello", "top/pair/two.txt": "abcdefg"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(pair, "one.txt"), filepath.Join(pair, "same.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("one.txt", filepath.Join(pair, "link")); err != nil {
		t.Fatal(err)
	}
	if listed := opened.listInventory(t, created.ID); listed.Status != apiv1.InventoryStatusCompleted || !listed.InUse {
		t.Fatalf("inventory = %+v, want it completed and in use", listed)
	}

	v1 := opened.client
	harness := refreshHarness{v1: v1, id: id, root: root, home: home}
	harness.register(t, "top", "top/pair")
	if _, err := v1.UpdateStorageWithBodyWithResponse(ctx, id.String(), nil, "application/merge-patch+json", strings.NewReader(`{"slug": "work"}`)); err != nil {
		t.Fatal(err)
	}

	described, err := v1.GetStorageWithResponse(ctx, id.String())
	if err != nil {
		t.Fatal(err)
	}
	inventory, _ := at(decoded(t, described.Body), "inventory_id").(string)
	if inventory == "" {
		t.Fatalf("storage = %s, want an inventory in use", described.Body)
	}
	status, body := harness.refresh(t, ctx, id.String(), "top", `{"source": "inventory", "expected_inventory_id": "`+inventory+`"}`)
	if status != http.StatusOK || at(body, "source") != "inventory" || at(body, "inventory_id") != inventory || at(body, "updated_count") != 2.0 {
		t.Fatalf("refresh from the inventory = %d %v", status, body)
	}
	observedAt := at(body, "observed_at")

	read := map[string]any{}
	for _, level := range []string{"", "top"} {
		source := apiv1.SourceInventory
		response, err := harness.v1.ListEntriesWithResponse(ctx, id.String(), &apiv1.ListEntriesParams{Path: &level, Source: &source})
		if err != nil {
			t.Fatal(err)
		}
		page := decoded(t, response.Body)
		if at(page, "listing.observed_at") != observedAt || at(page, "listing.inventory_id") != inventory {
			t.Fatalf("observed at %v, want the end of the listing the reader gives, %v", observedAt, at(page, "listing"))
		}
		for _, entry := range page["items"].([]any) {
			read[at(entry, "path").(string)] = at(entry, "subtree")
		}
	}
	for _, path := range []string{"top", "top/pair"} {
		observation := at(harness.path(t, path), "observation")
		if at(observation, "source") != "inventory" || at(observation, "inventory_id") != inventory || at(observation, "observed_at") != observedAt {
			t.Fatalf("%s observation = %v, want it from %s", path, observation, inventory)
		}
		got, want := at(observation, "subtree"), read[path]
		for _, figure := range []string{"file_count", "size_bytes", "allocated_bytes", "last_modified_at"} {
			if at(got, figure) == nil || at(got, figure) != at(want, figure) {
				t.Errorf("%s %s = %v from the refresh, %v from the reader", path, figure, at(got, figure), at(want, figure))
			}
		}
	}
	if pairFiles := at(harness.path(t, "top/pair"), "observation.subtree.file_count"); pairFiles != 2.0 {
		t.Fatalf("top/pair holds %v files, want the hard-linked one once", pairFiles)
	}

	status, body = harness.refresh(t, ctx, id.String(), "top", `{"source": "inventory", "expected_inventory_id": "inv_d6jc2s8fctc5g3p2m7g0"}`)
	if status != http.StatusConflict || at(body, "error.code") != "INVENTORY_CONFLICT" || at(body, "error.details.inventory_id") != inventory {
		t.Fatalf("expecting another inventory = %d %v", status, body)
	}

	// The inventory in use and its handle are one snapshot: a handle read
	// apart from the selection, after the storage changed inventory, is
	// never what the read opens.
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := compose(store, home, "test", newCursorSecret(), nil)
	refresher := storage.NewRefresher(changedHandleStore{store}, record.resolver, record.service, nil)
	source := storage.EntrySourceInventory
	if _, err := refresher.RefreshPath(ctx, id, "top", storage.PathRefreshRequest{Source: &source}); err != nil {
		t.Fatalf("a read of the inventory in use = %v, want it read from the handle of its own snapshot", err)
	}

	// A manifest replaced at the listing's place, its parts left as they
	// are, is not the listing in use: a read of the inventory the server
	// holds open checks it again.
	handle, _, err := store.GetInventoryHandle(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	reencodeManifest(t, handle.Location)
	status, body = harness.refresh(t, ctx, id.String(), "top", `{"source": "inventory"}`)
	if status != http.StatusConflict || at(body, "error.code") != "INVENTORY_NOT_USABLE" || at(body, "error.details.reason") != "unreadable" {
		t.Fatalf("a replaced manifest = %d %v", status, body)
	}
}

// changedHandleStore is the record as a read taken after the storage
// changed its inventory sees it: the handle of the inventory first
// selected is gone.
type changedHandleStore struct {
	*sqlite.Store
}

func (changedHandleStore) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, false, nil
}

// TestRefreshPathOfARootThatCannotBeOpened refreshes a path of a
// Filesystem that expects no marker and whose root may not be opened: the
// storage cannot be reached, and nothing is published.
func TestRefreshPathOfARootThatCannotBeOpened(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens any folder")
	}
	harness := newRefreshHarness(t)
	harness.write(t, map[string]int{"data/a.txt": 6})
	harness.register(t, "data")
	if err := os.Chmod(harness.root, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(harness.root, 0o700) })

	status, body := harness.refresh(t, t.Context(), harness.id.String(), "data", `{}`)
	if status != http.StatusConflict || at(body, "error.code") != "STORAGE_UNREACHABLE" || at(body, "error.details.reason") != "not_a_mount" {
		t.Fatalf("a root that cannot be opened = %d %v", status, body)
	}
	if data := harness.path(t, "data"); at(data, "observation") != nil {
		t.Fatalf("an unreachable read published %v", at(data, "observation"))
	}
}
