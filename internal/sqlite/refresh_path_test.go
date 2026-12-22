// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestPublishingAnObservationLeavesUpdatedAt publishes, an hour after a
// path was registered, its first observation or a refresh of it. The
// observation is the new one and updated_at stays the registration's time:
// only a metadata write moves it.
func TestPublishingAnObservationLeavesUpdatedAt(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testFilesystem(t, store)
	registeredAt := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	observedAt := time.Date(2026, 11, 26, 13, 0, 0, 0, time.UTC)

	for _, test := range []struct {
		path    string
		publish func(path string) error
	}{
		{"first", func(path string) error {
			claim, err := store.ClaimRegistrationObservation(ctx, id, path, 0, false)
			if err != nil {
				return err
			}
			_, err = store.PublishRegistrationObservation(ctx, id, path, claim, directoryObservation(observedAt), false)
			return err
		}},
		{"refresh", func(path string) error {
			_, err := store.PublishPathRefresh(ctx, id, observationRead(id, path, directoryObservation(observedAt)))
			return err
		}},
	} {
		t.Run(test.path, func(t *testing.T) {
			if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: test.path}}, registeredAt); err != nil {
				t.Fatal(err)
			}
			if err := test.publish(test.path); err != nil {
				t.Fatal(err)
			}

			record, err := store.GetRegisteredPath(ctx, id.Owner(), test.path)
			if err != nil || record.Observation == nil || !record.Observation.ObservedAt.Equal(observedAt) {
				t.Fatalf("read %s = %+v, %v; want an observation at %v", test.path, record, err, observedAt)
			}
			if !record.UpdatedAt.Equal(registeredAt) || !record.RegisteredAt.Equal(registeredAt) {
				t.Fatalf("%s updated_at %v, registered_at %v; want both %v", test.path, record.UpdatedAt, record.RegisteredAt, registeredAt)
			}
		})
	}
}

// directoryObservation is a full live observation of a directory holding
// two files of eight bytes.
func directoryObservation(observedAt time.Time) storage.ObservationRecord {
	return storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       observation.KindDirectory,
		Coverage:   observation.CoverageFull,
		Stats:      filesystemStats(2, 8, nil),
		ObservedAt: observedAt,
	}
}
