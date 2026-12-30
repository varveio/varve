// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// The empty folder left by a disk that is not mounted, and another bucket of
// the same name, read as a storage without a file. So no read that nobody
// confirmed takes the last files out of an inventory in use, nor any of them
// once the whole storage holds no file
// (api/v1/spec/api/createInventory.md#automatic-use-of-an-empty-listing).
// Everything written to an inventory in use passes inUseWithFiles:
// PrepareAutomaticUse for a listing put in use, and publishRead for a refresh
// of one path. Only updateStorage with its inventory_id confirms an empty
// listing.

// inUseWithFiles is the inventory that the storage id has in use when it lists
// a file, or when its files were not counted; found is false otherwise.
func (service *Refresher) inUseWithFiles(ctx context.Context, id extid.StorageID) (inUse InventoryInUse, found bool, err error) {
	inUse, found, err = service.repository.InventoryInUse(ctx, id)
	if err != nil || !found {
		return InventoryInUse{}, false, err
	}
	files := inUse.Totals.ObjectCount
	return inUse, files == nil || *files > 0, nil
}

// publishRead publishes read, or version, the version of the inventory in use
// it was written into, when that is not nil. It refuses with
// INVENTORY_NOT_USABLE (empty_listing), and writes nothing, a live read that
// found the storage without a file, and a version that lists none, while the
// inventory in use has files.
func (service *Refresher) publishRead(ctx context.Context, read PathRead, version *InventoryVersionUpdate) (PathRefreshResult, error) {
	if read.StorageEmpty || version != nil && version.Totals.ObjectCount != nil && *version.Totals.ObjectCount == 0 {
		inUse, found, err := service.inUseWithFiles(ctx, read.StorageID)
		if err != nil {
			return PathRefreshResult{}, err
		}
		if found {
			return PathRefreshResult{}, emptiesInventory(read, inUse.ID)
		}
	}

	if version != nil {
		return service.repository.PublishInventoryVersion(ctx, version.Read.StorageID, *version)
	}
	return service.repository.PublishPathRefresh(ctx, read.StorageID, read)
}

// emptiesInventory is the refusal of read, which found no file, for inUse, the
// inventory in use that has some.
func emptiesInventory(read PathRead, inUse extid.Payload) error {
	return apierr.New(codeInventoryNotUsable, "the refresh found no files, and the inventory in use has some, so nothing was written", map[string]any{
		"storage_id":   read.StorageID.String(),
		"inventory_id": extid.NewInventoryID(inUse).String(),
		"path":         read.Path,
		"reason":       UseRefusedEmptyListing,
	})
}

// The most entries FoundStorageEmpty reads of a storage. A Bucket's first
// entry decides, as each further request costs money. A Filesystem can hold
// folders alone.
const (
	emptyLookBucket     = 1
	emptyLookFilesystem = 1000
)

// FoundStorageEmpty reports whether results, a live read's of the path named
// and those under it, hold no file and the whole storage, a Bucket or a
// Filesystem by kind, holds none either, by one more read of it with observer
// from its top. That read ends at its first entries, or after within when it is
// above zero, and then says nothing. Nor does one of a Bucket whose credentials
// may not list it whole.
func FoundStorageEmpty(ctx context.Context, kind extid.Type, observer observation.MultiSource, results []observation.TargetResult, within time.Duration) (bool, error) {
	if len(results) == 0 || !holdsNoFile(results[0]) {
		return false, nil
	}

	limits := observation.Limits{MaxEntries: emptyLookBucket, MaxDuration: max(within, 0)}
	if kind == extid.Filesystem {
		limits.MaxEntries = emptyLookFilesystem
	}
	whole, err := observation.ObserveMany(ctx, observer, observation.Target{}, []string{""}, limits)
	if err == nil {
		return holdsNoFile(whole[0]), nil
	}
	var failure *apierr.Error
	var unreachable *BucketUnreachableError
	if errors.As(err, &failure) && failure.Code() == apierr.CodeNoMeaningfulResult ||
		errors.As(err, &unreachable) && unreachable.Reason == "access_denied" {
		return false, nil
	}
	return false, err
}

// holdsNoFile reports whether result was read in full and holds no file: there
// is nothing at its path, or a folder or prefix without one.
func holdsNoFile(result observation.TargetResult) bool {
	found := result.Result
	if !result.Meaningful || found.Coverage != observation.CoverageFull {
		return false
	}
	switch found.Kind {
	case observation.KindAbsent:
		return true
	case observation.KindDirectory, observation.KindPrefix:
		return found.Stats != nil && found.Stats.Count == 0
	}
	return false
}
