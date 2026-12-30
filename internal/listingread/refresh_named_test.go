// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

type namedRecord struct {
	swathtest.NamedRecord
	limits listingread.TestLimits
}

func newNamedRecord(t *testing.T, whole bool) namedRecord {
	t.Helper()
	var limits listingread.TestLimits
	return namedRecord{
		NamedRecord: swathtest.NewNamedRecord(t, whole, openBackendWithLimits(&limits)),
		limits:      limits,
	}
}

// heldResolver is the production resolver, whose observer of a listing
// named holds its read until release is closed, having said so on held.
type heldResolver struct {
	storage.RefreshResolver
	held    chan struct{}
	release chan struct{}
}

func (resolver heldResolver) ResolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	observer, err := resolver.RefreshResolver.ResolveNamedListing(ctx, id, binding, handle)
	if err != nil {
		return nil, err
	}
	return heldObserver{MultiSource: observer, resolver: resolver}, nil
}

// TestANamedRefreshPublishesOnlyBehindItsFence holds a refresh from a
// listing named after its read, changes the record, and lets it publish.
// A listing deleted or replaced in the meantime publishes nothing; a newer
// observation is kept; the inventory in use cleared in the meantime
// changes nothing the refresh does, and stays cleared after it publishes.
func TestANamedRefreshPublishesOnlyBehindItsFence(t *testing.T) {
	for _, change := range []struct {
		name  string
		whole bool
		apply func(t *testing.T, ctx context.Context, record namedRecord, store *sqlite.Store)
		check func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, before map[string]string)
	}{
		{
			name: "deleted",
			apply: func(t *testing.T, _ context.Context, record namedRecord, _ *sqlite.Store) {
				record.Exec(t, `DELETE FROM inventories WHERE inventory_id = ?`, record.Scoped)
			},
			check: func(t *testing.T, record namedRecord, _ storage.PathRefreshResult, err error, before map[string]string) {
				if !errors.Is(err, storage.ErrInventoryNotFound) {
					var refusal *apierr.Error
					errors.As(err, &refusal)
					t.Fatalf("refresh = %v %v, want the inventory not found", err, refusal.Details())
				}
				record.unchanged(t, before)
			},
		},
		{
			name: "replaced",
			apply: func(t *testing.T, _ context.Context, record namedRecord, _ *sqlite.Store) {
				record.Exec(t, `UPDATE inventories SET manifest_sha256 = ? WHERE inventory_id = ?`, bytes.Repeat([]byte{0xbb}, 32), record.Scoped)
			},
			check: func(t *testing.T, record namedRecord, _ storage.PathRefreshResult, err error, before map[string]string) {
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable || refusal.Details()["reason"] != "unreadable" {
					t.Fatalf("refresh = %v, want the listing unreadable", err)
				}
				record.unchanged(t, before)
			},
		},
		{
			name: "newer observation",
			apply: func(t *testing.T, ctx context.Context, record namedRecord, store *sqlite.Store) {
				later := time.Now().UTC().Add(time.Hour)
				read := storage.PathRead{StorageID: record.ID, Path: "data/sub", Source: storage.ObservationSourceLive, BeganAt: later, EndedAt: later, Captured: map[string]bool{"data/sub": true}, Found: map[string]storage.ObservationRecord{"data/sub": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{SizeBytes: new(int64), AllocatedBytes: new(int64)}}}}
				if _, err := store.PublishPathRefresh(ctx, record.ID, read); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, _ map[string]string) {
				if err != nil || result.UpdatedCount != 2 || len(result.Unchanged) != 1 || result.Unchanged[0] != (storage.UnchangedPath{Path: "data/sub", Reason: storage.UnchangedSuperseded}) {
					t.Fatalf("refresh = %+v, %v; want data/sub superseded", result, err)
				}
				if source := swathtest.At(record.Path(t, "data/sub"), "observation.source"); source != "live" {
					t.Fatalf("data/sub observed from %v, want the newer live read kept", source)
				}
			},
		},
		{
			name:  "selection",
			whole: true,
			apply: func(t *testing.T, ctx context.Context, record namedRecord, _ *sqlite.Store) {
				if status, body := record.Serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": null}`); status != http.StatusOK {
					t.Fatalf("clear = %d %v", status, body)
				}
			},
			check: func(t *testing.T, record namedRecord, result storage.PathRefreshResult, err error, _ map[string]string) {
				if err != nil || result.UpdatedCount != 3 {
					t.Fatalf("refresh = %+v, %v", result, err)
				}
				if observed := swathtest.At(record.Path(t, "data"), "observation.inventory_id"); observed != record.Scoped {
					t.Fatalf("data observed from %v, want %s", observed, record.Scoped)
				}
				if selection := record.Selection(t); selection != nil {
					t.Fatalf("inventory in use = %v, want none, as the selection was cleared during the read", selection)
				}
			},
		},
	} {
		t.Run(change.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			record := newNamedRecord(t, change.whole)
			store, err := sqlite.Open(ctx, record.Lister.DatabasePath())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			composed := composeRecord(store, Home(t.TempDir()), "test", nil)
			t.Cleanup(func() { _ = composed.close() })
			resolver := heldResolver{RefreshResolver: composed.Resolver, held: make(chan struct{}, 1), release: make(chan struct{})}
			refresher := storage.NewRefresher(store, resolver, composed.Service, nil)

			id, err := extid.ParseInventoryID(record.Scoped)
			if err != nil {
				t.Fatal(err)
			}
			usable, err := store.UsableInventory(ctx, id.Payload)
			if err != nil {
				t.Fatal(err)
			}
			before := map[string]string{}
			for _, path := range []string{"data", "data/sub", "data/old"} {
				before[path] = record.Snapshot(t, path)
			}

			type outcome struct {
				result storage.PathRefreshResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := refresher.RefreshNamed(ctx, record.ID, "data", storage.NamedListing{Inventory: usable, Location: record.Location}, false)
				done <- outcome{result, err}
			}()
			select {
			case <-resolver.held:
			case got := <-done:
				t.Fatalf("the refresh ended before its read was held: %+v", got)
			}
			change.apply(t, ctx, record, store)
			close(resolver.release)
			got := <-done
			change.check(t, record, got.result, got.err, before)
		})
	}
}

// unchanged fails when a path differs from before.
func (record namedRecord) unchanged(t *testing.T, before map[string]string) {
	t.Helper()
	for path, was := range before {
		if now := record.Snapshot(t, path); now != was {
			t.Errorf("%s = %s, was %s", path, now, was)
		}
	}
}

type heldObserver struct {
	observation.MultiSource
	resolver heldResolver
}

func (observer heldObserver) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	results, err := observer.MultiSource.ObserveMany(ctx, target, paths, limits)
	select {
	case observer.resolver.held <- struct{}{}:
	default:
	}
	<-observer.resolver.release
	return results, err
}

func (observer heldObserver) Close() error {
	closer, ok := observer.MultiSource.(interface{ Close() error })
	if !ok {
		return nil
	}
	return closer.Close()
}
