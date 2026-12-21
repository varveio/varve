// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// Store is every read the handlers make of the record directly, each read
// in one snapshot of the record; writes go through Backend.Service. The
// record's own store (sqlite.Store) implements it, as may any other store
// that keeps the record. The interfaces it embeds group its reads by kind.
type Store interface {
	storageReader
	machineReader
	cloudAccountReader
	pathReader
	tagReader
	pathQuerier
	inventoryReader
	statusReader
}

// storageReader reads the record's Filesystems and Buckets, by ID or by
// slug, and lists them.
type storageReader interface {
	GetResource(ctx context.Context, id extid.StorageID) (storage.Resource, error)
	ListResources(ctx context.Context) ([]storage.Resource, error)
	GetFilesystemByID(ctx context.Context, id extid.Payload) (storage.FilesystemRecord, error)

	// GetFilesystemBySlug returns storage.ErrFilesystemNotFound when no
	// Filesystem has slug, and only then: a route's slug is looked up as a
	// Bucket's after that error alone.
	GetFilesystemBySlug(ctx context.Context, slug string) (storage.FilesystemRecord, error)

	ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error)
	GetBucketByID(ctx context.Context, id extid.Payload) (storage.BucketRecord, error)
	GetBucketBySlug(ctx context.Context, slug string) (storage.BucketRecord, error)
}

// machineReader reads the record's machines and which one is the
// record's own.
type machineReader interface {
	// GetRecordMachine returns the record's own machine, or nil and no
	// error before the record has one.
	GetRecordMachine(ctx context.Context) (*storage.MachineRecord, error)

	GetMachineByID(ctx context.Context, id extid.Payload) (storage.MachineRecord, error)
	GetMachineBySlug(ctx context.Context, slug string) (storage.MachineRecord, error)
	ListMachines(ctx context.Context) ([]storage.MachineRecord, error)
}

// cloudAccountReader reads the record's cloud accounts.
type cloudAccountReader interface {
	GetCloudAccountByID(ctx context.Context, id extid.Payload) (storage.CloudAccountRecord, error)
	GetCloudAccountBySlug(ctx context.Context, slug string) (storage.CloudAccountRecord, error)
	ListCloudAccounts(ctx context.Context) ([]storage.CloudAccountRecord, error)
}

// pathReader reads registered paths: one path's row and metadata, the
// nearest registered path above a path, and a page of them.
type pathReader interface {
	GetRegisteredPath(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.PathRecord, error)
	// GetMetadataState reads path's registration, with its key
	// (storage.RegistrationKey), and the direct tags above it in one
	// snapshot. The key is nonzero whenever the registration is a
	// storage's row: a handler compares it with the key a write's
	// transaction read to tell that registration from one made since.
	GetMetadataState(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.MetadataState, error)

	// NearestRegisteredAncestor returns the nearest path above path that
	// a person registered, passing over automatic registrations as if
	// their folders were not registered.
	NearestRegisteredAncestor(ctx context.Context, id extid.StorageOrMachineID, path string) (string, error)

	ListPaths(ctx context.Context, list storage.PathList) (storage.PathListPage, error)

	// RegistrationPath returns the path of the registration of id whose
	// key is key, and how it was registered, for an automatic
	// registration as for a manual one; storage.ErrPathRecordNotFound
	// when id holds no registration with that key. The key is one a page
	// gave (storage.PathQueryResult.LastRegistration,
	// storage.PathListPage.LastRegistration) and keeps
	// storage.RegistrationKey's guarantees. A cursor too long to carry its
	// last path carries the key, and the path is read when the cursor is
	// sent back: the cursor is valid if the registration is found then,
	// and its page is read in a later snapshot, as every page after the
	// first is.
	RegistrationPath(ctx context.Context, id extid.StorageID, key storage.RegistrationKey) (string, storage.RegistrationMethod, error)
}

// tagReader lists the tag keys of registered paths and the values of one
// key, a page at a time.
type tagReader interface {
	ListTagKeyPage(ctx context.Context, query storage.TagListQuery) (storage.TagKeyPage, error)
	ListTagValuePage(ctx context.Context, key string, query storage.TagListQuery) (storage.TagValuePage, error)
}

// pathQuerier answers a query of registered paths, as queryPaths and the
// effective values of a tag key read them.
type pathQuerier interface {
	QueryPaths(ctx context.Context, request storage.PathQuery) (storage.PathQueryResult, error)
}

// inventoryReader reads the record's inventories: one by ID, a page of
// them, one that may be used for a storage's figures, and the one a
// storage's lister holds.
type inventoryReader interface {
	GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error)
	ListInventoryRecords(ctx context.Context, filter storage.InventoryFilter, after *storage.InventoryKey, limit int) ([]storage.InventoryRecord, int64, error)
	UsableInventory(ctx context.Context, id extid.Payload) (storage.UsableInventory, error)
	ActiveInventory(ctx context.Context, id extid.StorageID) (storage.InventoryRecord, bool, error)
}

// statusReader reads the facts getRecord's status view reports.
type statusReader interface {
	ReadStatus(ctx context.Context, request storage.StatusRequest) (storage.StatusSnapshot, error)
}
