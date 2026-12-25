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
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// TestADryRunWritesNothing previews a batch, atomic or not: each new path
// reads as created, and none is registered.
func TestADryRunWritesNothing(t *testing.T) {
	for _, atomic := range []bool{false, true} {
		service := testService(t)
		id := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-preview", Options: map[string]string{"region": "us-east-1"}})

		outcomes, err := service.ApplyPathBatch(t.Context(), id, storage.PathBatch{
			Atomic: atomic,
			DryRun: true,
			Items:  []storage.PathBatchItem{{Path: "a/"}, {Path: "b/"}},
		})
		if err != nil {
			t.Fatalf("dry run (atomic %t): %v", atomic, err)
		}
		want := []storage.PathBatchOutcome{
			{Status: storage.PathBatchCreated, Write: storage.PathWrite{Path: "a/", Created: true, Changed: true}},
			{Status: storage.PathBatchCreated, Write: storage.PathWrite{Path: "b/", Created: true, Changed: true}},
		}
		if !reflect.DeepEqual(outcomes, want) {
			t.Errorf("dry run (atomic %t) = %+v, want %+v", atomic, outcomes, want)
		}
		for _, path := range []string{"a/", "b/"} {
			state, err := storeOf(t, service).GetMetadataState(t.Context(), id.Owner(), path)
			if err != nil || state.Registration != nil {
				t.Errorf("after a dry run (atomic %t), %s = (%+v, %v), want it not registered", atomic, path, state.Registration, err)
			}
		}
	}
}

// failingState is a record that fails, as a busy or failing record does,
// to read the state of one path.
type failingState struct {
	*storesqlite.Store
	path string
}

func (record failingState) GetMetadataState(ctx context.Context, id extid.StorageOrMachineID, path string) (storage.MetadataState, error) {
	if path == record.path {
		return storage.MetadataState{}, apierr.Wrap(apierr.CodeUnavailable, "the record is busy", nil, apierr.RecordFailure(errors.New("database is locked")))
	}
	return record.Store.GetMetadataState(ctx, id, path)
}

// TestABatchFailsWholeWhenTheRecordFails: a failure of the record itself
// while a batch checks its items is no item's refusal. The batch fails
// with UNAVAILABLE and writes none of its items.
func TestABatchFailsWholeWhenTheRecordFails(t *testing.T) {
	store := openTestStore(t.Context(), t, filepath.Join(t.TempDir(), "varve.db"))
	service := teststorage.New(failingState{Store: store, path: "b/"}, storage.Machine{}, storage.Readers{}, nil, nil)
	id := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-busy", Options: map[string]string{"region": "us-east-1"}})

	outcomes, err := service.ApplyPathBatch(t.Context(), id, storage.PathBatch{Items: []storage.PathBatchItem{{Path: "a/"}, {Path: "b/"}, {Path: "c/"}}})
	if outcomes != nil {
		t.Errorf("a batch on a failing record answered %+v, want no outcomes", outcomes)
	}
	assertCode(t, err, apierr.CodeUnavailable)
	for _, path := range []string{"a/", "c/"} {
		state, err := store.GetMetadataState(t.Context(), id.Owner(), path)
		if err != nil || state.Registration != nil {
			t.Errorf("after a failed batch, %s = (%+v, %v), want it not registered", path, state.Registration, err)
		}
	}
}

// TestABatchLooksAtEveryPathItRegisters applies batches on a Filesystem
// whose disk has a symbolic link at latest and spells atlas Atlas. Every
// item is looked at before anything is written: the look's refusal is the
// item's, an atomic batch with one writes nothing, and two items the disk
// spells as one path are one path given twice.
func TestABatchLooksAtEveryPathItRegisters(t *testing.T) {
	raw := "raw"
	for _, test := range []struct {
		name       string
		batch      storage.PathBatch
		statuses   string
		registered []string
		looked     []string
	}{
		{
			name:     "Atomic",
			batch:    storage.PathBatch{Atomic: true, Items: []storage.PathBatchItem{{Path: "atlas"}, {Path: "latest/runs"}}},
			statuses: "skipped invalid:INVALID_PATH",
			looked:   []string{"atlas", "latest/runs"},
		},
		{
			name:     "AtomicDryRun",
			batch:    storage.PathBatch{Atomic: true, DryRun: true, Items: []storage.PathBatchItem{{Path: "atlas"}, {Path: "latest"}}},
			statuses: "skipped invalid:INVALID_PATH",
			looked:   []string{"atlas", "latest"},
		},
		{
			name:       "EachItemAlone",
			batch:      storage.PathBatch{Items: []storage.PathBatchItem{{Path: "atlas"}, {Path: "latest"}}},
			statuses:   "created invalid:INVALID_PATH",
			registered: []string{"Atlas"},
			looked:     []string{"atlas", "latest"},
		},
		{
			name:       "TwoSpellingsOfOneFolder",
			batch:      storage.PathBatch{Items: []storage.PathBatchItem{{Path: "atlas"}, {Path: "ATLAS", Patch: storage.PathPatch{Tags: map[string]*string{"stage": &raw}}}}},
			statuses:   "created invalid:INVALID_REQUEST",
			registered: []string{"Atlas"},
			looked:     []string{"atlas", "ATLAS"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
			disk := &lookDisk{t: t, look: symlinkAndFoldedLook}
			service, store, id := lookingService(t, disk, &now)

			outcomes, err := service.ApplyPathBatch(ctx, id, test.batch)
			if err != nil {
				t.Fatal(err)
			}
			statuses := []string{}
			for _, outcome := range outcomes {
				status := string(outcome.Status)
				var failure *apierr.Error
				if errors.As(outcome.Err, &failure) {
					status += ":" + string(failure.Code())
				}
				statuses = append(statuses, status)
			}
			if got := strings.Join(statuses, " "); got != test.statuses {
				t.Errorf("statuses = %s, want %s", got, test.statuses)
			}
			if !slices.Equal(disk.looked, test.looked) {
				t.Errorf("looked at %q, want %q", disk.looked, test.looked)
			}
			registered := []string{}
			for _, path := range []string{"atlas", "Atlas", "ATLAS", "latest", "latest/runs"} {
				if state, err := store.GetMetadataState(ctx, id.Owner(), path); err != nil {
					t.Fatal(err)
				} else if state.Registration != nil {
					registered = append(registered, path)
				}
			}
			if !slices.Equal(registered, test.registered) {
				t.Errorf("registered %q, want %q", registered, test.registered)
			}
			if len(test.registered) > 0 && outcomes[0].Write.Path != "Atlas" {
				t.Errorf("first item stored as %q, want Atlas", outcomes[0].Write.Path)
			}
		})
	}
}
