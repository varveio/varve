// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package explore implements read-only browsing, Bucket folder resolution,
// usage reports, path patterns, public-bucket reads and grouped path totals.
// It reads the record through read-only Store methods and never writes to it.
package explore

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// Store is the read-only record state explore.Service reads. It never writes
// to the record.
type Store interface {
	GetFilesystemByID(ctx context.Context, id extid.Payload) (storage.FilesystemRecord, error)
	ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error)
	GetBucketByID(ctx context.Context, id extid.Payload) (storage.BucketRecord, error)
	ListBuckets(ctx context.Context) ([]storage.BucketRecord, error)
	GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error)
	GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error)
	GetRegisteredPath(ctx context.Context, owner extid.StorageOrMachineID, path string) (storage.PathRecord, error)
	ListRegistrationsForPaths(ctx context.Context, id extid.StorageID, paths []string) ([]storage.PathRecord, error)
	ListTagsForPaths(ctx context.Context, owner extid.StorageOrMachineID, paths []string) ([]storage.TagRecord, error)
	ListUsageRegistrations(ctx context.Context, id extid.StorageID, prefix string) ([]storage.Registration, error)
	StoredFigures(ctx context.Context, id extid.StorageID, path string, everyRegistration bool) (storage.StoredFigures, error)
	LevelFigures(ctx context.Context, id extid.StorageID, level string, children []string) (storage.LevelFigures, error)
	StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error)
}

// Compile-time check that storage.Repository satisfies explore.Store.
var _ Store = (storage.Repository)(nil)

// RootOpener opens a local Filesystem's root directory and inspects its mount
// and marker for a live read, without writing any marker.
type RootOpener interface {
	OpenReadTop(ctx context.Context, directory string) (*os.File, storage.TopMarker, error)
}

// Readers are what an explore service reads of local Filesystems, Buckets
// and inventories. A nil member leaves what it serves unavailable, each
// with its own answer, except Placement, which New requires; a member that
// is not nil serves every method of its interface. Varve's own compositions
// give Buckets and Usages one reader, the read-only server's included.
type Readers struct {
	Children storage.FilesystemChildrenSource
	Roots    RootOpener
	Buckets  InventoryReader
	Usages   StorageUsageSource

	// Placement is where the server stands to the commands it answers
	// (storage.Service.Placement), asked at each live read of a Bucket.
	Placement func() storage.Placement

	// ScanFileLimit, when non-nil, sets the maximum number of files at or
	// under a Bucket path that PathPatterns reads on request. Nil uses
	// storage.ScanFileLimit.
	ScanFileLimit *int64
}

// Service owns read-only browsing, path resolution, usage reports, path
// patterns, public-bucket reads and grouped inventory reads. It holds no
// write access to the record.
type Service struct {
	publicCursorKey [32]byte
	// entryCursorKey authenticates the cursors of every other listing of
	// entries (EntriesRequest.cursorKey).
	entryCursorKey [32]byte
	// cursorSecretID identifies the cursor secret (CursorSecretID).
	cursorSecretID [32]byte

	store         Store
	children      storage.FilesystemChildrenSource
	roots         RootOpener
	bucketSource  InventoryReader
	usages        StorageUsageSource
	placement     func() storage.Placement
	scanFileLimit int64
	now           func() time.Time

	inventoryFolder struct {
		mu   sync.Mutex
		last *cachedInventoryLevel
	}
}

// The labels under which a service's listing cursor keys are derived from
// its cursor secret, one for each kind of cursor.
const (
	publicCursorKeyLabel = "varve entries cursor: public bucket"
	entryCursorKeyLabel  = "varve entries cursor: recorded storage"
)

// New constructs a read-only exploration service over store and readers.
// The keys that authenticate listing cursors are derived from cursorSecret,
// at least storage.MinCursorSecret random bytes, and it is used for nothing
// else: services that must take each other's cursors are given one secret.
// A nil now reads the system clock. New refuses a nil store, readers without
// Placement and a short cursor secret; each other member of readers is
// optional (Readers).
func New(store Store, readers Readers, cursorSecret []byte, now func() time.Time) (*Service, error) {
	if store == nil {
		return nil, errors.New("explore: a store is required")
	}
	if readers.Placement == nil {
		return nil, errors.New("explore: Readers.Placement is required: the Placement of the storage.Service beside it")
	}
	if len(cursorSecret) < storage.MinCursorSecret {
		return nil, fmt.Errorf("explore: the cursor secret has %d bytes, fewer than %d", len(cursorSecret), storage.MinCursorSecret)
	}
	scanFileLimit := storage.ScanFileLimit
	if readers.ScanFileLimit != nil {
		if *readers.ScanFileLimit < 0 {
			return nil, fmt.Errorf("explore: ScanFileLimit %d must be non-negative", *readers.ScanFileLimit)
		}
		scanFileLimit = *readers.ScanFileLimit
	}
	if now == nil {
		now = time.Now
	}

	return &Service{
		publicCursorKey: cursorKey(cursorSecret, publicCursorKeyLabel),
		entryCursorKey:  cursorKey(cursorSecret, entryCursorKeyLabel),
		cursorSecretID:  storage.CursorSecretID(cursorSecret),
		store:           store,
		children:        readers.Children,
		roots:           readers.Roots,
		bucketSource:    readers.Buckets,
		usages:          readers.Usages,
		placement:       readers.Placement,
		scanFileLimit:   scanFileLimit,
		now:             now,
	}, nil
}

// ScanFileLimit is the maximum number of files at or under a Bucket path that
// PathPatterns reads on request.
func (s *Service) ScanFileLimit() int64 {
	return s.scanFileLimit
}

// CursorSecretID is storage.CursorSecretID of the service's cursor secret: a
// storage.Service given the same secret answers the same identifier.
func (s *Service) CursorSecretID() [32]byte {
	return s.cursorSecretID
}

// cursorKey is the key for label derived from secret with HKDF-SHA256.
func cursorKey(secret []byte, label string) [32]byte {
	derived, err := hkdf.Key(sha256.New, secret, nil, label, 32)
	if err != nil {
		panic(err) // only for a key longer than HKDF-SHA256 can derive
	}
	return [32]byte(derived)
}

// inventoryHandle reads the resource's attached inventory handle, nil
// without one.
func (s *Service) inventoryHandle(ctx context.Context, id extid.StorageID) (*storage.InventoryHandleRecord, error) {
	handle, attached, err := s.store.GetInventoryHandle(ctx, id)
	if err != nil || !attached {
		return nil, err
	}
	return &handle, nil
}

// inventoryVersion reads the resource's attached inventory handle and the
// result its record has, both of one version. Each is nil where there is
// none. They are two reads: a version published between them is
// ErrInventoryMoved, and the caller reads again.
func (s *Service) inventoryVersion(ctx context.Context, id extid.StorageID) (*storage.InventoryHandleRecord, *storage.InventoryResult, error) {
	handle, err := s.inventoryHandle(ctx, id)
	if err != nil || handle == nil || handle.InventoryID == nil {
		return handle, nil, err
	}
	record, err := s.store.GetInventoryRecord(ctx, *handle.InventoryID)
	if err != nil {
		return nil, nil, err
	}
	if record.Result != nil && record.Result.ManifestSHA256 != handle.ManifestSHA256 {
		return nil, nil, ErrInventoryMoved
	}
	return handle, record.Result, nil
}

// handleSameVersion reports whether a snapshot read at inventory, nil for
// none, and manifest is of the version handle, read before it, names: both
// of no inventory, or of the same one, and at the same manifest.
func handleSameVersion(handle storage.InventoryHandleRecord, inventory *extid.Payload, manifest string) bool {
	sameID := inventory == nil && handle.InventoryID == nil ||
		inventory != nil && handle.InventoryID != nil && *inventory == *handle.InventoryID
	return sameID && manifest == handle.ManifestSHA256
}

// requireLocalFilesystem fails when record is a remote/imported Filesystem
// (not live-listable) or when its locator is valid on another machine.
func requireLocalFilesystem(record storage.FilesystemRecord) error {
	if record.IsRemote() {
		return storage.RemoteFilesystemNotLiveListable(filesystemStorageID(record.ID), *record.Remote)
	}
	if record.OnRecordMachine {
		return nil
	}

	return storage.MapOtherMachine(&storage.OtherMachineError{FilesystemID: record.ID, MachineID: record.Machine.ID})
}

func filesystemStorageID(payload extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: payload}}
}

func invalidBucketMember(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" %s`, field, problem), map[string]any{"field": field})
}
