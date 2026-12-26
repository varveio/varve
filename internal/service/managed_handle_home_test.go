// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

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
