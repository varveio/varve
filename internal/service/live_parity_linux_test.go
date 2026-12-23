// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestLiveUsageMatchesSavedFilesystem uses the harness's mount at a
// temporary root. Sparse blocks, a link spanning siblings and an unread
// directory all have the same figures from the walk and the inventory.
func TestLiveUsageMatchesSavedFilesystem(t *testing.T) {
	root := testtemp.NewDisk(t)
	record := openV1Record(t)
	disk := record.AddFilesystem(t, root.Path)
	if swathtest.FilesystemSettings(t, disk).Path != root.Path {
		t.Fatal("the mounted fixture was not selected")
	}
	for _, name := range []string{"left", "right", "unreadable"} {
		if err := os.Mkdir(filepath.Join(root.Path, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root.Path, "left", "sample")
	if err := os.WriteFile(file, []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(root.Path, "right", "hardlink")); err != nil {
		t.Fatal(err)
	}
	sparse, err := os.Create(filepath.Join(root.Path, "right", "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	truncate := sparse.Truncate(16 << 20)
	if err := errors.Join(truncate, sparse.Close()); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(root.Path, "unreadable")
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(unreadable, 0o700)
	if _, err := os.ReadDir(unreadable); !errors.Is(err, os.ErrPermission) {
		t.Skip("the test user can read the chmod 000 directory")
	}

	ctx := t.Context()
	usage, err := record.Client.GetUsageWithResponse(ctx, disk.ID, &apiv1.GetUsageParams{})
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code() != apierr.CodeInventoryRequired {
		t.Fatalf("default usage = %v, %v; want INVENTORY_REQUIRED", usage, err)
	}
	live, err := record.Client.GetUsageWithResponse(ctx, disk.ID, &apiv1.GetUsageParams{Source: new(apiv1.SourceLive)})
	if err != nil || live.JSON200 == nil || live.JSON200.InventoryID != nil {
		t.Fatalf("live usage = %v, %v; want an answer with null inventory_id", live, err)
	}
	livePatterns, err := record.Client.GetPathPatternsWithResponse(ctx, disk.ID, &apiv1.GetPathPatternsParams{Source: new(apiv1.SourceLive)})
	if err != nil || livePatterns.JSON200 == nil || !reflect.DeepEqual(livePatterns.JSON200.Subtree, live.JSON200.Subtree) {
		t.Fatalf("live summary = %v, %v; want the live du totals", livePatterns, err)
	}

	dataset := filepath.Join(t.TempDir(), "saved")
	held, err := localfs.OpenDirectory(ctx, root.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	result, err := command.List(ctx, command.ListOptions{Root: &command.HeldRoot{Dir: held, URI: root.Path}, Output: dataset})
	if result.Class != "incomplete" {
		t.Fatalf("save unreadable fixture: %v, %v; want an incomplete saved inventory", result, err)
	}
	imported, err := record.Client.ImportInventoryWithResponse(ctx, disk.ID, apiv1.ImportInventoryJSONRequestBody{Location: dataset, Use: new(true)})
	if err != nil || imported.JSON201 == nil {
		t.Fatalf("import inventory = %v, %v", imported, err)
	}
	saved, err := record.Client.GetUsageWithResponse(ctx, disk.ID, &apiv1.GetUsageParams{})
	if err != nil || saved.JSON200 == nil || saved.JSON200.InventoryID == nil {
		t.Fatalf("saved usage = %v, %v; want the imported inventory", saved, err)
	}
	if !reflect.DeepEqual(saved.JSON200.Subtree, live.JSON200.Subtree) || saved.JSON200.Coverage != live.JSON200.Coverage {
		t.Fatalf("live subtree = %+v (%s), saved = %+v (%s)", live.JSON200.Subtree, live.JSON200.Coverage, saved.JSON200.Subtree, saved.JSON200.Coverage)
	}
	measure := live.JSON200.Subtree
	if measure.FileCount == nil || *measure.FileCount != 2 || live.JSON200.Coverage != apiv1.CoverageTruncated {
		t.Fatalf("live subtree = %+v (%s), want two files and truncated coverage", measure, live.JSON200.Coverage)
	}
	t.Logf("live and saved: files=%d size_bytes=%d allocated_bytes=%d coverage=%s", *measure.FileCount, *measure.SizeBytes, *measure.AllocatedBytes, live.JSON200.Coverage)
}

// TestLiveReadKeepsInspectedRoot replaces the path during the mount lookup,
// after its directory has opened. All three readers must see the held directory.
func TestLiveReadKeepsInspectedRoot(t *testing.T) {
	for _, command := range []string{"du", "summary", "ls"} {
		t.Run(command, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "disk")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "original"), []byte("content"), 0o600); err != nil {
				t.Fatal(err)
			}
			armed, swapped := false, false
			restore := localfs.UseMountLocator(func(ctx context.Context, path string) (mounts.Location, error) {
				if armed && path == root && !swapped {
					if err := os.Rename(root, root+"-held"); err != nil {
						return mounts.Location{}, err
					}
					if err := os.Mkdir(root, 0o700); err != nil {
						return mounts.Location{}, err
					}
					swapped = true
				}
				return swathtest.EveryFolderIsAMount(ctx, path)
			})
			t.Cleanup(restore)
			record := openV1Record(t)
			disk := record.AddFilesystem(t, root)
			if swathtest.FilesystemSettings(t, disk).Path != root {
				t.Fatal("the mounted fixture was not selected")
			}
			armed = true

			var count *int64
			switch command {
			case "du":
				result, err := record.Client.GetUsageWithResponse(t.Context(), disk.ID, &apiv1.GetUsageParams{Source: new(apiv1.SourceLive)})
				if err != nil || result.JSON200 == nil {
					t.Fatalf("live usage = %v, %v", result, err)
				}
				count = result.JSON200.Subtree.FileCount
			case "summary":
				result, err := record.Client.GetPathPatternsWithResponse(t.Context(), disk.ID, &apiv1.GetPathPatternsParams{Source: new(apiv1.SourceLive)})
				if err != nil || result.JSON200 == nil {
					t.Fatalf("live summary = %v, %v", result, err)
				}
				count = result.JSON200.Subtree.FileCount
			case "ls":
				result, err := record.Client.ListEntriesWithResponse(t.Context(), disk.ID, &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive)})
				if err != nil || result.JSON200 == nil {
					t.Fatalf("live listing = %v, %v", result, err)
				}
				if !swapped {
					t.Fatal("the mount lookup did not reach the swap")
				}
				entries := result.JSON200.Items
				if len(entries) != 1 || entries[0].DisplayName != "original" {
					t.Fatalf("live listing returned %d entries (%v), want only original from the inspected directory", len(entries), entries)
				}
				return
			}

			if !swapped {
				t.Fatal("the mount lookup did not reach the swap")
			}
			if count == nil {
				t.Fatal("the live read returned no file count")
			}
			if *count != 1 {
				t.Fatalf("live read counted %d files, want 1 from the inspected directory", *count)
			}
		})
	}
}
