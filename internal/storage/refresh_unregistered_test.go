// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// heldFolderRead pauses after the observer has been armed against the
// inventory version and has captured the registered paths.
type heldFolderRead struct {
	liveVersionObserver
	ready      chan struct{}
	resume     chan struct{}
	incomplete bool
	blocked    bool
	reads      int
}

func (observer *heldFolderRead) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	return observer, nil
}

func (observer *heldFolderRead) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	observer.reads++
	if observer.reads == 1 {
		close(observer.ready)
		<-observer.resume
	}
	results, err := observer.liveVersionObserver.ObserveMany(ctx, target, paths, limits)
	if observer.incomplete {
		results[0].Result.Coverage = observation.CoverageTruncated
	}
	if observer.blocked {
		results[1].Meaningful, results[1].Blocked = false, true
	}
	return results, err
}

func TestUnregisteredFolderPublication(t *testing.T) {
	for _, test := range []struct {
		name       string
		move       string
		incomplete bool
		blocked    bool
		require    bool
		want       apierr.Code
	}{
		{name: "incomplete", incomplete: true, want: apierr.CodeIncompleteCoverage},
		{name: "advanced", move: "advance", want: apierr.CodeInventoryConflict},
		{name: "replaced", move: "replace", want: apierr.CodeInventoryConflict},
		{name: "require full precedes conflict", move: "advance", blocked: true, require: true, want: apierr.CodeIncompleteCoverage},
		{name: "no require full keeps unreached child", blocked: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true}, false)
			store, id := fixture.store, fixture.id
			listed := fixture.now.Add(-time.Hour)
			initial := extid.Payload{1}
			putManagedTruncatedInUse(t, fixture, initial, listed)
			for _, path := range []string{"parent", "parent/folder/child", "sibling"} {
				if _, err := store.RegisterPath(ctx, id, path, nil, listed); err != nil {
					t.Fatal(err)
				}
			}

			observer := &heldFolderRead{
				liveVersionObserver: liveVersionObserver{at: fixture.now, manifest: strings.Repeat("c", 64)},
				ready:               make(chan struct{}), resume: make(chan struct{}),
				incomplete: test.incomplete, blocked: test.blocked,
			}
			var request storage.PathRefreshRequest
			if test.require {
				request.RequireFull = new(true)
			}
			done := make(chan struct{})
			var result storage.PathRefreshResult
			var readErr error
			go func() {
				defer close(done)
				result, readErr = fixture.refresher(observer).RefreshPath(ctx, id, "parent/folder", request)
			}()
			resume := sync.OnceFunc(func() { close(observer.resume) })
			defer func() {
				resume()
				<-done
			}()
			select {
			case <-observer.ready:
			case <-done:
				t.Fatalf("refresh returned before the live read: %v", readErr)
			}

			current, manifest := initial, observer.expected.ManifestSHA256
			switch test.move {
			case "advance":
				advanced := &liveVersionObserver{at: fixture.now.Add(-time.Minute), manifest: strings.Repeat("d", 64)}
				if _, err := fixture.refresher(advanced).RefreshPath(ctx, id, "sibling", storage.PathRefreshRequest{}); err != nil {
					t.Fatal(err)
				}
				manifest = advanced.manifest
			case "replace":
				current = extid.Payload{2}
				putManagedTruncatedInUse(t, fixture, current, listed.Add(time.Minute))
			}

			resume()
			<-done
			if observer.reads != 1 {
				t.Fatalf("made %d live reads, want one", observer.reads)
			}
			if test.want == "" {
				if readErr != nil || result.UpdatedCount != 0 || result.UnchangedCount != 1 ||
					result.Unchanged[0].Reason != storage.UnchangedNotReached {
					t.Fatalf("refresh = (%+v, %v), want one child kept and no refusal", result, readErr)
				}
				manifest = observer.manifest
			} else {
				var refusal *apierr.Error
				if !errors.As(readErr, &refusal) || refusal.Code() != test.want {
					t.Fatalf("refresh error = %v, want %s", readErr, test.want)
				}
				details := refusal.Details()
				if test.want == apierr.CodeInventoryConflict && (details["storage_id"] != id.String() ||
					details["expected_inventory_id"] != extid.NewInventoryID(initial).String() ||
					details["inventory_id"] != extid.NewInventoryID(current).String()) {
					t.Fatalf("conflict details = %v", details)
				}
				if test.want == apierr.CodeIncompleteCoverage {
					if details["reason"] != "not_registered" {
						t.Errorf("reason = %v, want not_registered", details["reason"])
					}
					notReached := int64(0)
					if test.blocked {
						notReached = 1
					}
					if details["truncated_count"] != int64(0) || details["not_reached_count"] != notReached {
						t.Fatalf("coverage details = %v, want no truncated descendants and %d not reached", details, notReached)
					}
				}
			}

			inUse, ok, err := store.InventoryInUse(ctx, id)
			if err != nil || !ok || inUse.ID != current || inUse.Handle.ManifestSHA256 != manifest {
				t.Fatalf("inventory in use = (%+v, %t, %v), want %x at %s", inUse, ok, err, current, manifest)
			}
			for _, path := range []string{"parent", "parent/folder/child"} {
				row, err := store.GetRegisteredPath(ctx, id.Owner(), path)
				if err != nil || (row.Observation != nil) != (test.want == "" && path == "parent") {
					t.Fatalf("%s after refresh = (%+v, %v)", path, row.Observation, err)
				}
			}
			if _, err := store.GetRegisteredPath(ctx, id.Owner(), "parent/folder"); !errors.Is(err, storage.ErrPathRecordNotFound) {
				t.Fatalf("target registration lookup = %v, want no row", err)
			}
		})
	}
}
