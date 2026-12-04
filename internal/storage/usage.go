// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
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

// StorageUsageSource computes a usage report from a Bucket's or a
// Filesystem's attached inventory. A resource with no inventory fails with
// INVENTORY_REQUIRED, never by reading another source.
type StorageUsageSource interface {
	BucketUsage(context.Context, BucketRecord, StorageUsageRequest) (usage.Result, usage.Run, error)
	FilesystemUsage(context.Context, FilesystemRecord, StorageUsageRequest) (usage.Result, usage.Run, error)
}

// bucketUsage reads a Bucket's usage report and how to price it: cost is nil for
// a provider whose list price is not estimated.
func (s *Service) bucketUsage(ctx context.Context, request StorageUsageRequest) (usage.Result, usage.Run, *storageCost, error) {
	bucket, err := s.entriesBucket(ctx, request.ID)
	if err != nil {
		return usage.Result{}, usage.Run{}, nil, err
	}

	cost, err := bucketStorageCost(bucket)
	if err != nil {
		return usage.Result{}, usage.Run{}, nil, apierr.Wrap(apierr.CodeUnavailable, "storage usage report could not read its rate card", nil, err)
	}
	if cost != nil {
		request.Usage.ClassMinimums = cost.prices.ClassMinimums()
	}

	result, run, err := s.usages.BucketUsage(ctx, bucket, request)

	return result, run, cost, err
}

func (s *Service) filesystemUsage(ctx context.Context, request StorageUsageRequest) (usage.Result, usage.Run, error) {
	filesystem, err := s.entriesFilesystem(ctx, request.ID)
	if err != nil {
		return usage.Result{}, usage.Run{}, err
	}

	return s.usages.FilesystemUsage(ctx, filesystem, request)
}

// usageInput is the engine request for a usage report of path, which
// validateEntriesPath admits: its scope as a key prefix, and the storage's
// registrations.
func (s *Service) usageInput(ctx context.Context, id extid.StorageID, path string) (usage.Request, error) {
	if s.usages == nil {
		return usage.Request{}, apierr.New(apierr.CodeUnavailable, "storage usage report producer is unavailable", nil)
	}
	input := usage.Request{Scope: path}
	if id.Type == extid.Filesystem {
		input.Scope, input.Components = directoryPrefix(path), true
	}

	registrations, err := s.repository.ListUsageRegistrations(ctx, id)
	if errors.Is(err, ErrStorageNotFound) {
		return usage.Request{}, mapStorageNotFound(id, err)
	}
	if err != nil {
		return usage.Request{}, err
	}
	input.Registrations = registrations

	return input, nil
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
