// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// heaviestUsage is a Filesystem usage report of two files among the heaviest
// by their space on disk: "unsized", whose length is not recorded, and
// "sized", of 5 bytes.
type heaviestUsage struct{ uncountedUsage }

func (heaviestUsage) FilesystemUsage(context.Context, storage.FilesystemRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	heavy := func(key string, measure usage.Measure) usage.HeavyFile {
		return usage.HeavyFile{File: usage.File{Key: key, Size: measure.Bytes, Allocation: measure.Allocation}, Measure: measure}
	}
	unsized := usage.Measure{Objects: 1, Unsized: 1, Allocation: usage.Allocation{Bytes: 8192, Known: 1}}
	sized := usage.Measure{Objects: 1, Bytes: 5, Allocation: usage.Allocation{Bytes: 4096, Known: 1}}
	both := usage.Measure{Objects: 2, Bytes: 5, Unsized: 1, Allocation: usage.Allocation{Bytes: 12288, Known: 2}}
	heaviest := &usage.Heaviest{Entries: 2, Files: []usage.HeavyFile{heavy("unsized", unsized), heavy("sized", sized)}}

	return usage.Result{Scoped: both, Total: both, Direct: both, Unregistered: both, Heaviest: heaviest}, usage.Run{}, nil
}

// TestLargestFileKeepsItsUnknownLength answers a file of no recorded length,
// which is among the largest by its space on disk, with no size and one
// unsized file, beside a file whose length is known.
func TestLargestFileKeepsItsUnknownLength(t *testing.T) {
	store, filesystem := newFilesystemRecord(t)
	service := teststorage.NewExplore(inventoryInUse{Store: store}, explore.Readers{Usages: heaviestUsage{}}, nil)

	summary, err := service.Summarize(t.Context(), filesystem.ID(), "", explore.UsageQuery{Largest: true})
	if err != nil || len(summary.Largest) != 3 {
		t.Fatalf("largest = %+v, %v; want the root and two files", summary.Largest, err)
	}

	five := int64(5)
	for at, want := range []struct {
		path      string
		size      *int64
		unsized   int64
		allocated int64
	}{
		{"unsized", nil, 1, 8192},
		{"sized", &five, 0, 4096},
	} {
		item := summary.Largest[at+1]
		got := item.Subtree
		size := got.KnownSize()
		if item.Path != want.path || got.Files != 1 || (size == nil) != (want.size == nil) || size != nil && *size != *want.size ||
			got.UnsizedFiles != want.unsized || got.AllocatedBytes == nil || *got.AllocatedBytes != want.allocated {
			t.Errorf("largest[%d] = %q %+v, want %q of 1 file, size known %t, %d unsized, %d bytes on disk",
				at+1, item.Path, got, want.path, want.size != nil, want.unsized, want.allocated)
		}
	}
}
