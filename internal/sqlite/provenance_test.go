// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestObservationProvenanceIsWrittenAndCleared(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	id := createProvenanceBucket(t, store, now)
	run := strings.Repeat("a", 64)

	publishProvenance(t, store, id, now, storage.ObservationSourceInventory, run)
	assertProvenance(t, store, id, storage.ObservationSourceInventory, run)

	publishProvenance(t, store, id, now, storage.ObservationSourceLive, "")
	assertProvenance(t, store, id, storage.ObservationSourceLive, "")

	for _, statement := range []string{
		`UPDATE paths SET observation_source = 'live', observation_version_stamp_sha256 = X'` + run + `'`,
		`UPDATE paths SET observation_source = 'inventory', observation_version_stamp_sha256 = NULL`,
		`UPDATE paths SET observation_source = NULL, observation_version_stamp_sha256 = X'` + run + `'`,
		`UPDATE paths SET observation_source = 'inventory', observation_version_stamp_sha256 = X'aa'`,
		`UPDATE paths SET observation_source = 'cache', observation_version_stamp_sha256 = NULL`,
	} {
		if _, err := store.db.ExecContext(ctx, statement); err == nil || !isConstraint(err) {
			t.Fatalf("%s = %v, want the schema to refuse it", statement, err)
		}
	}
}

func createProvenanceBucket(t *testing.T, store *Store, now time.Time) extid.StorageID {
	t.Helper()
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	addTestBucket(t, store, storage.BucketRecord{ID: id.Payload, Slug: "archive", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive", CreatedAt: now, UpdatedAt: now})
	return id
}

func publishProvenance(t *testing.T, store *Store, id extid.StorageID, now time.Time, source storage.ObservationSource, run string) {
	t.Helper()
	observation := storage.ObservationRecord{
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{SizeBytes: new(int64(0))},
		ObservedAt: now,
		Source:     source,
		Run:        run,
	}
	if source == storage.ObservationSourceInventory {
		observation.InventoryID = &extid.Payload{0xa0}
	}
	publishObservation(t, store, id, "", observation)
}

func assertProvenance(t *testing.T, store *Store, id extid.StorageID, source storage.ObservationSource, run string) {
	t.Helper()
	record, err := store.GetRegisteredPath(context.Background(), id.Owner(), "")
	if err != nil || record.Observation == nil || record.Observation.Source != source || record.Observation.Run != run {
		t.Fatalf("observation provenance = (%+v, %v), want %s %q", record.Observation, err, source, run)
	}
}
