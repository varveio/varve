// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func wantUnavailable(t *testing.T, err error, message string) {
	t.Helper()

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(err.Error(), message) {
		t.Fatalf("open = %v, want %s containing %q", err, apierr.CodeUnavailable, message)
	}
}

// seedV04Record creates a closed SQLite database that looks like a pre-v0.5
// Varve record (application_id = VRV1, user_version = 0, goose_db_version at
// schemaVersion).
func seedV04Record(t *testing.T, schemaVersion int64) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "varve.db")
	db := rawDatabase(t, path)
	execAll(t, db,
		fmt.Sprintf("PRAGMA application_id = %d", varveApplicationID),
		"PRAGMA user_version = 0",
		"CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))",
		"INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1)",
		fmt.Sprintf("INSERT INTO goose_db_version (version_id, is_applied) VALUES (%d, 1)", schemaVersion),
		"CREATE TABLE paths (registration_pk INTEGER PRIMARY KEY AUTOINCREMENT, path TEXT NOT NULL)",
		"PRAGMA journal_mode = DELETE",
	)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestOpenRefusesV04Records verifies that Open, OpenRead, OpenReadOnly, and
// OpenExisting refuse pre-v0.5 records (application_id = VRV1, user_version = 0)
// that says whether it can be converted and names the guide, not a misleading newer-version
// Goose error, and leave files byte-identical on read-only refusal.
func TestOpenRefusesV04Records(t *testing.T) {
	const candidate = "a Varve 0.4 release candidate wrote this record (schema version %d). Convert it"
	const earlier = "Varve 0.3.0 or earlier wrote this record (schema version %d), and it cannot be converted"
	for version, message := range map[int64]string{1: earlier, 2: earlier, 5: earlier, 6: candidate, 12: candidate} {
		refusal := fmt.Sprintf(message, version)
		t.Run(fmt.Sprintf("v04-schema-%d", version), func(t *testing.T) {
			path := seedV04Record(t, version)
			before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

			store, exists, err := OpenReadOnly(t.Context(), path)
			if store != nil {
				store.Close()
			}
			if !exists {
				t.Error("OpenReadOnly reported no record")
			}
			wantUnavailable(t, err, refusal)
			wantUnavailable(t, err, "https://varve.io/docs/guide/upgrade-a-record")
			requireFilesUnchanged(t, "read-only refusal", before)

			if store, err := OpenExisting(t.Context(), path); err == nil {
				store.Close()
				t.Fatal("OpenExisting opened a v0.4 record")
			} else {
				wantUnavailable(t, err, refusal)
			}

			for _, opening := range recordOpens {
				store, err := opening.open(t.Context(), path)
				if store != nil {
					store.Close()
				}
				wantUnavailable(t, err, refusal)
			}
		})
	}
}

// TestOpenRefusesDevelopmentRecords opens records of development builds,
// which carry a lower format version, or the released one and other tables.
// Every open refuses them, says so, and leaves the files as they were.
func TestOpenRefusesDevelopmentRecords(t *testing.T) {
	const unlike = "the tables of this record are not the ones Varve makes at schema version 1"
	for _, tc := range []struct {
		name    string
		change  string
		refusal string
	}{
		{"an earlier format version", "PRAGMA user_version = 2", "a development build of Varve wrote this record"},
		{"a column of another name", "ALTER TABLE inventories RENAME COLUMN report_request_key TO not_yet_added", unlike},
		{"an index less", "DROP INDEX inventories_created_idx", unlike},
		{"a trigger less", "DROP TRIGGER paths_registration_insert", unlike},
		{"a table more", "CREATE TABLE notes (note TEXT)", unlike},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertOpenRefusesUnchanged(t, func(t *testing.T) string {
				path := freshRecord(t)
				db := rawDatabase(t, path)
				execAll(t, db, tc.change, "PRAGMA journal_mode = DELETE")
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
				return path
			}, tc.refusal)
		})
	}
}

// TestOpenRefusesNewerUserVersion verifies that a Varve record carrying a
// PRAGMA user_version greater than varveUserVersion is refused as newer.
func TestOpenRefusesNewerUserVersion(t *testing.T) {
	path := freshRecord(t)
	db := rawDatabase(t, path)
	execAll(t, db, "PRAGMA user_version = 4", "PRAGMA journal_mode = DELETE")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for _, opening := range recordOpens {
		store, err := opening.open(t.Context(), path)
		if store != nil {
			store.Close()
		}
		wantUnavailable(t, err, "record format version 4 is newer than supported version 3")
	}

	store, exists, err := OpenReadOnly(t.Context(), path)
	if store != nil {
		store.Close()
	}
	if !exists {
		t.Error("OpenReadOnly reported no record")
	}
	wantUnavailable(t, err, "record format version 4 is newer than supported version 3")
}

// TestObservedFromRoundTripAndChooseRegistrationClearsIt verifies that a fresh
// v0.5 record round-trips both dated ObservedFrom and nil ObservedFrom
// (evidence_started_at) and current_through through every read path (single
// row, batch children, paged query, refresh targets) and first-observation
// settlement, and that promoting an automatic registration to manual
// (ChooseRegistration) clears all observation columns to NULL.
func TestObservedFromRoundTripAndChooseRegistrationClearsIt(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 9)

	regAt := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	startAt := time.Date(2026, 12, 20, 9, 0, 0, 123456000, time.UTC)
	endAt := time.Date(2026, 12, 20, 9, 5, 0, 654321000, time.UTC)
	laterAt := time.Date(2026, 12, 20, 9, 10, 0, 0, time.UTC)
	invID := extid.Payload{0xc1}
	run := strings.Repeat("a", 64)

	for _, p := range []string{"dated/", "undated/", "first/"} {
		registerTestPath(t, store, bucket, p, storage.RegisterPathInput{}, regAt)
	}

	// Publish dated observation via PublishPathRefresh.
	datedSize := int64(42)
	if _, err := store.PublishPathRefresh(ctx, bucket, storage.PathRead{
		StorageID: bucket,
		Path:      "dated/",
		Source:    storage.ObservationSourceLive,
		BeganAt:   startAt,
		EndedAt:   endAt,
		Captured:  map[string]bool{"dated/": true},
		Found: map[string]storage.ObservationRecord{
			"dated/": {
				Kind:     observation.KindPrefix,
				Coverage: observation.CoverageFull,
				Stats:    &storage.StatsRecord{Count: 1, Bytes: datedSize, SizeBytes: &datedSize},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Publish undated observation (ObservedFrom == nil).
	undatedSize := int64(99)
	if _, err := store.PublishPathRefresh(ctx, bucket, storage.PathRead{
		StorageID: bucket,
		Path:      "undated/",
		Source:    storage.ObservationSourceLive,
		EndedAt:   endAt,
		Captured:  map[string]bool{"undated/": true},
		Found: map[string]storage.ObservationRecord{
			"undated/": {
				Kind:     observation.KindPrefix,
				Coverage: observation.CoverageFull,
				Stats:    &storage.StatsRecord{Count: 2, Bytes: undatedSize, SizeBytes: &undatedSize},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	checkObs := func(label string, path string, obs *storage.ObservationRecord, wantFrom *time.Time) {
		t.Helper()
		if obs == nil {
			t.Fatalf("%s (%q): observation is nil", label, path)
		}
		if wantFrom == nil {
			if obs.ObservedFrom != nil {
				t.Errorf("%s (%q): ObservedFrom = %v, want nil", label, path, *obs.ObservedFrom)
			}
			return
		}
		if obs.ObservedFrom == nil || !obs.ObservedFrom.Equal(*wantFrom) {
			t.Errorf("%s (%q): ObservedFrom = %v, want %v", label, path, obs.ObservedFrom, *wantFrom)
		}
	}

	datedRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "dated/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("GetRegisteredPath", "dated/", datedRow.Observation, &startAt)

	undatedRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "undated/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("GetRegisteredPath", "undated/", undatedRow.Observation, nil)

	var undatedRaw sql.NullString
	if err := store.db.QueryRowContext(ctx, "SELECT evidence_started_at FROM paths WHERE path = 'undated/'").Scan(&undatedRaw); err != nil {
		t.Fatal(err)
	}
	if undatedRaw.Valid {
		t.Errorf("raw evidence_started_at for undated/ = %q, want NULL", undatedRaw.String)
	}

	children, err := store.ListRegistrationsForPaths(ctx, bucket, []string{"dated/", "undated/"})
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 {
		t.Fatalf("ListRegistrationsForPaths returned %d rows, want 2", len(children))
	}
	checkObs("ListRegistrationsForPaths", children[0].Path, children[0].Observation, &startAt)
	checkObs("ListRegistrationsForPaths", children[1].Path, children[1].Observation, nil)

	page, err := store.QueryPaths(ctx, storage.PathQuery{Limit: 10, Summary: true, GroupKeys: []string{"team"}})
	if err != nil {
		t.Fatal(err)
	}
	byPage := make(map[string]storage.PathRecord, len(page.Records))
	for _, rec := range page.Records {
		byPage[rec.Path] = rec
	}
	checkObs("QueryPaths", "dated/", byPage["dated/"].Observation, &startAt)
	checkObs("QueryPaths", "undated/", byPage["undated/"].Observation, nil)

	under, err := store.RegisteredPathsUnder(ctx, bucket, "")
	if err != nil {
		t.Fatal(err)
	}
	byUnder := make(map[string]storage.RegisteredPathState, len(under))
	for _, state := range under {
		byUnder[state.Path] = state
	}
	if got := byUnder["dated/"].ObservedFrom; got == nil || !got.Equal(startAt) {
		t.Errorf("RegisteredPathsUnder(dated/).ObservedFrom = %v, want %v", got, startAt)
	}
	if got := byUnder["undated/"].ObservedFrom; got != nil {
		t.Errorf("RegisteredPathsUnder(undated/).ObservedFrom = %v, want nil", got)
	}

	// Verify PublishRegistrationObservation round-trips ObservedFrom and uses RegistrationObservationReplaces.
	claim, err := store.ClaimRegistrationObservation(ctx, bucket, "first/", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	firstObs := storage.ObservationRecord{
		Kind:         observation.KindPrefix,
		Coverage:     observation.CoverageFull,
		Stats:        &storage.StatsRecord{Count: 1, Bytes: datedSize, SizeBytes: &datedSize},
		ObservedFrom: &startAt,
		ObservedAt:   endAt,
		Source:       storage.ObservationSourceLive,
	}
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", claim, firstObs, false); err != nil || !published {
		t.Fatalf("first PublishRegistrationObservation = (%t, %v), want (true, nil)", published, err)
	}
	firstRow, err := store.GetRegisteredPath(ctx, bucket.Owner(), "first/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("PublishRegistrationObservation", "first/", firstRow.Observation, &startAt)

	// An undated candidate (ObservedFrom == nil) with a later ObservedAt must NOT replace a dated observation.
	replaceClaim, err := store.ClaimRegistrationObservation(ctx, bucket, "first/", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	undatedCandidate := storage.ObservationRecord{
		Kind:        observation.KindPrefix,
		Coverage:    observation.CoverageFull,
		Stats:       &storage.StatsRecord{Count: 2, Bytes: undatedSize, SizeBytes: &undatedSize},
		ObservedAt:  laterAt,
		Source:      storage.ObservationSourceInventory,
		InventoryID: &invID,
		Run:         run,
	}
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", replaceClaim, undatedCandidate, true); err != nil || published {
		t.Fatalf("undated candidate replacing dated = (%t, %v), want (false, nil)", published, err)
	}

	// A candidate with a later ObservedFrom DOES replace it.
	newerCandidate := firstObs
	newerCandidate.ObservedFrom = &endAt
	newerCandidate.ObservedAt = laterAt
	if published, err := store.PublishRegistrationObservation(ctx, bucket, "first/", replaceClaim, newerCandidate, true); err != nil || !published {
		t.Fatalf("newer dated candidate replacing dated = (%t, %v), want (true, nil)", published, err)
	}
	firstRow, err = store.GetRegisteredPath(ctx, bucket.Owner(), "first/")
	if err != nil {
		t.Fatal(err)
	}
	checkObs("PublishRegistrationObservation replace", "first/", firstRow.Observation, &endAt)

	// Promoting an automatic registration to manual (ChooseRegistration) clears all observation columns to NULL.
	execAll(t, store.db,
		"INSERT INTO paths (storage_pk, path, registered_at, updated_at, registration_method, observed_kind, observation_coverage, subtree_file_count, subtree_size_bytes, evidence_started_at, observed_at, current_through, observation_source) "+
			"SELECT storage_pk, 'auto/', '"+formatTime(regAt)+"', '"+formatTime(regAt)+"', 'object_count', 'prefix', 'full', 3, 30, '"+formatTime(startAt)+"', '"+formatTime(endAt)+"', '"+formatTime(endAt)+"', 'live' FROM storage_resources WHERE resource_kind = 'bucket'",
	)
	autoBefore, err := store.GetRegisteredPath(ctx, bucket.Owner(), "auto/")
	if err != nil {
		t.Fatal(err)
	}
	if !autoBefore.RegistrationMethod.Automatic() {
		t.Fatalf("auto/ before promotion = %q, want automatic", autoBefore.RegistrationMethod)
	}
	checkObs("automatic before promotion", "auto/", autoBefore.Observation, &startAt)

	results, err := store.ApplyRegistrations(ctx, bucket, []storage.RegistrationWrite{{Path: "auto/"}}, laterAt)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Err != nil || !results[0].Created {
		t.Fatalf("ApplyRegistrations(auto/) = %+v, want Created=true with no error", results)
	}
	autoAfter, err := store.GetRegisteredPath(ctx, bucket.Owner(), "auto/")
	if err != nil {
		t.Fatal(err)
	}
	if !autoAfter.RegistrationMethod.Manual() || autoAfter.Observation != nil {
		t.Fatalf("auto/ after ChooseRegistration = (method=%q, obs=%+v), want manual with nil observation", autoAfter.RegistrationMethod, autoAfter.Observation)
	}
	var autoRawFrom, autoRawAt, autoRawThrough sql.NullString
	if err := store.db.QueryRowContext(ctx, "SELECT evidence_started_at, observed_at, current_through FROM paths WHERE path = 'auto/'").Scan(&autoRawFrom, &autoRawAt, &autoRawThrough); err != nil {
		t.Fatal(err)
	}
	if autoRawFrom.Valid || autoRawAt.Valid || autoRawThrough.Valid {
		t.Errorf("auto/ raw observed columns after ChooseRegistration = (%+v, %+v, %+v), want all NULL", autoRawFrom, autoRawAt, autoRawThrough)
	}
}
