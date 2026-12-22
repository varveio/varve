// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"os"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// LiveReader reads what a storage holds now, without an inventory and
// without writing to the record. A budget above zero bounds the listing
// alone: a listing it stops ends the read with what was listed by then
// (LiveRead.Stopped), whose totals or patterns are made after it.
type LiveReader interface {
	// LiveUsage and LivePatterns read a Filesystem's path below root, a
	// directory held open since its marker was checked.
	LiveUsage(ctx context.Context, root *os.File, id extid.StorageID, path string, input usage.Request, budget time.Duration) (usage.Result, LiveRead, error)
	LivePatterns(ctx context.Context, root *os.File, filesystem FilesystemRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, LiveRead, error)

	// LiveBucketUsage lists a Bucket's prefix, the root or a path ending
	// in "/"; of any other path it looks up that one key, with no budget,
	// and answers no totals, its facts what the lookup found (LiveRead's
	// Kind and Entry, nil where no object has the key).
	// LiveBucketPatterns lists the prefix path.
	LiveBucketUsage(ctx context.Context, bucket BucketRecord, id extid.StorageID, path string, input usage.Request, budget time.Duration) (usage.Result, LiveRead, error)
	LiveBucketPatterns(ctx context.Context, bucket BucketRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, LiveRead, error)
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
	if s.markers == nil {
		return nil, FilesystemRecord{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	var root *os.File
	err = s.checkLiveReachable(ctx, id, filesystem, func(ctx context.Context, directory string) (TopMarker, error) {
		opened, top, err := s.markers.OpenReadTop(ctx, directory)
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
func (s *Service) LivePathPatterns(ctx context.Context, id extid.StorageID, path string, budget time.Duration, anonymous bool) (pathshape.Summary, LiveRead, error) {
	if err := validateEntriesPath(id, path); err != nil {
		return pathshape.Summary{}, LiveRead{}, err
	}
	if id.Type == extid.Bucket {
		source, bucket, err := s.liveBucketReader(ctx, id, anonymous)
		if err != nil {
			return pathshape.Summary{}, LiveRead{}, err
		}
		return source.LiveBucketPatterns(ctx, bucket, id, path, budget)
	}
	root, filesystem, err := s.openLiveFilesystem(ctx, id)
	if err != nil {
		return pathshape.Summary{}, LiveRead{}, err
	}
	defer root.Close()

	if s.usages == nil {
		return pathshape.Summary{}, LiveRead{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	return s.usages.LivePatterns(ctx, root, filesystem, id, path, budget)
}

func (s *Service) liveBucketReader(ctx context.Context, id extid.StorageID, anonymous bool) (LiveReader, BucketRecord, error) {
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

func (s *Service) bucketWalkSource() (LiveReader, error) {
	if s.usages == nil {
		return nil, apierr.New(apierr.CodeUnavailable, "no live reader of a Bucket is available", nil)
	}
	return s.usages, nil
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
