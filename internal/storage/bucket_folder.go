// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// KeyInInventory is what an inventory says of one key of a Bucket: whether
// it has an object at exactly the key, whether it proves that it has none
// (Absent; a listing that left out a part of the Bucket may say neither),
// and whether it lists a key under key+"/".
type KeyInInventory struct {
	Object, Absent, Folder bool
}

// bucketFolderReader looks up one key of a Bucket in the version of its
// inventory a handle names (KeyInInventory), with one lookup, and with
// folder a page of one entry under key+"/". A version no longer readable is
// ErrInventoryMoved.
type bucketFolderReader interface {
	InventoryBucketFolder(ctx context.Context, id extid.StorageID, bucket BucketRecord, key string, handle InventoryHandleRecord, folder bool) (KeyInInventory, error)
}

// Admit takes a turn of the reads of inventories a server allows at once,
// and returns the context the read runs under, which may end at the
// server's limit of a read, and what gives the turn back. A nil Admit
// takes none.
type Admit func(context.Context) (context.Context, func(), error)

// PathResolution is the path a read answers for when it is given a path
// (ResolvePath), with the facts it was decided by.
type PathResolution struct {
	// Path is the path the read answers for.
	Path string

	// Conclusive is false where the inventory in use was to say whether
	// something is at the key and could not: it was not read, its lookup
	// failed, or the key lies where the listing left something out. Path
	// is then the path as given.
	Conclusive bool

	// key is the path given, a Bucket key the rule decides, empty for any
	// other path; the facts below are then those it read.
	key                       string
	keyRegistered, registered bool

	// includeAutomatic takes an automatic registration as registered
	// (RegistrationMethod.Automatic); otherwise it is a key prefix that is
	// not registered.
	includeAutomatic bool

	// inventory is the inventory in use and its version that said what is
	// at the key, empty where none was read (Consulted).
	inventory inventoryVersion
}

// Consulted reports whether the inventory in use decided the path: the
// key is not registered and an inventory is in use. Only such a decision
// can be changed by another inventory, or another version, put in use
// while the read answers (Holds).
func (resolution PathResolution) Consulted() bool {
	return resolution.inventory != inventoryVersion{}
}

// inventoryVersion names the inventory in use, the version of it in use,
// and when each was put in use. A version is never changed in place, and
// putting an inventory in use again, or publishing a version, gives it a
// later time, so two reads of the record that find the same
// inventoryVersion found nothing else in use between them.
type inventoryVersion struct {
	id                      extid.Payload
	manifest                string
	attachedAt, publishedAt time.Time
}

func versionOf(handle *InventoryHandleRecord) inventoryVersion {
	if handle == nil || handle.InventoryID == nil {
		return inventoryVersion{}
	}
	return inventoryVersion{id: *handle.InventoryID, manifest: handle.ManifestSHA256, attachedAt: handle.AttachedAt, publishedAt: handle.PublishedAt}
}

// resolveAttempts bounds how many times ResolvePath reads the inventory in
// use again when it moved to another version under the lookup.
const resolveAttempts = 3

// ResolvePath is the path a read answers for when it is given path
// (api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash).
// It is path, but for a path of a Bucket that is not the root and does
// not end in "/", at which nothing is: no registration of exactly path,
// and the inventory in use proves that it has no object at exactly that
// key. Such a path is path+"/" when that key prefix is registered or has
// a key in the inventory in use. Without an inventory in use, nothing is
// known to be at the key, and a registered path+"/" is the path.
//
// The record is read first; the inventory only where the record does not
// register path: a lookup of the key in the version in use, and a page of
// one entry under path+"/" where that is not registered, after admit,
// whose refusal is the resolution's error. An automatic registration is a
// key prefix that is not registered, unless includeAutomatic. An inventory
// that cannot say whether the key is there keeps path, and the resolution
// is not conclusive. One the server does not read, a read-only server's inventory
// kept in an object store, decides nothing: its READ_ONLY refusal is the
// resolution's error, as it is a read's of the inventory.
func (s *Service) ResolvePath(ctx context.Context, id extid.StorageID, path string, includeAutomatic bool, admit Admit) (_ PathResolution, err error) {
	resolution := PathResolution{Path: path, Conclusive: true, includeAutomatic: includeAutomatic}
	if !bucketObjectPath(id, path) || validatePath(id, path) != nil {
		return resolution, nil
	}
	resolution.key = path

	if err := s.readResolutionRecord(ctx, id, &resolution); err != nil || resolution.keyRegistered {
		return resolution, err
	}
	if admit != nil {
		admitted, leave, admitErr := admit(ctx)
		if admitErr != nil {
			return resolution, admitErr
		}
		defer leave()
		// A read that ends at the server's limit answers that cause.
		asked := ctx
		defer func() {
			if err != nil && admitted.Err() != nil && asked.Err() == nil {
				err = context.Cause(admitted)
			}
		}()
		ctx = admitted
	}

	for attempt := 1; ; attempt++ {
		handle, err := s.inventoryHandle(ctx, id)
		if err != nil {
			return resolution, mapStorageNotFound(id, err)
		}
		if handle == nil {
			resolution.Path = choosePath(path, resolution.registered)
			return resolution, nil
		}
		resolution.inventory = versionOf(handle)

		key, err := s.inventoryKey(ctx, id, path, *handle, !resolution.registered)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return resolution, ctxErr
		}
		if errors.Is(err, ErrInventoryMoved) && attempt < resolveAttempts {
			continue
		}
		var refused *apierr.Error
		switch {
		case errors.As(err, &refused) && refused.Code() == apierr.CodeReadOnly:
			return resolution, err
		case err != nil || !key.Object && !key.Absent:
			resolution.Conclusive = false
		case key.Absent:
			resolution.Path = choosePath(path, resolution.registered || key.Folder)
		}
		return resolution, nil
	}
}

// inventoryKey reads what the version handle names of the inventory in use
// says of key, and of key+"/" with folder.
func (s *Service) inventoryKey(ctx context.Context, id extid.StorageID, key string, handle InventoryHandleRecord, folder bool) (KeyInInventory, error) {
	reader, ok := s.bucketSource.(bucketFolderReader)
	if !ok {
		return KeyInInventory{}, errors.New("no reader of a Bucket's inventory")
	}
	bucket, err := s.entriesBucket(ctx, id)
	if err != nil {
		return KeyInInventory{}, err
	}

	return reader.InventoryBucketFolder(ctx, id, bucket, key, handle, folder)
}

// Holds reports whether a read that answered for resolution.Path answered
// what resolution meant, after the read: answered is the inventory the
// read's answer names, nil where it names none. A resolution the inventory
// did not decide holds: a registration made while a read answers is seen
// by the next read. One the inventory decided holds where the same
// version is in use, read from the record alone; otherwise the path is
// decided again from the version in use now, a lookup and no more, and
// holds where it is the same path, and the read answered from the
// inventory now in use. That lookup takes its turn with admit, as
// ResolvePath's does.
func (s *Service) Holds(ctx context.Context, id extid.StorageID, resolution PathResolution, answered *extid.Payload, admit Admit) (bool, error) {
	if !resolution.Consulted() {
		return true, nil
	}
	handle, err := s.inventoryHandle(ctx, id)
	if err != nil {
		return false, mapStorageNotFound(id, err)
	}
	if versionOf(handle) == resolution.inventory {
		return true, nil
	}

	now, err := s.ResolvePath(ctx, id, resolution.key, resolution.includeAutomatic, admit)
	if err != nil {
		return false, err
	}
	return now.Path == resolution.Path && (answered == nil || now.inventory.id == *answered), nil
}

// readResolutionRecord reads whether the key the resolution is of, and its
// key prefix, are registered.
func (s *Service) readResolutionRecord(ctx context.Context, id extid.StorageID, resolution *PathResolution) error {
	var err error
	if resolution.keyRegistered, err = s.pathRegistered(ctx, id, resolution.key, resolution.includeAutomatic); err != nil || resolution.keyRegistered {
		return err
	}
	resolution.registered, err = s.pathRegistered(ctx, id, resolution.key+"/", resolution.includeAutomatic)
	return err
}

func choosePath(path string, folder bool) string {
	if folder {
		return path + "/"
	}
	return path
}

// pathRegistered reports whether path is a registered path of id, an
// automatic registration only with includeAutomatic.
func (s *Service) pathRegistered(ctx context.Context, id extid.StorageID, path string, includeAutomatic bool) (bool, error) {
	record, err := s.repository.GetRegisteredPath(ctx, id.Owner(), path)
	switch {
	case errors.Is(err, ErrPathRecordNotFound):
		return false, nil
	case err != nil:
		return false, mapStorageNotFound(id, err)
	}
	return includeAutomatic || !record.RegistrationMethod.Automatic(), nil
}
