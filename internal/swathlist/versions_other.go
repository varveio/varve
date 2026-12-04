// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package swathlist

import (
	"context"
	"errors"
	"os"
)

// errNoVersions: swath's refresh writes versions of a listing on Linux,
// macOS and Windows only.
var errNoVersions = errors.New("an inventory takes versions on Linux, macOS and Windows only")

// LockVersions refuses here, where swath's refresh writes no version.
func LockVersions(string) (*Lock, error) {
	return nil, errNoVersions
}

// pruneVersions removes nothing here, where swath's refresh writes no
// version.
func pruneVersions(context.Context, *os.Root, InventoryFiles) (*Lock, error) {
	return nil, nil
}
