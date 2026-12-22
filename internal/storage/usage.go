// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// Registration is usage report.Registration, one registered path with its direct
// meaning, as the repository reports it.
type Registration = usage.Registration

// UsageTimeout bounds one usage report read; an exhausted limit fails the
// whole read rather than returning a partial summary.
const UsageTimeout = 2 * time.Minute

// StorageUsageRequest is one summary read of a resource's attached
// inventory.
type StorageUsageRequest struct {
	ID    extid.StorageID
	Usage usage.Request

	// Handle, when set, is the inventory handle the usage report reads, in
	// place of the one the reader would look up, so that the caller's
	// handle and the figures are of one inventory.
	Handle *InventoryHandleRecord
}

// StorageUsageSource is what a service reads usage reports and patterns
// through (Readers.Usages): from a storage's inventory, and, as a
// LiveReader, from what the storage holds now.
type StorageUsageSource interface {
	PatternReader
	LiveReader

	// BucketUsage and FilesystemUsage compute a usage report from a
	// Bucket's or a Filesystem's attached inventory. A resource with no
	// inventory fails with INVENTORY_REQUIRED, never by reading another
	// source.
	BucketUsage(ctx context.Context, bucket BucketRecord, request StorageUsageRequest) (usage.Result, usage.Run, error)
	FilesystemUsage(ctx context.Context, filesystem FilesystemRecord, request StorageUsageRequest) (usage.Result, usage.Run, error)

	// MachineUsage combines the inventories of mounts into the usage
	// report of a machine path. A source with no usable inventory among
	// them refuses with ErrNoUsableInventory.
	MachineUsage(ctx context.Context, mounts []UsageMount, request usage.Request, panelPath func(string) string) (MachineUsageRead, error)

	// InventoryBucketObject looks up one exact key in a Bucket's
	// inventory (InventoryObject).
	InventoryBucketObject(ctx context.Context, id extid.StorageID, bucket BucketRecord, key string, handle InventoryHandleRecord) (InventoryObject, error)

	// UsageLimits are the bounds of the usage reports the source reads:
	// a read-only server's, or else UsageReadLimit and UsageFolderLimit.
	UsageLimits() UsageLimits
}

func (s *Service) filesystemUsage(ctx context.Context, request StorageUsageRequest) (usage.Result, usage.Run, error) {
	filesystem, err := s.entriesFilesystem(ctx, request.ID)
	if err != nil {
		return usage.Result{}, usage.Run{}, err
	}

	return s.usages.FilesystemUsage(ctx, filesystem, request)
}

// usageInput is the engine request for a usage report of path, which
// validateEntriesPath admits, with its scope as a key prefix.
func (s *Service) usageInput(id extid.StorageID, path string) (usage.Request, error) {
	if s.usages == nil {
		return usage.Request{}, apierr.New(apierr.CodeUnavailable, "storage usage report producer is unavailable", nil)
	}
	input := usage.Request{Scope: path}
	if id.Type == extid.Filesystem {
		input.Scope, input.Components = directoryPrefix(path), true
	}

	return input, nil
}

// usageRegistrations are the storage's manual registrations that a usage
// report of path counts by: every one when all is set, and otherwise those
// whose bytes begin with path, which hold every one at or under it. A
// report counts by the manual registrations alone, whether it is answered
// from stored totals (manualRegistrations) or by reading the listing: an
// automatic registration's objects are those of the nearest chosen one
// above it.
func (s *Service) usageRegistrations(ctx context.Context, id extid.StorageID, path string, all bool) ([]Registration, error) {
	prefix := path
	if all {
		prefix = ""
	}
	registrations, err := s.repository.ListUsageRegistrations(ctx, id, prefix)
	if errors.Is(err, ErrStorageNotFound) {
		return nil, mapStorageNotFound(id, err)
	}
	if err != nil {
		return nil, err
	}

	return slices.DeleteFunc(registrations, func(registration Registration) bool { return registration.Automatic }), nil
}

// directoryPrefix is the key prefix of the entries under a Filesystem
// directory: "" for the root, "a/b/" for "a/b".
func directoryPrefix(path string) string {
	if path == "" {
		return ""
	}

	return path + "/"
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}
