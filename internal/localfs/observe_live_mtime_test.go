// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package localfs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
)

var (
	// newestAt is a directory's newest file's time, its last three digits
	// below the microsecond.
	newestAt = time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)
	// newestTimes is the directory's files, each time an offset from
	// newestAt: the newest, two files of its microsecond and an older one.
	newestTimes = map[string]time.Duration{
		"clock/a":     -689,
		"clock/s":     0,
		"clock/z":     -500,
		"clock/early": -time.Second,
	}
)

// TestObserveManyKeepsADirectorysNewestTimeToTheNanosecond refreshes a
// directory, as the addressed path and below the root, whose newest file
// shares its microsecond with two others: each path's newest time is that
// file's own, to the nanosecond.
func TestObserveManyKeepsADirectorysNewestTimeToTheNanosecond(t *testing.T) {
	root := newestTree(t)

	for _, target := range []string{"", "clock"} {
		paths := []string{target}
		if target == "" {
			paths = append(paths, "clock")
		}
		for _, result := range observeMany(t, root, target, paths, observation.Limits{}) {
			stats := result.Result.Stats
			if stats == nil || stats.ModifiedAt == nil || !stats.ModifiedAt.Equal(newestAt) {
				t.Fatalf("target %q, path %q: stats = %#v, want newest %v", target, result.Path, stats, newestAt)
			}
		}
	}
}

// newestTree is a root holding newestTimes, skipping the test where the
// filesystem keeps no nanoseconds.
func newestTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "clock"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, offset := range newestTimes {
		file := filepath.Join(root, name)
		modified := newestAt.Add(offset)
		writeFile(t, file, []byte("s"))
		if err := os.Chtimes(file, modified, modified); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(file)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(modified) {
			t.Skipf("filesystem keeps %v of %v", info.ModTime(), modified)
		}
	}

	return root
}
