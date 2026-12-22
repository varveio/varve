// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// TestRelinkPath relinks atlas, with the paths registered under it, while
// the disk's look at each path written does what the row says. Each row
// asserts the paths moved, the paths looked at in order, and that every
// path written is registered anew at the relink's time and none is left
// where it was.
func TestRelinkPath(t *testing.T) {
	registerTime := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	relinkTime := time.Date(2026, 11, 28, 17, 30, 0, 0, time.UTC)
	for _, test := range []struct {
		name       string
		registered []string
		to         string
		// during, when set, gives what runs inside each look: it answers
		// the disk's spelling of the path looked at, "" for the path as
		// given.
		during func(t *testing.T, store *storesqlite.Store, id extid.StorageID) func(path string) string
		moved  []string
		looked []string
	}{
		{
			name:       "LooksAtEachPathItWrites",
			registered: []string{"atlas", "atlas/runs/42"},
			to:         "atlas-2026",
			moved:      []string{"atlas -> atlas-2026", "atlas/runs/42 -> atlas-2026/runs/42"},
			looked:     []string{"atlas-2026", "atlas-2026/runs/42"},
		},
		{
			// A path registered under atlas during the first look of each
			// of three tries makes the write find the paths changed; the
			// fourth try moves every new path too, after a look of its own.
			name:       "StartsAgainWhenAPathIsRegisteredDuringTheLooks",
			registered: []string{"atlas"},
			to:         "atlas-2026",
			during: func(t *testing.T, store *storesqlite.Store, id extid.StorageID) func(string) string {
				added := []string{"atlas/runs/43", "atlas/runs/44", "atlas/runs/45"}
				return func(path string) string {
					if path == "atlas-2026" && len(added) > 0 {
						if _, err := store.ApplyRegistrationsAtomically(context.Background(), id, []storage.RegistrationWrite{{Path: added[0]}}, registerTime); err != nil {
							t.Error(err)
						}
						added = added[1:]
					}
					return ""
				}
			},
			moved: []string{
				"atlas -> atlas-2026",
				"atlas/runs/43 -> atlas-2026/runs/43",
				"atlas/runs/44 -> atlas-2026/runs/44",
				"atlas/runs/45 -> atlas-2026/runs/45",
			},
			looked: []string{
				"atlas-2026",
				"atlas-2026", "atlas-2026/runs/43",
				"atlas-2026", "atlas-2026/runs/43", "atlas-2026/runs/44",
				"atlas-2026", "atlas-2026/runs/43", "atlas-2026/runs/44", "atlas-2026/runs/45",
			},
		},
		{
			// The destination is renamed in letter case only between the
			// look at the path and the look at the one under it, as on a
			// disk that ignores case: the disk spells the path new and then
			// the one under it New/runs/42. The relink starts again rather
			// than write the path under it outside the path.
			name:       "StartsAgainWhenTheDiskRespellsAMovedPath",
			registered: []string{"atlas", "atlas/runs/42"},
			to:         "new",
			during: func(*testing.T, *storesqlite.Store, extid.StorageID) func(string) string {
				spellings := []string{"new", "New/runs/42", "New", "New/runs/42"}
				return func(string) string {
					spelling := spellings[0]
					spellings = spellings[1:]
					return spelling
				}
			},
			moved:  []string{"atlas -> New", "atlas/runs/42 -> New/runs/42"},
			looked: []string{"new", "new/runs/42", "new", "New/runs/42"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			now := relinkTime
			disk := &lookDisk{t: t}
			service, store, id := lookingService(t, disk, &now)
			for _, path := range test.registered {
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: path}}, registerTime); err != nil {
					t.Fatal(err)
				}
			}
			if test.during != nil {
				during := test.during(t, store, id)
				disk.look = func(path string) (string, error) { return during(path), nil }
			}

			relinked, err := service.RelinkPath(ctx, storage.NamedStorage{ID: id}, "atlas", test.to)
			if err != nil {
				t.Fatal(err)
			}

			moved := []string{}
			for _, path := range relinked {
				registration := path.State.Registration
				if registration == nil {
					t.Fatalf("%s moved with no registration", path.From)
				}
				moved = append(moved, path.From+" -> "+registration.Path)
				if !registration.RegisteredAt.Equal(relinkTime) || !registration.UpdatedAt.Equal(relinkTime) {
					t.Errorf("%s: registered_at %s, updated_at %s, want both %s", registration.Path, registration.RegisteredAt, registration.UpdatedAt, relinkTime)
				}
				if old, err := store.GetMetadataState(ctx, id.Owner(), path.From); err != nil || old.Registration != nil {
					t.Errorf("%s after the relink = (%+v, %v), want it unregistered", path.From, old.Registration, err)
				}
			}
			if !slices.Equal(moved, test.moved) {
				t.Errorf("moved %q, want %q", moved, test.moved)
			}
			if !slices.Equal(disk.looked, test.looked) {
				t.Errorf("looked at %q, want %q", disk.looked, test.looked)
			}
		})
	}
}
