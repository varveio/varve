// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"context"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// VersionRefresh is what one refresh of a path, run by a Refresher as
// refreshPath runs it, did with the inventory in use: the version it
// offered the record, nil when it wrote its read into none, and the debug
// record of the inventory version (logVersion).
type VersionRefresh struct {
	Version *storage.InventoryVersionUpdate
	Result  storage.PathRefreshResult
	Err     error
	Log     string
}

// OfferingStore wraps a RefreshRepository, recording every
// InventoryVersionUpdate offered to PublishInventoryVersion and optionally
// returning Refuse instead of publishing it.
type OfferingStore struct {
	storage.RefreshRepository
	Offered []storage.InventoryVersionUpdate
	Refuse  error
}

// PublishInventoryVersion records update and publishes it unless Refuse is set.
func (store *OfferingStore) PublishInventoryVersion(ctx context.Context, id extid.StorageID, update storage.InventoryVersionUpdate) (storage.PathRefreshResult, error) {
	store.Offered = append(store.Offered, update)
	if store.Refuse != nil {
		return storage.PathRefreshResult{}, store.Refuse
	}
	return store.RefreshRepository.PublishInventoryVersion(ctx, id, update)
}

// RefreshInto refreshes path on id through a Refresher over store, resolver,
// and paths, recording offered inventory versions and debug logs from log. It
// fails t on error unless refuse is non-nil.
func RefreshInto(t *testing.T, store storage.RefreshRepository, resolver storage.RefreshResolver, paths storage.RefreshSupport, id extid.StorageID, path string, request storage.PathRefreshRequest, refuse error, log *strings.Builder) VersionRefresh {
	t.Helper()
	offering := &OfferingStore{RefreshRepository: store, Refuse: refuse}
	refresher := storage.NewRefresher(offering, resolver, paths, nil)

	result, err := refresher.RefreshPath(t.Context(), id, path, request)
	if err != nil && refuse == nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	refreshed := VersionRefresh{Result: result, Err: err, Log: log.String()}
	if len(offering.Offered) > 0 {
		refreshed.Version = &offering.Offered[len(offering.Offered)-1]
	}
	return refreshed
}
