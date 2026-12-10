// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// preReleaseFixture was built from the v9 schema SQL with the old application ID.
const preReleaseFixture = "testdata/record-pre-release/varve.db"

// TestOpenRefusesPreReleaseFixture checks that every open mode rejects the old
// application ID and leaves the record and its sidecars byte-identical.
func TestOpenRefusesPreReleaseFixture(t *testing.T) {
	assertSchemaVersion(t, copyFixture(t, preReleaseFixture), 9)
	assertOpenRefusesUnchanged(t, func(t *testing.T) string {
		return copyFixture(t, preReleaseFixture)
	}, "carries application ID 1448236613, not varve's")
}

// TestOpenRefusesVersionThree checks the version boundary with the current
// application ID.
func TestOpenRefusesVersionThree(t *testing.T) {
	assertOpenRefusesUnchanged(t, func(t *testing.T) string {
		path := freshRecord(t)
		db := rawDatabase(t, path)
		execAll(t, db, "PRAGMA journal_mode = DELETE")
		execAll(t, db, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (3, 1)")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}, "schema version 3 is newer than supported version 2")
}

func assertOpenRefusesUnchanged(t *testing.T, record func(*testing.T) string, refusal string) {
	t.Helper()

	opens := append(recordOpens, recordOpen{name: "OpenExisting", open: OpenExisting})
	for _, opening := range opens {
		t.Run(opening.name, func(t *testing.T) {
			path := record(t)
			before := snapshotFiles(t, []string{path, path + "-wal", path + "-shm", path + "-journal"})

			store, err := opening.open(context.Background(), path)
			if store != nil {
				defer store.Close()
			}
			if err == nil || store != nil || !strings.Contains(err.Error(), refusal) {
				t.Errorf("open = (%v, %v), want refusal containing %q", store, err, refusal)
			}

			requireFilesUnchanged(t, "refusal", before)
		})
	}
}

// copyFixture copies a fixture into a private home of the test, so the
// committed file is never opened in place.
func copyFixture(t *testing.T, fixturePath string) string {
	t.Helper()

	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "home", "varve.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fixture, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}
