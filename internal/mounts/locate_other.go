// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package mounts

import (
	"context"
	"os"
)

// Locate reports ErrNoLookup: only Linux, macOS and Windows mounts are
// looked up.
func Locate(context.Context, *os.File, string) (Location, error) {
	return Location{}, ErrNoLookup
}
