// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"os"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/usage"
)

type liveBucketReadSource interface {
	LiveBucketUsage(context.Context, BucketRecord, extid.StorageID, string, usage.Request, time.Duration) (usage.Result, LiveRead, error)
	LiveBucketPatterns(context.Context, BucketRecord, extid.StorageID, string, time.Duration) (pathsummary.Summary, LiveRead, error)
}

type liveReadSource interface {
	LiveUsage(context.Context, *os.File, extid.StorageID, string, usage.Request, time.Duration) (usage.Result, LiveRead, error)
	LivePatterns(context.Context, *os.File, FilesystemRecord, extid.StorageID, string, time.Duration) (pathsummary.Summary, LiveRead, error)
}

// LiveRead holds facts about a read that did not use an inventory in the record.
type LiveRead struct {
	Finished time.Time
	Stopped  bool
	Unread   int64
	Omitted  bool
	Kind     *EntryKind
	Entry    *EntryExact
	Issue    *EntryIssue

	// UnreadPlaces gives, by its path, the issue of each folder a live
	// walk could not read that can be a child row of its answer. It is nil
	// when there is none, and for a read that does not record places.
	UnreadPlaces map[string]EntryIssue

	// ObjectClass is the storage class returned by an exact Bucket lookup.
	ObjectClass string
}

func (s *Service) localFilesystem(ctx context.Context, id extid.StorageID) (FilesystemRecord, error) {
	if id.Type != extid.Filesystem {
		return FilesystemRecord{}, apierr.New(apierr.CodeInvalidRequest, "live usage and summary require a Filesystem", nil)
	}
	filesystem, err := s.entriesFilesystem(ctx, id)
	if err != nil {
		return FilesystemRecord{}, err
	}
	if err := requireLocalFilesystem(filesystem); err != nil {
		return FilesystemRecord{}, err
	}

	return filesystem, nil
}

// openLiveFilesystem keeps the directory open after its reachability
// check so the reader stays on the inspected disk.
func (s *Service) openLiveFilesystem(ctx context.Context, id extid.StorageID) (*os.File, FilesystemRecord, error) {
	filesystem, err := s.localFilesystem(ctx, id)
	if err != nil {
		return nil, FilesystemRecord{}, err
	}
	opener, ok := s.markers.(interface {
		OpenReadTop(context.Context, string) (*os.File, TopMarker, error)
	})
	if !ok {
		return nil, FilesystemRecord{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	var root *os.File
	err = s.checkLiveReachable(ctx, id, filesystem, func(ctx context.Context, directory string) (TopMarker, error) {
		opened, top, err := opener.OpenReadTop(ctx, directory)
		root = opened
		return top, err
	})
	if err == nil && !filesystem.LiveListing {
		err = LiveListingOff(id)
	}
	if err != nil {
		if root != nil {
			root.Close()
		}
		return nil, FilesystemRecord{}, err
	}

	return root, filesystem, nil
}

// LivePathPatterns describes a folder using a temporary listing of the disk.
func (s *Service) LivePathPatterns(ctx context.Context, id extid.StorageID, path string, budget time.Duration, anonymous bool) (pathsummary.Summary, LiveRead, error) {
	if err := validateEntriesPath(id, path); err != nil {
		return pathsummary.Summary{}, LiveRead{}, err
	}
	if id.Type == extid.Bucket {
		source, bucket, err := s.liveBucketReader(ctx, id, anonymous)
		if err != nil {
			return pathsummary.Summary{}, LiveRead{}, err
		}
		return source.LiveBucketPatterns(ctx, bucket, id, path, budget)
	}
	root, filesystem, err := s.openLiveFilesystem(ctx, id)
	if err != nil {
		return pathsummary.Summary{}, LiveRead{}, err
	}
	defer root.Close()

	source, ok := s.usages.(liveReadSource)
	if !ok {
		return pathsummary.Summary{}, LiveRead{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	return source.LivePatterns(ctx, root, filesystem, id, path, budget)
}

func (s *Service) liveBucketReader(ctx context.Context, id extid.StorageID, anonymous bool) (liveBucketReadSource, BucketRecord, error) {
	bucket, err := s.entriesBucket(ctx, id)
	if err != nil {
		return nil, bucket, err
	}
	if !bucket.LiveListing {
		return nil, bucket, LiveListingOff(id)
	}
	bucket.Anonymous = bucket.Anonymous || anonymous
	source, err := s.bucketWalkSource()
	return source, bucket, err
}

func (s *Service) bucketWalkSource() (liveBucketReadSource, error) {
	source, ok := s.usages.(liveBucketReadSource)
	if !ok {
		return nil, apierr.New(apierr.CodeUnavailable, "no live reader of a Bucket is available", nil)
	}
	return source, nil
}

// LiveProgress reports current counts to an in-process caller during a live read.
type LiveProgress struct {
	Phase          string
	Entries, Bytes int64
	APICalls       *int64
}

type liveProgressKey struct{}

// WithLiveProgress installs an optional in-process progress observer.
func WithLiveProgress(ctx context.Context, observe func(LiveProgress)) context.Context {
	return context.WithValue(ctx, liveProgressKey{}, observe)
}

// ReportLiveProgress publishes a progress update to a local observer, if any.
func ReportLiveProgress(ctx context.Context, progress LiveProgress) {
	if observe, ok := ctx.Value(liveProgressKey{}).(func(LiveProgress)); ok {
		observe(progress)
	}
}
