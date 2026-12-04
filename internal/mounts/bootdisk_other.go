// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !darwin

package mounts

import "context"

// ThisBootDisk reads the boot disk of the machine this process runs on.
// Only macOS splits it into a sealed system and a Data volume.
type ThisBootDisk struct{}

// DataVolume returns none: no boot disk here has a Data volume.
func (ThisBootDisk) DataVolume(context.Context) (DataVolume, error) {
	return DataVolume{}, nil
}

// Firmlinks returns none.
func (ThisBootDisk) Firmlinks(context.Context, DataVolume) ([]Firmlink, error) {
	return nil, nil
}
