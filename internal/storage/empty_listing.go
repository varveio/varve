// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

// The empty folder left by a disk that is not mounted, and another bucket of
// the same name, read as a storage without a file. So no read that nobody
// confirmed takes the last files out of an inventory in use, nor any of them
// once the whole storage holds no file
// (api/v1/spec/api/createInventory.md#automatic-use-of-an-empty-listing).
// A file in a folder that systems keep at the top of a disk is none of the
// user's, on the disk and in a listing alike (FileLooker).
// Everything written to an inventory in use passes inUseWithFiles:
// PrepareAutomaticUse for a listing put in use, and publishRead for a refresh
// of one path. Only updateStorage with its inventory_id confirms an empty
// listing.

// inUseWithFiles is the inventory that the storage id has in use when it lists
// a file, or when its files were not counted; found is false otherwise. A
// listing that cannot be read is taken to list one.
func (service *Refresher) inUseWithFiles(ctx context.Context, id extid.StorageID) (inUse InventoryInUse, found bool, err error) {
	inUse, found, err = service.repository.InventoryInUse(ctx, id)
	if err != nil || !found {
		return InventoryInUse{}, false, err
	}
	if files := inUse.Totals.ObjectCount; files != nil && *files == 0 {
		return inUse, false, nil
	}
	if inUse.Handle == nil {
		return inUse, true, nil
	}
	lists, err := service.listsFile(ctx, id, *inUse.Handle)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return InventoryInUse{}, false, ctxErr
	}
	return inUse, lists || err != nil, nil
}

// listsFile reports whether the listing handle names, of the storage id and with
// a file_count that is not 0, lists a file of the user's. It reads a listing of a
// whole Filesystem alone: no other holds files that are not.
func (service *Refresher) listsFile(ctx context.Context, id extid.StorageID, handle InventoryHandleRecord) (bool, error) {
	if id.Type != extid.Filesystem || handle.ScopePrefix != "" {
		return true, nil
	}
	observer, err := service.openInventory(ctx, id, handle)
	if err != nil {
		return false, err
	}
	defer closeObserver(observer)
	looker, ok := observer.(FileLooker)
	if !ok {
		return false, errors.New("storage: the listing's observer cannot look for a file")
	}
	look, err := looker.LookForFile(ctx, observation.Limits{})
	return look.Found, err
}

// publishRead publishes read, or version, the version of the inventory in use
// it was written into, when that is not nil. It refuses with
// INVENTORY_NOT_USABLE (empty_listing), and writes nothing, a live read that
// found the storage without a file, and a version that lists none, while the
// inventory in use has files.
func (service *Refresher) publishRead(ctx context.Context, read PathRead, version *InventoryVersionUpdate) (PathRefreshResult, error) {
	if read.StorageEmpty != nil || version != nil && version.Totals.ObjectCount != nil && *version.Totals.ObjectCount == 0 {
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
	details := map[string]any{
		"storage_id":   read.StorageID.String(),
		"inventory_id": extid.NewInventoryID(inUse).String(),
		"path":         read.Path,
		"reason":       UseRefusedEmptyListing,
	}
	message := "the refresh found no files, and the inventory in use has some, so nothing was written"
	if read.StorageEmpty != nil && read.StorageEmpty.Unread != nil {
		details["unread_path"] = *read.StorageEmpty.Unread
		message = "the refresh found no files, a part of the storage could not be read, and the inventory in use has files, so nothing was written"
	}
	return apierr.New(codeInventoryNotUsable, message, details)
}

// EmptyStorage is a storage in which a look found no file (FoundStorageEmpty).
type EmptyStorage struct {
	// Unread is the path of the first folder or entry the look could not read,
	// which may hold files, "" for the whole Filesystem and nil when it read
	// everything. An entry whose name is no path is given by its folder.
	Unread *string
}

// FileLooker looks for one regular file of the user's in a whole Filesystem, on
// the disk or in a listing of it. It passes over the folders that systems keep
// at the top of a disk.
type FileLooker interface {
	LookForFile(context.Context, observation.Limits) (FileLook, error)
}

// FileLook is what a look for a file on a Filesystem found.
type FileLook struct {
	Found bool
	// Stopped is whether a limit ended the look before it found a file or read
	// everything.
	Stopped bool
	// Unread is EmptyStorage.Unread.
	Unread *string
}

// NoteUnread notes that the look could not read what is at key, unless it noted
// another before.
func (look *FileLook) NoteUnread(key string) {
	if look.Unread != nil {
		return
	}
	if !utf8.ValidString(key) {
		folder := ""
		for part := range strings.SplitSeq(key, "/") {
			if !utf8.ValidString(part) {
				break
			}
			folder = strings.TrimPrefix(folder+"/"+part, "/")
		}
		key = folder
	}
	look.Unread = &key
}

// The most entries FoundStorageEmpty reads of a storage. A Bucket's first
// entry decides, as each further request costs money. A Filesystem can hold
// folders alone.
const (
	emptyLookBucket     = 1
	emptyLookFilesystem = 1000
)

// FoundStorageEmpty says whether results, a live read's of the path named and
// those under it, hold no file and the whole storage of kind holds none either,
// by one more look at it with observer from its top: nil when there is a file,
// or when the look ended at its limit of entries, or after within when that is
// above zero, before it could tell.
//
// What a look at a Filesystem may not read counts as no file: a disk made anew
// can hold a folder that only its administrator reads. Credentials that may not
// list a Bucket whole are usual, and say nothing of it.
func FoundStorageEmpty(ctx context.Context, kind extid.Type, observer observation.MultiSource, results []observation.TargetResult, within time.Duration) (*EmptyStorage, error) {
	if len(results) == 0 || !holdsNoFile(results[0]) {
		return nil, nil
	}
	limits := observation.Limits{MaxDuration: max(within, 0)}
	if kind == extid.Filesystem {
		looker, ok := observer.(FileLooker)
		if !ok {
			return nil, errors.New("storage: the Filesystem's observer cannot look for a file")
		}
		limits.MaxEntries = emptyLookFilesystem
		look, err := looker.LookForFile(ctx, limits)
		if err != nil || look.Found || look.Stopped {
			return nil, err
		}
		return &EmptyStorage{Unread: look.Unread}, nil
	}

	limits.MaxEntries = emptyLookBucket
	whole, err := observation.ObserveMany(ctx, observer, observation.Target{}, []string{""}, limits)
	if err == nil {
		if !holdsNoFile(whole[0]) {
			return nil, nil
		}
		return &EmptyStorage{}, nil
	}
	var failure *apierr.Error
	var unreachable *BucketUnreachableError
	if errors.As(err, &failure) && failure.Code() == apierr.CodeNoMeaningfulResult ||
		errors.As(err, &unreachable) && unreachable.Reason == "access_denied" {
		return nil, nil
	}
	return nil, err
}

// holdsNoFile reports whether result holds no file: there is nothing at its
// path, or a folder or prefix without one that no limit cut short. A folder may
// have parts that could not be read, a prefix was read in full.
func holdsNoFile(result observation.TargetResult) bool {
	found := result.Result
	if !result.Meaningful {
		return false
	}
	switch found.Kind {
	case observation.KindAbsent:
		return true
	case observation.KindDirectory:
		return found.Stats != nil && found.Stats.Count == 0 && (found.Coverage == observation.CoverageFull || found.Exclusions.Budget == 0)
	case observation.KindPrefix:
		return found.Stats != nil && found.Stats.Count == 0 && found.Coverage == observation.CoverageFull
	}
	return false
}
