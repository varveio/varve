// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"log/slog"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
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
// record is refused, so that a mistyped home is not served as an empty
// record. logger, when not nil, receives the record's diagnostics, as
// OpenStampedServer's does. The caller calls Close once, on every path out.
func OpenReadOnlyServer(ctx context.Context, home Home, build server.BuildStamp, logger *slog.Logger) (*Server, error) {
	store, exists, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		return nil, err
	}
	if !exists {
		message := fmt.Sprintf("there is no record in %s, and a read-only server creates none: check VARVE_HOME, or open the home once without --read-only to create its record", home)
		return nil, apierr.New(apierr.CodeUnavailable, message, nil)
	}

	return readOnlyServer(build, composeReadOnly(store, home, build.Version, logger)), nil
}

// composeReadOnly is compose for a read-only server, which reads no
// storage, whatever request reaches it: its inventories are read only
// where they are local, never from an object store (localOnly); no Bucket
// is opened live (refuseLive); the service has no reader of this machine,
// its name, disks and mounts included; and it reads every storage with
// live listing off (noLiveListing). It keeps less of each inventory it
// opens (readOnlyReads).
func composeReadOnly(store *sqlite.Store, home Home, version string, logger *slog.Logger) composition {
	return composeReadOnlyWith(store, home, version, readOnlyOptions(logger))
}

// composeReadOnlyWith is composeReadOnly with the reads built with options
// (readOnlyOptions).
func composeReadOnlyWith(store *sqlite.Store, home Home, version string, options listingread.Options) composition {
	return composeOver(store, noLiveListing{store}, storage.Machine{Hostname: storage.NoHostname}, nil, home, version, newCursorSecret(), options)
}

// readOnlyOptions are how a read-only server builds its reads, logging to
// logger, which may be nil.
func readOnlyOptions(logger *slog.Logger) listingread.Options {
	return listingread.Options{
		Logger:    logger,
		OpenLive:  refuseLive,
		LocalOnly: true,
		Datasets:  readOnlyReads,
		Usage:     &readOnlyUsage,
		// A sort holds and sizes every entry of its level, each as a usage
		// report holds a folder: it orders no more of them than a report
		// holds folders.
		SortEntries: int64(readOnlyUsage.Folders),
	}
}

// readOnlyUsage bounds the usage reports a read-only server reads, and the
// levels it sorts by anything but name, which anyone who can reach it may
// ask (explore.UsageLimits): Rows the rows of both, and Folders the
// folders a report holds and the entries a sort holds (composeReadOnly).
// It reads inventories for two requests at once, and 16 more wait at most
// 15 seconds for a turn (*What it bounds* in
// api/v1/spec/api/schemas/Server.md): each read must end in under 2
// seconds for all of them to have one. A read of 100,000,000 rows takes
// about half a minute from a local disk, so Rows is 5,000,000, about a
// second and a half: eight rounds of two take 12 seconds. The server's
// process grows by about 2.1 to 2.4 KB for each folder a report holds,
// its answer, kept whole for every request that waits for it, included,
// measured from 100,000 to 300,000 folders (TestUsageReadMemory), and by
// about 1.4 KB for each entry of a level sorted by size, of which 100,000
// take about 13 seconds. Folders is 40,000: about 100 MB for one read,
// 200 MB for the two it reads at once; a sort of 40,000 entries takes
// about 55 MB and 5 seconds.
var readOnlyUsage = explore.UsageLimits{Rows: 5_000_000, Folders: 40_000}

// readOnlyReads are how a read-only server reads the inventories it opens:
// with the reader's defaults, but for the two caches it keeps of each
// dataset, which never refuse a read: past them a read loads again what it
// needs. The key indexes keep the bound of every server, 1 GiB, past which
// an inventory is refused. It opens no remote inventory (localOnly).
var readOnlyReads = listingread.DatasetReads{
	Limits: seekparquet.Limits{
		OffsetIndexMemory:    32 << 20,
		PageIndexCacheMemory: 16 << 20,
	},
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

// readOnlyServer serves the reads of record read-only, with none of its
// writers, and keeps its answers while the record's data_version stays as
// it is.
func readOnlyServer(build server.BuildStamp, record composition) *Server {
	return &Server{
		backend: server.Backend{
			Build:         build,
			ReadOnly:      true,
			Service:       record.service,
			Explore:       record.explore,
			Store:         record.store,
			RecordVersion: record.store.DataVersion,
			Home:          string(record.home),
			ListingHome:   string(record.listingHome),
		},
		store:              record.store,
		registerOwnFolders: func(context.Context) {},
		closeRecord:        record.close,
	}
}
