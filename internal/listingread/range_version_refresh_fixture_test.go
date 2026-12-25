// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshOptions shape one refresh: beforeWalk, when set, changes the tree
// once as the walk of the read written into the inventory starts; refuse,
// when set, is the record's answer to the version offered, which is then
// not published, as a refresh stopped before its transaction is; observed,
// when set, is given the observer the resolver bound, from which a test
// reads why the read was written into no version (TestVersionObserver.Declined).
type refreshOptions struct {
	request    storage.PathRefreshRequest
	beforeWalk func()
	refuse     error
	observed   func(*listingread.TestVersionObserver)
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
	store := &offeringStore{Store: lister.store, refuse: options.refuse}
	resolver := listingread.NewTestRefreshResolver(t, lister.store, lister.limits, &log, options.observed, options.beforeWalk)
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
