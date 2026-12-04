// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
)

type layoutSource interface {
	BucketLayouts(context.Context, BucketRecord, extid.StorageID, InventoryHandleRecord, string, int64) (pathsummary.Summary, error)
}

type filesystemLayoutSource interface {
	FilesystemLayouts(context.Context, FilesystemRecord, extid.StorageID, InventoryHandleRecord, string, int64) (pathsummary.Summary, int64, bool, error)
}

// SupportsFilePatternSummary reports whether the inventory reader supplies Bucket layouts.
func (s *Service) SupportsFilePatternSummary() bool {
	_, ok := s.usages.(layoutSource)
	return ok
}

// PathLayouts computes layouts and returns the inventory record whose
// listing supplied them. The layout source refuses a listing that cannot be
// read as recorded, such as one whose manifest changed since it was
// attached, with INVALID_REQUEST; getFilePatterns answers that with
// INVENTORY_NOT_USABLE and the reason unreadable. Every other failure of
// the source keeps its identity. When ctx is done (canceled or past its
// deadline), ctx.Err() takes precedence over any failure of the source, a
// refusal included.
func (s *Service) PathLayouts(ctx context.Context, id extid.StorageID, path string) (pathsummary.Summary, InventoryRecord, error) {
	var empty pathsummary.Summary
	var inventory InventoryRecord
	var filesystem FilesystemRecord
	var bucket BucketRecord
	var err error
	if id.Type == extid.Filesystem {
		filesystem, err = s.entriesFilesystem(ctx, id)
	} else {
		bucket, err = s.entriesBucket(ctx, id)
	}
	if err != nil {
		return empty, inventory, err
	}

	if err := validateEntriesPath(id, path); err != nil {
		return empty, inventory, err
	}
	handle, err := s.inventoryHandle(ctx, id)
	if err != nil {
		return empty, inventory, err
	}
	if handle == nil {
		return empty, inventory, InventoryRequired(id.Owner(), ReasonNoInventory, "no inventory is in use for this storage")
	}

	reader, ok := s.repository.(usageInventoryRecordReader)
	if !ok || handle.InventoryID == nil {
		return empty, inventory, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
	}
	inventory, err = reader.GetInventoryRecord(ctx, *handle.InventoryID)
	if err != nil {
		return empty, inventory, err
	}
	recorded, err := s.recordedFiles(ctx, id, *handle, inventory, path)
	if err != nil {
		return empty, inventory, err
	}
	var result pathsummary.Summary
	if id.Type == extid.Filesystem {
		source, available := s.usages.(filesystemLayoutSource)
		if !available {
			return empty, inventory, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		var unread int64
		var omitted bool
		result, unread, omitted, err = source.FilesystemLayouts(ctx, filesystem, id, *handle, path, recorded)
		if err == nil && inventory.Result != nil && (unread > 0 || omitted) {
			facts := *inventory.Result
			if omitted {
				facts.UnreadEntriesOnly = nil
			} else if facts.Coverage == InventoryCoverageFull {
				facts.UnreadEntriesOnly = &unread
			}
			facts.Coverage = InventoryCoverageTruncated
			inventory.Result = &facts
		}
	} else {
		source, available := s.usages.(layoutSource)
		if !available {
			return empty, inventory, apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		result, err = source.BucketLayouts(ctx, bucket, id, *handle, path, recorded)
	}
	if err != nil {
		// The context's end, a *pathsummary.Stopped among them, is itself;
		// a failure of the read is not, though the context ended as it
		// returned.
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return empty, inventory, err
		}
		var refusal *apierr.Error
		if errors.As(err, &refusal) && refusal.Code() == apierr.CodeInvalidRequest {
			return empty, inventory, inventoryNotUsable(id, inventory.ID)
		}
		return empty, inventory, err
	}
	return result, inventory, nil
}

// recordedFiles is the files the record counts under path in the listing
// handle names, at its version, without reading it: the inventory's own
// count at the root of its listing (the storage's root, or the prefix of a
// listing of one prefix), or the observation of a registered path read from
// that version or written into it. It is 0 where the record holds no such
// count.
func (s *Service) recordedFiles(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord, inventory InventoryRecord, path string) (int64, error) {
	if handle.InventoryID == nil || CheckInventoryScope(id, handle, path) != nil {
		return 0, nil
	}
	version := InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}
	if path == handle.ScopePrefix {
		result := inventory.Result
		if result != nil && result.FileCount != nil && result.ManifestSHA256 == version.ManifestSHA256 {
			return *result.FileCount, nil
		}
		return 0, nil
	}

	row, err := s.repository.GetRegisteredPath(ctx, id.Owner(), path)
	if errors.Is(err, ErrPathRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	observed := row.Observation
	if observed == nil || observed.Stats == nil {
		return 0, nil
	}
	read := observed.Source == ObservationSourceInventory && observed.InventoryID != nil &&
		InventoryVersion{InventoryID: *observed.InventoryID, ManifestSHA256: observed.Run} == version
	if read || observed.WrittenInto != nil && *observed.WrittenInto == version {
		return observed.Stats.Count, nil
	}
	return 0, nil
}
