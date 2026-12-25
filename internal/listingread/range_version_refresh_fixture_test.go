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

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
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
// observer it binds to observed and, when beforeWalk is set, runs it once as
// an armed folder read starts its walk.
type observingResolver struct {
	*refreshObserverResolver
	observed   func(*versionObserver)
	beforeWalk func()
}

// Resolve is the resolver's Resolve, handing a version observer on and
// wrapping its CaptureRange when beforeWalk is set.
func (resolver observingResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	source, err := resolver.refreshObserverResolver.Resolve(ctx, id, binding)
	observer, ok := source.(*versionObserver)
	if !ok {
		return source, err
	}
	if resolver.observed != nil {
		resolver.observed(observer)
	}
	if resolver.beforeWalk != nil {
		return &walkHookObserver{versionObserver: observer, beforeWalk: sync.OnceFunc(resolver.beforeWalk)}, err
	}
	return source, err
}

// walkHookObserver wraps a versionObserver's CaptureRange in tests to run
// beforeWalk right before the armed folder capture starts its walk.
type walkHookObserver struct {
	*versionObserver
	beforeWalk func()
}

var (
	_ storage.RangeVersionWriter = (*walkHookObserver)(nil)
	_ storage.VersionCounter     = (*walkHookObserver)(nil)
)

func (observer *walkHookObserver) CaptureRange(ctx context.Context, id extid.StorageID, path string, inventory storage.InventoryInUse, mode storage.CaptureMode) (bool, error) {
	captured, err := observer.versionObserver.CaptureRange(ctx, id, path, inventory, mode)
	if err != nil || !captured || observer.armed == nil {
		return captured, err
	}
	if folder, ok := observer.armed.captured.(*localfs.FolderCapture); ok {
		walk := folder.Walk
		folder.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			observer.beforeWalk()
			return walk(ctx, live, request, emit)
		}
	}
	return captured, nil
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
	store := &offeringStore{Store: lister.store, refuse: options.refuse}
	var resolver storage.RefreshResolver = newRefreshObserverResolver("test", browser, resolved)
	if options.observed != nil || options.beforeWalk != nil {
		resolver = observingResolver{refreshObserverResolver: resolver.(*refreshObserverResolver), observed: options.observed, beforeWalk: options.beforeWalk}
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
