// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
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
	LivePatterns(ctx context.Context, root *os.File, filesystem storage.FilesystemRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, LiveRead, error)

	// LiveBucketUsage lists a Bucket's prefix, the root or a path ending
	// in "/"; of any other path it looks up that one key, with no budget,
	// and answers no totals, its facts what the lookup found (LiveRead's
	// Kind and Entry, nil where no object has the key).
	// LiveBucketPatterns lists the prefix path.
	LiveBucketUsage(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, path string, input usage.Request, budget time.Duration) (usage.Result, LiveRead, error)
	LiveBucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, path string, budget time.Duration) (pathshape.Summary, LiveRead, error)

	// CheckBucket asks a Bucket's provider for one name, for a few seconds
	// at most, and says whether it answered.
	CheckBucket(ctx context.Context, bucket storage.BucketRecord) (storage.BucketCheck, error)
}

// LiveRead holds facts about a read that did not use an inventory in the record.
type LiveRead struct {
	Finished time.Time
	Stopped  bool
	Unread   int64
	Omitted  bool
	Kind     *EntryKind
	Entry    *EntryExact
	Issue    *storage.EntryIssue

	// UnreadPlaces gives, by its path, the issue of each folder a live
	// walk could not read that can be a child row of its answer. It is nil
	// when there is none, and for a read that does not record places.
	UnreadPlaces map[string]storage.EntryIssue

	// HierarchicalNamespace is what an Azure container's storage account told
	// the walk of its namespace, and nil when it did not.
	HierarchicalNamespace *bool

	// ObjectClass is the storage class returned by an exact Bucket lookup.
	ObjectClass string
}

func (s *Service) localFilesystem(ctx context.Context, id extid.StorageID) (storage.FilesystemRecord, error) {
	if id.Type != extid.Filesystem {
		return storage.FilesystemRecord{}, apierr.New(apierr.CodeInvalidRequest, "live usage and patterns require a Filesystem", nil)
	}
	filesystem, err := s.entriesFilesystem(ctx, id)
	if err != nil {
		return storage.FilesystemRecord{}, err
	}
	if err := requireLocalFilesystem(filesystem); err != nil {
		return storage.FilesystemRecord{}, err
	}

	return filesystem, nil
}

// openLiveFilesystem keeps the directory open after its reachability
// check so the reader stays on the inspected disk. A Filesystem whose live
// listing is off is refused before its disk is opened
// (api/v1/spec/api/schemas/Storage.md#live_listing).
func (s *Service) openLiveFilesystem(ctx context.Context, id extid.StorageID) (*os.File, storage.FilesystemRecord, error) {
	filesystem, err := s.localFilesystem(ctx, id)
	if err != nil {
		return nil, storage.FilesystemRecord{}, err
	}
	if s.roots == nil {
		return nil, storage.FilesystemRecord{}, apierr.New(apierr.CodeUnavailable, "no live reader of a Filesystem is available", nil)
	}

	if !filesystem.LiveListing {
		return nil, storage.FilesystemRecord{}, storage.LiveListingOff(id)
	}

	var root *os.File
	err = s.checkLiveReachable(ctx, id, filesystem, func(ctx context.Context, directory string) (storage.TopMarker, error) {
		opened, top, err := s.roots.OpenReadTop(ctx, directory)
		root = opened
		return top, err
	})
	if err != nil {
		if root != nil {
			root.Close()
		}
		return nil, storage.FilesystemRecord{}, err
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

	summary, facts, err := s.usages.LivePatterns(ctx, root, filesystem, id, path, budget)
	return summary, facts, liveFolderError(path, err)
}

// liveFolderError names path in a live reader's refusal that gives a reason
// for it, as listEntries does (entryPathError).
func liveFolderError(path string, err error) error {
	var failure *apierr.Error
	if errors.As(err, &failure) && failure.Code() == apierr.CodeInvalidPath && failure.Details()["reason"] != nil {
		return entryPathError(path, err)
	}
	return err
}

// CheckBucket says whether bucket, which the record need not hold, can be read.
func (s *Service) CheckBucket(ctx context.Context, bucket storage.BucketRecord) (storage.BucketCheck, error) {
	source, err := s.bucketWalkSource()
	if err != nil {
		return storage.BucketCheck{}, err
	}
	return source.CheckBucket(ctx, bucket)
}

// CheckRecordedBucket is CheckBucket of the Bucket id, refused where a live
// read of it is.
func (s *Service) CheckRecordedBucket(ctx context.Context, id extid.StorageID) (storage.BucketRecord, storage.BucketCheck, error) {
	source, bucket, err := s.liveBucketReader(ctx, id, false)
	if err != nil {
		return bucket, storage.BucketCheck{}, err
	}
	check, err := source.CheckBucket(ctx, bucket)
	return bucket, check, err
}

func (s *Service) liveBucketReader(ctx context.Context, id extid.StorageID, anonymous bool) (LiveReader, storage.BucketRecord, error) {
	bucket, err := s.entriesBucket(ctx, id)
	if err != nil {
		return nil, bucket, err
	}
	if err := s.checkLiveBucket(id, bucket); err != nil {
		return nil, bucket, err
	}
	bucket.Anonymous = bucket.Anonymous || anonymous
	source, err := s.bucketWalkSource()
	return source, bucket, err
}

// checkLiveBucket refuses a live read of bucket, the Bucket id, that the
// server may not make, in the order of *Live or the inventory*
// (api/v1/spec/api/schemas/Storage.md#live_listing): one that only its
// clients read, and one with live listing off.
func (s *Service) checkLiveBucket(id extid.StorageID, bucket storage.BucketRecord) error {
	if err := s.placement().CheckServerRead(bucket); err != nil {
		return err
	}
	if !bucket.LiveListing {
		return storage.LiveListingOff(id)
	}
	return nil
}

func (s *Service) bucketWalkSource() (LiveReader, error) {
	if s.usages == nil {
		return nil, apierr.New(apierr.CodeUnavailable, "no live reader of a Bucket is available", nil)
	}
	return s.usages, nil
}
