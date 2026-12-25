// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/teststorage"
)

// TestAddFilesystemMachineValidation checks the domain rules owned by
// storage.Service.AddFilesystem when filesystem.machine_id or
// filesystem.boot_volume_group is supplied: unknown machine before member
// refusals, refresh/mount_only:false/write_marker refused in order for another
// machine, and boot_volume_group refused for the record's own machine.
func TestAddFilesystemMachineValidation(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	own, err := service.UpdateRecordMachine(ctx, storage.MachineUpdate{Slug: new("devbox")})
	if err != nil {
		t.Fatal(err)
	}
	sandbox, _, err := service.AddMachine(ctx, storage.NewMachine{Slug: "sandbox"})
	if err != nil {
		t.Fatal(err)
	}
	missing := extid.Payload{0x99, 0x01}
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}

	for _, test := range []struct {
		name     string
		request  storage.NewFilesystem
		notFound bool
		field    string
	}{
		{
			name:     "unknown machine before member checks",
			request:  storage.NewFilesystem{Folder: "relative", Machine: &missing, RefreshStated: true, WriteMarker: true},
			notFound: true,
		},
		{
			name:    "refresh on another machine",
			request: storage.NewFilesystem{Folder: "/workspace", Machine: &sandbox.ID, RefreshStated: true, MountOnlyFalse: true, WriteMarker: true},
			field:   "refresh",
		},
		{
			name:    "mount_only false on another machine",
			request: storage.NewFilesystem{Folder: "/workspace", Machine: &sandbox.ID, MountOnlyFalse: true, WriteMarker: true},
			field:   "filesystem.mount_only",
		},
		{
			name:    "write_marker true on another machine",
			request: storage.NewFilesystem{Folder: "/workspace", Machine: &sandbox.ID, WriteMarker: true},
			field:   "filesystem.write_marker",
		},
		{
			name:    "boot_volume_group without machine",
			request: storage.NewFilesystem{Folder: "/", BootVolumeGroup: group},
			field:   "filesystem.boot_volume_group",
		},
		{
			name:    "boot_volume_group on own machine",
			request: storage.NewFilesystem{Folder: "/", Machine: &own.ID, BootVolumeGroup: group},
			field:   "filesystem.boot_volume_group",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.AddFilesystem(ctx, test.request)
			if test.notFound {
				if !errors.Is(err, storage.ErrMachineNotFound) {
					t.Fatalf("AddFilesystem = %v, want ErrMachineNotFound", err)
				}
				return
			}
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidRequest || refused.Details()["field"] != test.field {
				t.Fatalf("AddFilesystem = %v, want INVALID_REQUEST for field %q", err, test.field)
			}
		})
	}
}
