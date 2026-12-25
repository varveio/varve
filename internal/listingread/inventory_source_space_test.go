// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"
	"time"

	"github.com/varveio/swath/reader"
)

// TestFilesystemSpaceIsPlausible reads a listing's measurement of its
// filesystem's space: one taken after now and its allowance is no
// measurement. Free space over a total that is a quota is one.
func TestFilesystemSpaceIsPlausible(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	space := func(total, free, available int64, measured time.Time) reader.Metadata {
		return reader.Metadata{Filesystem: &reader.FilesystemSpace{TotalBytes: &total, FreeBytes: &free, AvailableBytes: &available, MeasuredAt: &measured}}
	}
	for _, test := range []struct {
		name     string
		metadata reader.Metadata
		recorded bool
	}{
		{"plausible", space(100, 50, 40, now), true},
		{"within the allowance", space(100, 50, 40, now.Add(4*time.Minute)), true},
		{"free over a quota", space(100, 101, 40, now), true},
		{"measured later", space(100, 50, 40, now.Add(6*time.Minute)), false},
	} {
		if got := filesystemSpace(test.metadata, now); (got != nil) != test.recorded {
			t.Errorf("%s: filesystemSpace = %+v, want recorded %t", test.name, got, test.recorded)
		}
	}
}
