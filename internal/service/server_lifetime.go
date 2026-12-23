// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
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

	// closeRecord closes the record; Close calls it once the lister's
	// workers have returned (closeAfterListings).
	closeRecord func() error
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
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		return nil, err
	}

	record := compose(store, home, version, newCursorSecret(), logger)
	backend := record.backend()
	backend.Lister.LoggingTo(slog.Default())
	return &Server{
		backend:            backend,
		store:              store,
		registerOwnFolders: newOwnFolders(home, record.service, logger).RegisterAll,
		closeRecord:        record.close,
	}, nil
}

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

// Run calls serve with the handler and returns what it returns. Varve's
// own folders are registered in the background meanwhile, so serving
// never waits for them. Once serve returns, that registration is
// canceled, and Run returns only after it has returned, so the record
// Close closes has no writer of them left.
func (selected *Server) Run(ctx context.Context, serve func(context.Context, http.Handler) error) error {
	stop := startOwnFolders(ctx, selected.registerOwnFolders)
	err := serve(ctx, selected.Handler())
	stop()

	return err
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
	return closeAfterListings(selected.backend, selected.closeRecord)()
}

// startOwnFolders runs register in the background under its own
// cancelable context. stop cancels it and returns once it has returned.
func startOwnFolders(ctx context.Context, register func(context.Context)) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		register(ctx)
	}()

	return func() {
		cancel()
		<-done
	}
}
