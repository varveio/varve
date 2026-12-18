// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// wantStoredJSONColumns finds the one column of stored JSON, the profile,
// declared BLOB and not null.
func wantStoredJSONColumns(t *testing.T, db *sql.DB) {
	t.Helper()
	got := queryLines(t, db, `SELECT m.name || '.' || c.name || ' ' || c.type || ' ' || c."notnull"
FROM sqlite_master AS m
JOIN pragma_table_info(m.name) AS c
WHERE m.type = 'table'
  AND c.name = 'profile'
ORDER BY 1`)
	want := []string{"path_profiles.profile BLOB 1"}
	if !slices.Equal(got, want) {
		t.Errorf("stored JSON columns = %q, want %q", got, want)
	}
}

// largeJSON is a JSON object of at least size bytes, as repetitive as a
// profile of many folders.
func largeJSON(size int) []byte {
	var b strings.Builder
	b.WriteString(`{"rows":[`)
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"pattern":"runs/run-%05d/{sample}.fastq.gz","files":%d,"bytes":%d}`, i, i*7, i*7919)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

// largeProfile is a profile of x/ whose JSON is at least size bytes: one
// child folder after another.
func largeProfile(size int) usage.Profile {
	profile := usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}}
	for i := 0; ; i++ {
		profile.Children.Top = append(profile.Children.Top, usage.ProfileChild{Name: fmt.Sprintf("run-%05d", i), ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: int64(i), Bytes: int64(i) * 7919}}})
		if i%100 == 0 {
			if text, _ := json.Marshal(profile); len(text) >= size {
				return profile
			}
		}
	}
}

// A profile comes back from the record as it was written, one of 115 KB
// compressed to a small part of it, and a profile carried to a new
// version of the inventory reads the same.
func TestStoredJSONRoundTrip(t *testing.T) {
	record := newFiguresRecord(t)
	publication := record.publication(record.source(t))
	figures := publication.Figures.Paths["x/"]
	figures.Profile = largeProfile(115 << 10)
	publication.Figures.Paths["x/"] = figures
	if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
		t.Fatal(err)
	}

	stored := queryLines(t, record.store.db, `SELECT typeof(profile) || ' ' || hex(substr(profile, 1, 1)) || ' ' || length(profile)
FROM path_profiles
WHERE path = 'x/'`)
	var profileBytes int
	if len(stored) != 1 || !strings.HasPrefix(stored[0], "blob 01 ") {
		t.Fatalf("stored = %q, want x/'s profile compressed", stored)
	}
	if _, err := fmt.Sscanf(stored[0], "blob 01 %d", &profileBytes); err != nil || profileBytes > 30<<10 {
		t.Errorf("x/'s profile is stored in %d bytes (%v), want it compressed from 115 KB", profileBytes, err)
	}
	wantProfile(t, record, "x/", figures.Profile)

	// A new version that replaces the keys under a/b/ carries x/'s profile.
	walked := record.listed.Add(time.Hour)
	size := int64(10)
	prefix := storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}}
	_, err := record.store.PublishInventoryVersion(t.Context(), record.id, storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: firstManifest},
		ManifestSHA256: secondManifest,
		PublishedAt:    walked,
		Coverage:       storage.InventoryCoverageFull,
		Read: storage.PathRead{
			StorageID: record.id,
			Path:      "a/b/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   walked,
			EndedAt:   walked,
			Captured:  map[string]bool{"a/b/": true, "a/b/c/": true},
			Found:     map[string]storage.ObservationRecord{"a/b/": prefix, "a/b/c/": prefix},
		},
		Ancestors:   []storage.AncestorObservation{{Path: "a/", Record: prefix}, {Path: "", Record: prefix}},
		KeepsOthers: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := queryLines(t, record.store.db, "SELECT manifest_sha256 FROM path_profiles WHERE path = 'x/'"); len(got) != 1 || got[0] != secondManifest {
		t.Fatalf("x/'s profile names %q, want it carried to the new version", got)
	}
	wantProfile(t, record, "x/", figures.Profile)
}

// wantProfile reads the profile of path from the record and compares its
// JSON with want's.
func wantProfile(t *testing.T, record figuresRecord, path string, want usage.Profile) {
	t.Helper()
	figures, err := record.store.StoredFigures(t.Context(), record.id, path, false)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := figures.Profiles[path]
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if !ok || !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("profile of %s: %d bytes of JSON read (%t), want the %d written", path, len(gotJSON), ok, len(wantJSON))
	}
}

// SQLite refuses a stored JSON value that is text, too short or of an
// unknown format. A value written past its checks with an unknown format,
// or a compressed one cut short, is refused on read with an error that
// names the column.
func TestStoredJSONRefusesAnUnknownOrCorruptValue(t *testing.T) {
	record := newFiguresRecord(t)
	publication := record.publication(record.source(t))
	profile := largeProfile(4 << 10)
	publish := func(publication storage.FiguresPublication) error {
		figures := publication.Figures.Paths["x/"]
		figures.Profile = profile
		publication.Figures.Paths["x/"] = figures
		_, err := record.store.PublishFigures(t.Context(), publication)
		return err
	}
	if err := publish(publication); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"UPDATE path_profiles SET profile = '{}' WHERE path = 'x/'",
		"UPDATE path_profiles SET profile = X'00' WHERE path = 'x/'",
		"UPDATE path_profiles SET profile = X'027B7D' WHERE path = 'x/'",
	} {
		if _, err := record.store.db.Exec(statement); err == nil || !isConstraint(err) {
			t.Errorf("%s = %v, want it refused", statement, err)
		}
	}

	read := func() error {
		_, err := record.store.StoredFigures(t.Context(), record.id, "x/", false)
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("profile before = %v", err)
	}
	corrupt := []struct {
		name, set string
	}{
		{"unknown format", "CAST(X'02' || substr(%[1]s, 2) AS BLOB)"},
		{"truncated", "substr(%[1]s, 1, length(%[1]s) / 2)"},
		{"changed byte", "CAST(substr(%[1]s, 1, 20) || iif(substr(%[1]s, 21, 1) = X'00', X'01', X'00') || substr(%[1]s, 22) AS BLOB)"},
	}
	for _, change := range corrupt {
		t.Run(change.name, func(t *testing.T) {
			tx, err := record.store.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			for _, statement := range []string{
				"PRAGMA ignore_check_constraints = ON",
				fmt.Sprintf("UPDATE path_profiles SET profile = "+change.set+" WHERE path = 'x/'", "profile"),
				"PRAGMA ignore_check_constraints = OFF",
			} {
				if _, err := tx.Exec(statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := read(); err == nil || !strings.HasPrefix(err.Error(), "sqlite: a stored profile ") || strings.Contains(err.Error(), "zstd") {
				t.Errorf("profile = %v, want an error that names the column alone", err)
			}

			if err := publish(record.publication(record.source(t))); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// encodeStoredJSON stores a small object as it is, and refuses one above
// storedJSONMaxBytes; decodeStoredJSON reads a null column as nil, and
// refuses a value above storedJSONMaxBytes stored as it is, as it does a
// compressed one.
func TestStoredJSONEncoding(t *testing.T) {
	small, err := encodeStoredJSON("profile", []byte(`{"a":1}`))
	if err != nil || !bytes.Equal(small, []byte("\x00{\"a\":1}")) {
		t.Errorf("small = %q, %v", small, err)
	}
	if _, err := encodeStoredJSON("profile", largeJSON(storedJSONMaxBytes+1)); err == nil {
		t.Error("a value above the limit was encoded")
	}
	if value, err := decodeStoredJSON("profile", nil); value != nil || err != nil {
		t.Errorf("null = %q, %v", value, err)
	}
	if value, err := decodeStoredJSON("profile", append([]byte{storedJSONPlain}, largeJSON(storedJSONMaxBytes+1)...)); value != nil || err == nil || err.Error() != "sqlite: a stored profile is corrupt" {
		t.Errorf("a plain value above the limit = %d bytes, %v, want it refused", len(value), err)
	}
	below := largeJSON(storedJSONMaxBytes - 1<<10)
	if value, err := decodeStoredJSON("profile", append([]byte{storedJSONPlain}, below...)); !bytes.Equal(value, below) || err != nil {
		t.Errorf("a plain value below the limit = %d bytes, %v", len(value), err)
	}
}
