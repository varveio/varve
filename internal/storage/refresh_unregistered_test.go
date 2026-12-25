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
		name           string
		move           string
		incomplete     bool
		recordsGaps    bool
		declineVersion bool
		blocked        bool
		require        bool
		want           apierr.Code
	}{
		{name: "incomplete where the version cannot record it", incomplete: true, want: apierr.CodeIncompleteCoverage},
		{name: "incomplete where the version records it", incomplete: true, recordsGaps: true},
		{name: "incomplete with require full", incomplete: true, recordsGaps: true, require: true, want: apierr.CodeIncompleteCoverage},
		{name: "advanced", move: "advance", want: apierr.CodeInventoryConflict},
		{name: "replaced", move: "replace", want: apierr.CodeInventoryConflict},
		{name: "require full precedes conflict", move: "advance", blocked: true, require: true, want: apierr.CodeIncompleteCoverage},
		{name: "no require full keeps unreached child", blocked: true},
		{name: "registered", move: "register", want: apierr.CodeUnavailable},
		{name: "registered with require full", move: "register", require: true, want: apierr.CodeUnavailable},
		{name: "registered, incomplete where the version records it", move: "register", incomplete: true, recordsGaps: true, want: apierr.CodeUnavailable},
		{name: "incomplete where the version cannot record it precedes registered", move: "register", incomplete: true, want: apierr.CodeIncompleteCoverage},
		{name: "incomplete with require full precedes registered", move: "register", incomplete: true, recordsGaps: true, require: true, want: apierr.CodeIncompleteCoverage},
		{name: "unreached child with require full precedes registered", move: "register", blocked: true, require: true, want: apierr.CodeIncompleteCoverage},
		{name: "registered when read enters no version", move: "register", declineVersion: true, want: apierr.CodeUnavailable},
		{name: "child registered under unregistered folder", move: "register_child", want: apierr.CodeUnavailable},
		{name: "child registered under unregistered folder with require full", move: "register_child", require: true, want: apierr.CodeUnavailable},
		{name: "child registered under unregistered folder, incomplete where the version records it", move: "register_child", incomplete: true, recordsGaps: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			fixture := newFilesystemInventoryFixture(t, storage.FilesystemRecord{LiveListing: true})
			store, id := fixture.store, fixture.id
			listed := fixture.now.Add(-time.Hour)
			initial := extid.Payload{1}
			putManagedTruncatedInUse(t, fixture, initial, listed)
			for _, path := range []string{"parent", "parent/folder/child", "sibling"} {
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: path}}, listed); err != nil {
					t.Fatal(err)
				}
			}

			observer := &heldFolderRead{
				liveVersionObserver: liveVersionObserver{at: fixture.now, manifest: strings.Repeat("c", 64), recordsGaps: test.recordsGaps, declineVersion: test.declineVersion},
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
			case "register":
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "parent/folder"}}, fixture.now); err != nil {
					t.Fatal(err)
				}
			case "register_child":
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "parent/folder/late"}}, fixture.now); err != nil {
					t.Fatal(err)
				}
			}

			resume()
			<-done
			if observer.reads != 1 {
				t.Fatalf("made %d live reads, want one", observer.reads)
			}
			// With require_full the capture is strict, so that a refused
			// read leaves nothing written.
			if want := storage.CaptureFolderWithGaps; test.require {
				if observer.mode != storage.CaptureFolder {
					t.Errorf("capture mode = %d with require_full, want CaptureFolder", observer.mode)
				}
			} else if observer.mode != want {
				t.Errorf("capture mode = %d, want CaptureFolderWithGaps", observer.mode)
			}
			if test.want == "" && test.blocked {
				if readErr != nil || result.UpdatedCount != 0 || result.UnchangedCount != 1 ||
					result.Unchanged[0].Reason != storage.UnchangedNotReached {
					t.Fatalf("refresh = (%+v, %v), want one child kept and no refusal", result, readErr)
				}
				manifest = observer.manifest
			} else if test.want == "" && test.move == "register_child" {
				folder := result.FolderRead
				if readErr != nil || result.UpdatedCount != 1 || result.UnchangedCount != 1 ||
					result.Unchanged[0] != (storage.UnchangedPath{Path: "parent/folder/late", Reason: storage.UnchangedNotReached}) ||
					result.Subtree == nil || folder == nil || folder.Coverage != observation.CoverageTruncated {
					t.Fatalf("refresh = (%+v, %v), want child updated, late child not_reached, and folder truncated", result, readErr)
				}
				manifest = observer.manifest
			} else if test.want == "" {
				folder := result.FolderRead
				if readErr != nil || result.UpdatedCount != 1 || result.UnchangedCount != 0 || result.Subtree == nil ||
					folder == nil || folder.Coverage != observation.CoverageTruncated {
					t.Fatalf("refresh = (%+v, %v), want the child updated and the folder's truncated read in the answer", result, readErr)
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
				if test.require && observer.prepared != 0 {
					// A strict read that will be refused asks for no
					// version: nothing is written for it.
					t.Errorf("asked for %d versions of a refused strict read, want none", observer.prepared)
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
				published := test.want == "" && (path == "parent" || !test.blocked)
				if err != nil || (row.Observation != nil) != published {
					t.Fatalf("%s after refresh = (%+v, %v)", path, row.Observation, err)
				}
			}
			if test.move == "register" {
				row, err := store.GetRegisteredPath(ctx, id.Owner(), "parent/folder")
				if err != nil || row.Observation != nil {
					t.Fatalf("target registration after refusal = (%+v, %v), want registered and unobserved", row.Observation, err)
				}
			} else if _, err := store.GetRegisteredPath(ctx, id.Owner(), "parent/folder"); !errors.Is(err, storage.ErrPathRecordNotFound) {
				t.Fatalf("target registration lookup = %v, want no row", err)
			}
		})
	}
}
