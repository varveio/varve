// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// versionRefresh is what one refresh of a path, run by a Refresher as
// refreshPath runs it, did with the inventory in use: the version it
// offered the record, nil when it wrote its read into none, and the debug
// record of the inventory version (logVersion).
type versionRefresh struct {
	version *storage.InventoryVersionUpdate
	result  storage.PathRefreshResult
	err     error
	log     string
}

// refreshOptions shape one refresh: beforeWalk, when set, changes the tree
// once as the walk of the read written into the inventory starts; refuse,
// when set, is the record's answer to the version offered, which is then
// not published, as a refresh stopped before its transaction is.
type refreshOptions struct {
	request    storage.PathRefreshRequest
	beforeWalk func()
	refuse     error

	// paths, when set, is the service the refresher asks in place of the
	// record's.
	paths storage.RefreshSupport
}

// offeringStore is the record's store as a composition's refresher
// publishes through it (currentKeeping), keeping the versions it is
// offered; refuse, when set, answers each instead of publishing it.
type offeringStore struct {
	currentKeeping
	offered []storage.InventoryVersionUpdate
	refuse  error
}

// PublishInventoryVersion keeps update and publishes it, or refuses it.
func (store *offeringStore) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.offered = append(store.offered, update)
	if store.refuse != nil {
		return storage.PathRefreshResult{}, store.refuse
	}
	return store.currentKeeping.PublishInventoryVersion(ctx, id, update)
}

// refreshInto refreshes path in the storage id of lister through a
// Refresher over the record, with a resolver built as the composition
// builds it, under the record's limits. It fails the test on an error
// unless options refuse the version.
func refreshInto(t *testing.T, lister *listerRecord, id extid.StorageID, path string, options refreshOptions) versionRefresh {
	t.Helper()
	var log strings.Builder
	browser := newInventoryBrowser(lister.store)
	browser.setLogger(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { _ = browser.Close() })

	resolved := resolverOptions{limits: lister.limits}
	if options.beforeWalk != nil {
		resolved.beforeWalk = sync.OnceFunc(options.beforeWalk)
	}
	store := &offeringStore{currentKeeping: currentKeeping{lister.store}, refuse: options.refuse}
	var paths storage.RefreshSupport = lister.backend.Service
	if options.paths != nil {
		paths = options.paths
	}
	refresher := storage.NewRefresher(store, newRefreshObserverResolver("test", browser, resolved), paths, nil)

	result, err := refresher.RefreshPath(t.Context(), id, path, options.request)
	if err != nil && options.refuse == nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	refreshed := versionRefresh{result: result, err: err, log: log.String()}
	if len(store.offered) > 0 {
		refreshed.version = &store.offered[len(store.offered)-1]
	}
	return refreshed
}

// refreshInto is refreshInto of path in the record's Filesystem.
func (record versionedRecord) refreshInto(t *testing.T, path string, options refreshOptions) versionRefresh {
	t.Helper()
	return refreshInto(t, record.lister, record.id, path, options)
}

// settledFromSaved is, for each path above the read that update prepared,
// whether its figure was settled from its saved one (true) or measured
// again (false).
func settledFromSaved(update storage.InventoryVersionUpdate) map[string]bool {
	settled := make(map[string]bool, len(update.Ancestors))
	for _, ancestor := range update.Ancestors {
		settled[ancestor.Path] = ancestor.FromSaved
	}
	return settled
}
