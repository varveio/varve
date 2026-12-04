// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package mounts

import (
	"context"
	"errors"
)

// Supported reports whether Read can read this platform's mount table.
const Supported = false

// Read reports errors.ErrUnsupported: only the Linux and macOS mount tables
// are read.
func Read(context.Context) ([]Entry, error) {
	return nil, errors.ErrUnsupported
}

// VisibleTops reports ErrNoLookup: only the Linux and macOS mount tables
// are read.
func VisibleTops(context.Context) ([]Top, error) {
	return nil, ErrNoLookup
}
