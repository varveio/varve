// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestAFoundMarkerIsRequiredOnlyOnceSynced has an add or a move find the
// Filesystem's own marker at its place: the Filesystem requires it from
// then on once it is synced, and a marker that cannot be synced is
// UNAVAILABLE and leaves the Filesystem as it was.
func TestAFoundMarkerIsRequiredOnlyOnceSynced(t *testing.T) {
	for _, test := range []struct {
		name     string
		move     bool
		syncFail error
		code     apierr.Code
	}{
		{name: "AnAdd"},
		{name: "AnAddThatCannotSync", syncFail: syscall.EIO, code: apierr.CodeUnavailable},
		{name: "AMove", move: true},
		{name: "AMoveThatCannotSync", move: true, syncFail: syscall.EIO, code: apierr.CodeUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			fixture := newMarkerWriteFixture(t)
			place := fixture.one
			if test.move {
				place = nativeFixturePath(t, "/three")
				fixture.disk.inode[place] = 3
			}
			fixture.disk.markers[place] = fixture.work.String()
			fixture.disk.syncFail = test.syncFail
			before := fixture.stored(t)

			var err error
			if test.move {
				_, err = fixture.service.UpdateStorage(ctx, storage.StorageRef{ID: &fixture.work}, storage.StorageUpdate{Filesystem: &storage.FilesystemUpdate{Path: &place}})
			} else {
				_, err = fixture.service.AddFilesystem(ctx, storage.NewFilesystem{Folder: place, MountOnly: true})
			}

			if want := []string{place}; !slices.Equal(fixture.disk.synced, want) {
				t.Errorf("synced %q, want %q", fixture.disk.synced, want)
			}
			resource, readErr := fixture.store.GetResource(ctx, fixture.work)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if test.code != "" {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != test.code {
					t.Fatalf("err = %v, want %s", err, test.code)
				}
				if !reflect.DeepEqual(*resource.Filesystem, before) {
					t.Errorf("a marker that cannot be synced left %+v, want the Filesystem as it was, %+v", resource.Filesystem, before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !resource.Filesystem.MarkerExpected || resource.Filesystem.CurrentLocator != nativeFixtureURI(place) || !resource.Filesystem.UpdatedAt.After(before.UpdatedAt) {
				t.Errorf("found and synced, the Filesystem is %+v, want it at %s requiring its marker, updated after %s", resource.Filesystem, place, before.UpdatedAt)
			}
		})
	}
}

// TestAnAddAtATopThatLostItsMarker adds the top, or a folder inside the
// mount, of a Filesystem that requires its marker after the marker is
// gone: the add is STORAGE_UNREACHABLE (marker_missing), with write_marker
// or without, and creates no marker.
func TestAnAddAtATopThatLostItsMarker(t *testing.T) {
	for _, test := range []struct {
		name        string
		below       string
		writeMarker bool
	}{
		{"BelowIt", "lab", false},
		{"BelowItWritingTheMarker", "lab", true},
		{"ItWritingTheMarker", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newMarkerWriteFixture(t)
			requireMarker(t, fixture)
			service := markerServiceOver(t, fixture.store, markerNow, storage.Machine{Locate: insideOf(fixture.one), Markers: fixture.disk})
			fixture.disk.creates = nil

			folder := filepath.Join(fixture.one, test.below)
			_, err := service.AddFilesystem(t.Context(), storage.NewFilesystem{Folder: folder, WriteMarker: test.writeMarker})
			wantRefusal(t, "an add at a top that lost its marker", err, apierr.CodeStorageUnreachable,
				map[string]any{"storage_id": fixture.work.String(), "reason": "marker_missing"})
			if len(fixture.disk.creates) != 0 {
				t.Errorf("markers created at %q", fixture.disk.creates)
			}
		})
	}
}

// insideOf answers a mount lookup with top as the mount of every folder in
// it, and any other folder as the top of its own mount.
func insideOf(top string) func(context.Context, string) (mounts.Location, error) {
	return func(_ context.Context, directory string) (mounts.Location, error) {
		if rest, ok := strings.CutPrefix(directory, top+string(filepath.Separator)); ok {
			return mounts.Location{Point: top, Path: filepath.ToSlash(rest)}, nil
		}
		return mounts.Location{Point: directory}, nil
	}
}

// movedStore is the record's store, which runs added once after an add of
// a Filesystem commits, before the add goes on.
type movedStore struct {
	*storesqlite.Store
	added func(ctx context.Context, id storage.StorageRef)
}

func (store *movedStore) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	added, err := store.Store.AddFilesystem(ctx, addition)
	if hook := store.added; err == nil && hook != nil {
		store.added = nil
		id := added.Resource.ID()
		hook(ctx, storage.StorageRef{ID: &id})
	}
	return added, err
}

// TestAnAddMarksOnlyThePlaceItStillHas moves a Filesystem whose add asked
// for its marker after the add committed and before the marker is
// written. The add writes no marker, at the old place or the new, and
// records no requirement; its answer says why.
func TestAnAddMarksOnlyThePlaceItStillHas(t *testing.T) {
	ctx := t.Context()
	fixture := newMarkerWriteFixture(t)
	one, three := nativeFixturePath(t, "/new"), nativeFixturePath(t, "/three")
	fixture.disk.inode[one], fixture.disk.inode[three] = 4, 3
	store := &movedStore{Store: fixture.store}
	service := markerServiceOver(t, store, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: fixture.disk})
	store.added = func(ctx context.Context, ref storage.StorageRef) {
		if _, err := service.UpdateStorage(ctx, ref, storage.StorageUpdate{Filesystem: &storage.FilesystemUpdate{Path: &three}}); err != nil {
			t.Errorf("move during the add = %v", err)
		}
	}
	fixture.disk.creates = nil

	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: one, MountOnly: true, WriteMarker: true})
	if err != nil {
		t.Fatal(err)
	}
	if added.Marker == nil || added.Marker.Outcome != storage.MarkerWriteFailed {
		t.Fatalf("marker = %+v, want failed", added.Marker)
	}
	wantRefusal(t, "the add's marker", added.Marker.Err, apierr.CodeMarkerConflict,
		map[string]any{"reason": "not_writable", "marker_path": filepath.Join(one, storage.MarkerFileName), "marker_id": nil, "found_path": one})
	if len(fixture.disk.creates) != 0 {
		t.Errorf("markers created at %q", fixture.disk.creates)
	}
	resource, err := fixture.store.GetResource(ctx, added.Resource.ID())
	if err != nil {
		t.Fatal(err)
	}
	if resource.Filesystem.CurrentLocator != nativeFixtureURI(three) || resource.Filesystem.MarkerExpected {
		t.Errorf("the Filesystem is %+v, want it at %s requiring no marker", resource.Filesystem, three)
	}
}
