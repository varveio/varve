// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshOptions shape one refresh: beforeWalk, when set, changes the tree
// once as the walk of the read written into the inventory starts; refuse,
// when set, is the record's answer to the version offered, which is then
// not published, as a refresh stopped before its transaction is; observed,
// when set, is given the observer the resolver bound, from which a test
// reads why the read was written into no version (versionObserver.declined).
type refreshOptions struct {
	request    storage.PathRefreshRequest
	beforeWalk func()
	refuse     error
	observed   func(*versionObserver)
}

// observingResolver is the composition's resolver, which hands each version
// observer it binds to observed.
type observingResolver struct {
	*refreshObserverResolver
	observed func(*versionObserver)
}

// Resolve is the resolver's Resolve, handing a version observer on.
func (resolver observingResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	source, err := resolver.refreshObserverResolver.Resolve(ctx, id, binding)
	if observer, ok := source.(*versionObserver); ok {
		resolver.observed(observer)
	}
	return source, err
}

// offeringStore is the record's store as a composition's refresher
// publishes through it. Service's refresher also moves swath's CURRENT
// pointer once a version commits (service's currentKeeping, covered by
// range_version_current_test.go). Varve's reads never open CURRENT, so these tests
// read the same without it. It keeps the versions it is
// offered; refuse, when set, answers each instead of publishing it.
type offeringStore struct {
	*sqlite.Store
	offered []storage.InventoryVersionUpdate
	refuse  error
}

// PublishInventoryVersion keeps update and publishes it, or refuses it.
func (store *offeringStore) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.offered = append(store.offered, update)
	if store.refuse != nil {
		return storage.PathRefreshResult{}, store.refuse
	}
	return store.Store.PublishInventoryVersion(ctx, id, update)
}

// refreshInto refreshes path in the storage id of lister through a
// Refresher over the record, with a resolver built as the composition
// builds it, under the record's limits. It fails the test on an error
// unless options refuse the version.
func refreshInto(t *testing.T, lister *listerRecord, id extid.StorageID, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	var log strings.Builder
	browser := newInventoryBrowser(lister.store)
	browser.logger = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { _ = browser.Close() })

	resolved := resolverOptions{limits: lister.limits}
	if options.beforeWalk != nil {
		resolved.beforeWalk = sync.OnceFunc(options.beforeWalk)
	}
	store := &offeringStore{Store: lister.store, refuse: options.refuse}
	var resolver storage.RefreshResolver = newRefreshObserverResolver("test", browser, resolved)
	if options.observed != nil {
		resolver = observingResolver{refreshObserverResolver: resolver.(*refreshObserverResolver), observed: options.observed}
	}
	refresher := storage.NewRefresher(store, resolver, lister.backend.Service, nil)

	result, err := refresher.RefreshPath(t.Context(), id, path, options.request)
	if err != nil && options.refuse == nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	refreshed := swathtest.VersionRefresh{Result: result, Err: err, Log: log.String()}
	if len(store.offered) > 0 {
		refreshed.Version = &store.offered[len(store.offered)-1]
	}
	return refreshed
}

// refreshInto is refreshInto of path in the record's Filesystem.
func (record versionedRecord) refreshInto(t *testing.T, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	return refreshInto(t, record.lister, record.id, path, options)
}
