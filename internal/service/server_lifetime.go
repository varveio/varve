// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// Server is the record a long-running server, varve serve or varve ui,
// holds open while it serves the v1 API: the record opened once, the
// backend composed over it once, and Varve's own folders registered in
// the background while it serves.
type Server struct {
	backend server.Backend

	// store is the record backend reads, which Upgraded asks.
	store *sqlite.Store

	// registerOwnFolders writes Varve's own rows as a server start does
	// (ownFolders.RegisterAll); Run runs it in the background.
	registerOwnFolders func(context.Context)

	// cleanLeft removes the drop-offs that are over
	// (dropoff.DropOffs.Clean) and the listings a process was putting into
	// the record when it stopped (swathlist.SweepAllAbandonedStaging). Run
	// runs it in the background, again and again. It is nil for a read-only
	// server, which has neither.
	cleanLeft func(context.Context) error

	// closeRecord closes the record; Close calls it once the lister's
	// workers have returned (closeAfterListings).
	closeRecord func() error

	// closeAllowance bounds Close (listingStopAllowance and
	// listingSettleAllowance by default).
	closeAllowance time.Duration
}

// OpenServer opens the record of home, creating it when it has none, and
// composes the v1 backend over it. Inventory browsing logs to logger: one
// record per inventory-backed contents page, with outcome class and
// statistics but no locators, keys or raw errors; so does the
// registration of Varve's own folders. A nil logger is silent. Why the
// files of an inventory a retention deleted were not all removed is logged
// to the default logger, as the handler logs (Handler). The caller
// calls Close once, on every path out.
func OpenServer(ctx context.Context, home Home, version string, logger *slog.Logger) (*Server, error) {
	return OpenServerWith(ctx, home, version, logger, Options{})
}

// OpenServerWith is OpenServer with construction-time options.
func OpenServerWith(ctx context.Context, home Home, version string, logger *slog.Logger, options Options) (*Server, error) {
	if err := options.Limits.validate(); err != nil {
		return nil, err
	}
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		return nil, err
	}

	record := composeRecordWith(store, home, version, newCursorSecret(), logger, options)
	backend := record.backend()
	backend.Lister.LoggingTo(slog.Default())
	backend.DropOffs.LoggingTo(slog.Default())
	return &Server{
		backend:            backend,
		store:              store,
		registerOwnFolders: newOwnFolders(home, record.Service, logger).RegisterAll,
		cleanLeft: func(ctx context.Context) error {
			return errors.Join(record.DropOffs.Clean(ctx),
				swathlist.SweepAllAbandonedStaging(ctx, record.ListingHome, inventoriesDirectoryName, time.Now()))
		},
		closeRecord:    record.close,
		closeAllowance: options.listingCloseAllowance(),
	}, nil
}

// ServeClients makes the server one whose commands run in other processes
// (varve serve). A Bucket added without a reader takes defaultReader. The
// server never reads a Bucket read by the client, which the clients read
// themselves (storage.Placement). They may name a listing at or under
// importFrom, and none when it is "". It is called before the server serves
// anything.
func (selected *Server) ServeClients(defaultReader storage.BucketReader, importFrom string) {
	selected.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: defaultReader, ClientsRead: true, ImportFrom: importFrom})
}

// ServeOwner makes the server the client itself of the person who runs it
// (varve ui, storage.Placement.OwnClient). It is called before the server
// serves anything. Without it or ServeClients, no listing's address is taken.
func (selected *Server) ServeOwner() {
	selected.backend.Service.SetPlacement(ownClient)
}

// ownClient is the placement of a server that is the client itself: a command
// with no endpoint, and varve ui.
var ownClient = storage.Placement{DefaultBucketReader: storage.DefaultBucketReader, OwnClient: true}

// Upgraded reports the schema versions the open upgraded the record
// between, as sqlite.Store.Upgraded does.
func (selected *Server) Upgraded() (from, to int64, ok bool) {
	return selected.store.Upgraded()
}

// Handler is the v1 API over the record, logging to the default logger
// (newServerHandler).
func (selected *Server) Handler() http.Handler {
	return newServerHandler(selected.backend, slog.Default())
}

// Run calls serve with the handler and returns what it returns. Varve's own
// folders are registered in the background meanwhile, and cleanLeft runs
// there at once and then every dropoff.CleanupInterval, so serving never
// waits for either. Once serve returns, both are canceled, and Run returns
// only after they have returned, so the record Close closes has no writer
// of them left.
func (selected *Server) Run(ctx context.Context, serve func(context.Context, http.Handler) error) error {
	stopOwnFolders := startBehind(ctx, selected.registerOwnFolders)
	defer stopOwnFolders()
	if selected.cleanLeft != nil {
		ticker := time.NewTicker(dropoff.CleanupInterval)
		defer ticker.Stop()
		defer startBehind(ctx, func(ctx context.Context) { cleanAtEach(ctx, ticker.C, selected.cleanLeft) })()
	}

	return serve(ctx, selected.Handler())
}

// cleanAtEach runs clean now and at each tick until ctx ends, and logs what
// it could not remove.
func cleanAtEach(ctx context.Context, ticks <-chan time.Time, clean func(context.Context) error) {
	for {
		if err := clean(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "drop-offs that are over, or listings half recorded, were not all removed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
	}
}

// Close stops every listing the server carries and then closes the
// record, within listingStopAllowance and listingSettleAllowance of its
// call (closeAfterListings); a listing not settled by then is named in
// the error. A read-only server, which carries none, closes the record.
// A server calls it once Run has returned.
func (selected *Server) Close() error {
	if selected.backend.ReadOnly {
		return selected.closeRecord()
	}
	return closeAfterListingsWithin(selected.backend, selected.closeRecord, selected.closeAllowance)()
}

// startBehind runs work in the background under its own cancelable context.
// stop cancels it and returns once it has returned.
func startBehind(ctx context.Context, work func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		work(ctx)
	}()

	return func() {
		cancel()
		<-done
	}
}
