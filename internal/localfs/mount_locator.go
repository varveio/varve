// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"os"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// LocateMount finds where directory is. It opens the directory one
// component at a time without following a symlink, so an ancestor replaced
// by a symlink fails, and every check is made on the directory it reached.
func LocateMount(ctx context.Context, directory string) (mounts.Location, error) {
	opened, err := OpenDirectory(ctx, directory)
	if err != nil {
		return mounts.Location{}, err
	}
	defer opened.Close()

	return mounts.Locate(ctx, opened, directory)
}

// PathMountLocator adapts a path-based MountLocator to an OpenedLocator.
// When locate is nil, it returns mounts.Locate, which inspects the opened
// directory directly.
func PathMountLocator(locate storage.MountLocator) OpenedLocator {
	if locate == nil {
		return mounts.Locate
	}
	return func(ctx context.Context, _ *os.File, directory string) (mounts.Location, error) {
		return locate(ctx, directory)
	}
}
