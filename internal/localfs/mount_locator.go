// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"os"
	"sync"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// mountLocator is how this process finds the mount a directory is on.
var mountLocator = struct {
	sync.Mutex
	locate storage.MountLocator
	// replaced is true while a caller's locate stands in for the lookup.
	replaced bool
}{locate: locateMount}

// locateMount finds where directory is. It opens the directory one
// component at a time without following a symlink, so an ancestor replaced
// by a symlink fails, and every check is made on the directory it reached.
func locateMount(ctx context.Context, directory string) (mounts.Location, error) {
	opened, err := OpenDirectory(ctx, directory)
	if err != nil {
		return mounts.Location{}, err
	}
	defer opened.Close()

	return mounts.Locate(ctx, opened, directory)
}

// UseMountLocator makes this process find the mount a directory is on with
// locate, and returns the function that restores the previous one. It is
// for a caller that answers that question itself, such as a test that adds
// Filesystems at temporary folders, which are never the top of a mount.
func UseMountLocator(locate storage.MountLocator) (restore func()) {
	mountLocator.Lock()
	defer mountLocator.Unlock()

	previous, previouslyReplaced := mountLocator.locate, mountLocator.replaced
	mountLocator.locate, mountLocator.replaced = locate, true
	return func() {
		mountLocator.Lock()
		defer mountLocator.Unlock()
		mountLocator.locate, mountLocator.replaced = previous, previouslyReplaced
	}
}

// CurrentMountLocator is how this process finds the mount of a directory
// by its path.
func CurrentMountLocator() storage.MountLocator {
	mountLocator.Lock()
	defer mountLocator.Unlock()

	return mountLocator.locate
}

// OpenedMountLocator is how this process finds the mount of a directory
// already opened: mounts.Locate on that opened directory, or the locator
// UseMountLocator set, which answers by path.
func OpenedMountLocator() OpenedLocator {
	mountLocator.Lock()
	defer mountLocator.Unlock()

	if !mountLocator.replaced {
		return mounts.Locate
	}
	locate := mountLocator.locate
	return func(ctx context.Context, _ *os.File, directory string) (mounts.Location, error) {
		return locate(ctx, directory)
	}
}

// mountTops is how this process reads the mount points a path lookup
// reaches.
var mountTops = struct {
	sync.Mutex
	read storage.MountTops
}{read: mounts.VisibleTops}

// CurrentMountTops is how this process reads its mount tops.
func CurrentMountTops() storage.MountTops {
	mountTops.Lock()
	defer mountTops.Unlock()

	return mountTops.read
}
