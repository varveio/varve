// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package swathlist

import (
	"context"
	"os"

	"github.com/varveio/varve/internal/localfs"
)

// LockVersions refuses here, where swath's refresh writes no version.
func LockVersions(context.Context, string) (*Lock, error) {
	return nil, ErrNoVersions
}

// LockVersionsIn refuses here, where swath's refresh writes no version.
func LockVersionsIn(context.Context, *localfs.Folder, string) (*Lock, error) {
	return nil, ErrNoVersions
}

// pruneVersions removes nothing here, where swath's refresh writes no
// version.
func pruneVersions(context.Context, *os.Root, *os.Root, InventoryFiles, cleanupOps) (*Lock, error) {
	return nil, nil
}

// lockOwner takes nothing here, where swath's refresh writes no version.
func lockOwner(*os.Root, InventoryFiles, func(int)) (*Lock, error) {
	return nil, nil
}
