// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package localfs

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"golang.org/x/sys/unix"
)

func TestObserveManyStopsAtANestedMountWhenPermitted(t *testing.T) {
	root := t.TempDir()
	mountPoint := filepath.Join(root, "mount")
	mustMkdir(t, mountPoint)
	if err := unix.Mount("tmpfs", mountPoint, "tmpfs", 0, "size=1m"); err != nil {
		t.Skipf("test host cannot create a nested mount: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(mountPoint, 0); err != nil {
			t.Errorf("unmount nested fixture: %v", err)
		}
	})
	writeFile(t, filepath.Join(mountPoint, "1"), []byte("not reached"))

	results := observeMany(t, root, "", []string{"", "mount", "mount/1"}, observation.Limits{})

	// The mount point is listed and not entered: the root and the mount
	// point's own path each count its own blocks, never what it holds, and
	// the mount, a nested mount, is no shortfall.
	assertStats(t, results[0], 0, onDisk(t, root, mountPoint), observation.CoverageFull)
	assertStats(t, results[1], 0, onDisk(t, mountPoint), observation.CoverageFull)
	if results[0].Result.Exclusions.NestedMount != 1 || results[1].Result.Exclusions.NestedMount != 1 || results[2].Meaningful {
		t.Fatalf("results = %#v", results)
	}
	addressed := observeMany(t, root, "mount", []string{"mount"}, observation.Limits{})
	assertStats(t, addressed[0], 0, onDisk(t, mountPoint), observation.CoverageFull)
	if addressed[0].Result.Exclusions.NestedMount != 1 {
		t.Fatalf("addressed mount = %#v", addressed[0])
	}
}

func TestObserveManyStopsAtTheHostsDevShmMount(t *testing.T) {
	var dev, shm unix.Stat_t
	if unix.Lstat("/dev", &dev) != nil || unix.Lstat("/dev/shm", &shm) != nil || dev.Dev == shm.Dev {
		t.Skip("the host has no /dev/shm mount below /dev")
	}

	results := observeMany(t, "/dev", "", []string{"", "shm", "shm/below"}, observation.Limits{})

	// The walk hands each mount on as a place it did not enter before its
	// entry: the mount is counted once, as a nested mount, and is no place
	// the walk could not read.
	if exclusions := results[0].Result.Exclusions; exclusions.NestedMount < 1 || exclusions.IOError != 0 || exclusions.PermissionDenied != 0 {
		t.Fatalf("/dev = %#v", results[0])
	}
	assertStats(t, results[1], 0, onDisk(t, "/dev/shm"), observation.CoverageFull)
	if results[1].Result.Exclusions != (observation.Exclusions{NestedMount: 1}) || results[2].Meaningful {
		t.Fatalf("results = %#v", results)
	}
}
