// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// tagValue is the value a tag write sets.
func tagValue(value string) *string {
	return &value
}

// locatedDisk is an aliasDisk whose tops are where locate places them, so
// that the v1 add finds the top it looked up.
type locatedDisk struct {
	*aliasDisk
	locate func(context.Context, string) (mounts.Location, error)
}

func (disk locatedDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	top, err := disk.aliasDisk.ReadTop(ctx, directory)
	if err != nil {
		return top, err
	}
	location, err := disk.locate(ctx, directory)
	if err != nil {
		return top, err
	}
	top.Location = location

	return top, nil
}

// mountedMachine is a machine with the mount table locate and a marker disk
// with no marker whose tops agree with it.
func mountedMachine(locate func(context.Context, string) (mounts.Location, error)) storage.Machine {
	return storage.Machine{
		Locate:  locate,
		Markers: locatedDisk{aliasDisk: &aliasDisk{}, locate: locate},
	}
}
