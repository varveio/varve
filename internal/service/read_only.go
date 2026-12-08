// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// OpenReadOnlyServer opens the record of home for reading only
// (sqlite.OpenReadOnly, which refuses a record at another schema version
// and changes none) and serves it read-only (composeReadOnly): the backend
// has none of the writers, so the handler refuses every operation that
// writes or reads past the record (server.Backend.ReadOnly), settles no
// inventory and registers none of Varve's own folders. A home with no
// record is served over an empty one of its own, as OpenReadBackend
// serves it. The caller calls Close once, on every path out.
func OpenReadOnlyServer(ctx context.Context, home Home, build server.BuildStamp) (*Server, error) {
	store, exists, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		return nil, err
	}
	if !exists {
		backend, closeRecord, err := openEmptyBackend(ctx, home, build.Version)
		if err != nil {
			return nil, err
		}
		return readOnlyServer(build, backend, closeRecord), nil
	}

	record := composeReadOnly(store, home, build.Version)
	backend := server.Backend{Service: record.service, Store: record.store, Home: string(home), ListingHome: string(record.listingFiles.home)}
	return readOnlyServer(build, backend, record.close), nil
}

// composeReadOnly is compose for a read-only server, which reads no
// storage, whatever request reaches it: its inventories are read only
// where they are local, never from an object store; no Bucket is opened
// live (refuseLive); the service has no reader of this machine, its disks
// and their mounts included; and it reads every storage with live listing
// off (noLiveListing).
func composeReadOnly(store *sqlite.Store, home Home, version string) composition {
	record := composeOver(store, noLiveListing{store}, storage.Machine{}, home, version, nil)
	record.bucketChildren.inventories.localOnly = true
	record.bucketChildren.openLive = refuseLive
	return record
}

// refuseLive opens no Bucket: a read-only server lists none live.
func refuseLive(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
	return nil, server.ErrLiveReadOnly
}

// noLiveListing is the record as a read-only server reads it: every
// Filesystem and Bucket with live listing off, so the service refuses a
// live read of one before it reaches a reader.
type noLiveListing struct {
	*sqlite.Store
}

func (record noLiveListing) ListBuckets(ctx context.Context) ([]storage.BucketRecord, error) {
	buckets, err := record.Store.ListBuckets(ctx)
	for i := range buckets {
		buckets[i].LiveListing = false
	}
	return buckets, err
}

func (record noLiveListing) GetBucketBySlug(ctx context.Context, slug string) (storage.BucketRecord, error) {
	return bucketNotLive(record.Store.GetBucketBySlug(ctx, slug))
}

func (record noLiveListing) GetBucketByID(ctx context.Context, id extid.Payload) (storage.BucketRecord, error) {
	return bucketNotLive(record.Store.GetBucketByID(ctx, id))
}

func (record noLiveListing) ListFilesystems(ctx context.Context) ([]storage.FilesystemRecord, error) {
	filesystems, err := record.Store.ListFilesystems(ctx)
	for i := range filesystems {
		filesystems[i].LiveListing = false
	}
	return filesystems, err
}

func (record noLiveListing) GetFilesystemBySlug(ctx context.Context, slug string) (storage.FilesystemRecord, error) {
	return filesystemNotLive(record.Store.GetFilesystemBySlug(ctx, slug))
}

func (record noLiveListing) GetFilesystemByID(ctx context.Context, id extid.Payload) (storage.FilesystemRecord, error) {
	return filesystemNotLive(record.Store.GetFilesystemByID(ctx, id))
}

func (record noLiveListing) GetFilesystemByLocator(ctx context.Context, locator string) (storage.FilesystemRecord, error) {
	return filesystemNotLive(record.Store.GetFilesystemByLocator(ctx, locator))
}

func bucketNotLive(bucket storage.BucketRecord, err error) (storage.BucketRecord, error) {
	bucket.LiveListing = false
	return bucket, err
}

func filesystemNotLive(filesystem storage.FilesystemRecord, err error) (storage.FilesystemRecord, error) {
	filesystem.LiveListing = false
	return filesystem, err
}

// readOnlyServer serves the reads of backend read-only, with none of its
// writers.
func readOnlyServer(build server.BuildStamp, backend server.Backend, closeRecord func() error) *Server {
	return &Server{
		backend: server.Backend{
			Build:       build,
			ReadOnly:    true,
			Service:     backend.Service,
			Store:       backend.Store,
			Home:        backend.Home,
			ListingHome: backend.ListingHome,
		},
		registerOwnFolders: func(context.Context) {},
		closeRecord:        closeRecord,
	}
}
