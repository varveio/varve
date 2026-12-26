// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/compose"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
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
	return openReadOnlyServerWith(ctx, home, build, logger, compose.BoundedUsageLimits)
}

func openReadOnlyServerWith(ctx context.Context, home Home, build server.BuildStamp, logger *slog.Logger, usage explore.UsageLimits) (*Server, error) {
	store, exists, err := sqlite.OpenReadOnly(ctx, home.DatabasePath())
	if err != nil {
		return nil, err
	}
	if !exists {
		message := fmt.Sprintf("there is no record in %s, and a read-only server creates none: check VARVE_HOME, or open the home once without --read-only to create its record", home)
		return nil, apierr.New(apierr.CodeUnavailable, message, nil)
	}

	return readOnlyServer(build, composeReadOnlyWith(store, home, build.Version, readOnlyOptionsWith(logger, usage))), nil
}

// composeReadOnly builds a composition for a read-only server, which reads no
// storage live, whatever request reaches it: its inventories are read only
// where they are local, never from an object store (LocalOnly); no Bucket is
// opened live (compose.RefuseLive); the service has no reader of this
// machine, its name, disks and mounts included; and it reads every storage
// with live listing off (compose.LiveListingOff). It keeps less of each
// inventory it opens (compose.ReadOnlyDatasets).
func composeReadOnly(store *sqlite.Store, home Home, version string, logger *slog.Logger) composition {
	return composeReadOnlyWith(store, home, version, readOnlyOptions(logger))
}

// composeReadOnlyWith is composeReadOnly with the reads built with options
// (readOnlyOptions).
func composeReadOnlyWith(store *sqlite.Store, home Home, version string, options listingread.Options) composition {
	root := listingRoot(home)
	store.SetListingHome(string(root))
	built, err := compose.Build(compose.Config{
		Store:          store,
		LiveListingOff: &compose.LiveListingPolicy{Filesystems: true, Buckets: true},
		Machine:        storage.Machine{Hostname: storage.NoHostname},
		Locations:      storage.NoLocationLookup,
		RecordHome:     string(home),
		ListingHome:    string(root),
		Version:        version,
		CursorSecret:   newCursorSecret(),
		ListingReads:   options,
	})
	if err != nil {
		panic(err) // a composition of this package states all Build requires
	}
	return composition{
		Composition: built,
		store:       store,
		home:        home,
	}
}

// readOnlyOptions are how a read-only server builds its reads, logging to
// logger, which may be nil.
func readOnlyOptions(logger *slog.Logger) listingread.Options {
	return readOnlyOptionsWith(logger, compose.BoundedUsageLimits)
}

func readOnlyOptionsWith(logger *slog.Logger, usage explore.UsageLimits) listingread.Options {
	return listingread.Options{
		Logger:    logger,
		OpenLive:  compose.RefuseLive(server.ErrLiveReadOnly),
		LocalOnly: true,
		Datasets:  compose.ReadOnlyDatasets,
		Usage:     &usage,
		// A sort holds and sizes every entry of its level, each as a usage
		// report holds a folder: it orders no more of them than a report
		// holds folders.
		SortEntries: int64(usage.Folders),
	}
}

// readOnlyServer serves the reads of record read-only, with none of its
// writers, and keeps its answers while the record's data_version stays as
// it is.
func readOnlyServer(build server.BuildStamp, record composition) *Server {
	return &Server{
		backend:            record.ReadOnlyBackend(build, record.store.DataVersion),
		store:              record.store,
		registerOwnFolders: func(context.Context) {},
		closeRecord:        record.close,
	}
}
