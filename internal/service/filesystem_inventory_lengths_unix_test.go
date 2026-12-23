// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// allocatedBytes is the space on disk of the entry at path, as du counts
// it: st_blocks × 512.
func allocatedBytes(t *testing.T, path string) int64 {
	t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}

	return int64(stat.Blocks) * 512
}

// TestInventoryEntriesCarryBothSizes lists a Filesystem's folder top from
// an inventory the built-in swath made of a real tree, through the v1
// handler of the production backend: short.txt of 5 bytes, whose space on
// disk is whole blocks; an empty folder, below the root so that it cannot
// be taken for a mount point; and pair, a folder holding two files, one of
// them also named by a hard link, and a symlink. The file answers its
// length and its allocation; each folder answers the sum of its files'
// lengths, the symlink's left out, and its space on disk as du -s reports
// it, the symlink's included and the hard-linked file once in both.
func TestInventoryEntriesCarryBothSizes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	record := openV1Record(t)
	created, base := record.InventoryFilesystem(t)
	id := swathtest.StorageIDOf(t, created)
	root := filepath.Join(base, "top")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "short.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	pair := filepath.Join(root, "pair")
	if err := os.Mkdir(pair, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pair, "one.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pair, "two.txt"), []byte("abcdefg"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(pair, "one.txt"), filepath.Join(pair, "same.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("one.txt", filepath.Join(pair, "link")); err != nil {
		t.Fatal(err)
	}

	if listed := record.ListInventory(t, created.ID); listed.Status != apiv1.InventoryStatusCompleted || !listed.InUse {
		t.Fatalf("inventory = %+v, want it completed and in use", listed)
	}

	v1 := record.Client
	source := apiv1.SourceInventory
	top := "top"
	response, err := v1.ListEntriesWithResponse(ctx, id.String(), &apiv1.ListEntriesParams{Path: &top, Source: &source})
	if err != nil {
		t.Fatal(err)
	}
	page := response.JSON200
	if page == nil {
		t.Fatalf("list top from the inventory = %d %s", response.StatusCode(), response.Body)
	}

	entries := map[string]apiv1.Entry{}
	for _, entry := range page.Items {
		entries[entry.DisplayName] = entry
	}
	short := entries["short.txt"].Entry
	if short == nil || short.SizeBytes == nil || *short.SizeBytes != 5 || short.AllocatedBytes == nil || *short.AllocatedBytes != allocatedBytes(t, filepath.Join(root, "short.txt")) {
		t.Fatalf("short.txt = %+v, want its length 5 and its space on disk", short)
	}
	for name, want := range map[string]apiv1.SubtreeFacts{
		"empty": {FileCount: 0, SizeBytes: new(int64(0))},
		"pair":  {FileCount: 2, SizeBytes: new(int64(5 + 7))},
	} {
		folder := filepath.Join(root, name)
		allocated := allocatedBytes(t, folder)
		if name == "pair" {
			for _, name := range []string{"one.txt", "two.txt", "link"} {
				allocated += allocatedBytes(t, filepath.Join(folder, name))
			}
		}
		got := entries[name].Subtree
		if got == nil || got.FileCount != want.FileCount || got.SizeBytes == nil || *got.SizeBytes != *want.SizeBytes || got.AllocatedBytes == nil || *got.AllocatedBytes != allocated {
			t.Fatalf("%s subtree = %+v, want %d files of %d bytes taking %d", name, got, want.FileCount, *want.SizeBytes, allocated)
		}
	}
}

// TestInventoryUsageCountsFilesystemRoot checks the allocation shown by du
// after inventory creation and after a refresh of the root.
func TestInventoryUsageCountsFilesystemRoot(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	filesystem, root := record.InventoryFilesystem(t)
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := allocatedBytes(t, root) + allocatedBytes(t, file)

	check := func(t *testing.T, inventory apiv1.Inventory) {
		t.Helper()
		if inventory.Status != apiv1.InventoryStatusCompleted || !inventory.InUse {
			t.Fatalf("inventory = %+v, want it completed and in use", inventory)
		}
		got, err := record.Usage(ctx, filesystem.ID, apiv1.GetUsageParams{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Subtree.UnmeasuredEntries != 0 || got.Subtree.AllocatedBytes == nil || *got.Subtree.AllocatedBytes != want {
			t.Fatalf("root usage report = %+v, want %d bytes on disk (including root) and no unmeasured entries", got.Subtree, want)
		}
	}

	t.Run("create", func(t *testing.T) {
		check(t, record.ListInventory(t, filesystem.ID))
	})
	t.Run("refresh", func(t *testing.T) {
		response, err := record.Client.RefreshPathWithResponse(ctx, filesystem.ID, &apiv1.RefreshPathParams{Path: ""}, apiv1.RefreshRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON202 == nil {
			t.Fatalf("root refresh = %d %s, want an inventory listing", response.StatusCode(), response.Body)
		}
		check(t, record.WaitInventory(t, response.JSON202.Inventory.ID))
	})
}
