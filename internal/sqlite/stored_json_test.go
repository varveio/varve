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

// wantStoredJSONColumns finds the three columns of stored JSON declared
// BLOB, profile and rules not null and patterns nullable.
func wantStoredJSONColumns(t *testing.T, db *sql.DB) {
	t.Helper()
	got := queryLines(t, db, `SELECT m.name || '.' || c.name || ' ' || c.type || ' ' || c."notnull"
FROM sqlite_master AS m
JOIN pragma_table_info(m.name) AS c
WHERE m.type = 'table'
  AND c.name IN ('profile', 'patterns', 'rules')
ORDER BY 1`)
	want := []string{"path_pattern_rules.rules BLOB 1", "path_profiles.patterns BLOB 0", "path_profiles.profile BLOB 1"}
	if !slices.Equal(got, want) {
		t.Errorf("stored JSON columns = %q, want %q", got, want)
	}
}

// largeJSON is a JSON object of at least size bytes, as repetitive as a
// profile or a patterns summary of many folders.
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

// A profile, patterns summary and rule set each come back from the record
// as they were written, a small one stored as it is and one of 115 KB
// compressed to a small part of it; a path without patterns keeps a null
// column, and a profile carried to a new version of the inventory reads
// the same.
func TestStoredJSONRoundTrip(t *testing.T) {
	record := newFiguresRecord(t)
	publication := record.patternPublication(record.source(t))
	large := largeJSON(115 << 10)
	publication.Patterns["x/"] = large
	delete(publication.Patterns, "a/b/")
	publication.Rules["x/"] = large
	figures := publication.Figures.Paths["x/"]
	figures.Profile = largeProfile(115 << 10)
	publication.Figures.Paths["x/"] = figures
	if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
		t.Fatal(err)
	}

	stored := queryLines(t, record.store.db, `SELECT
  pt.path || ' ' || typeof(pr.profile) || ' ' || hex(substr(pr.profile, 1, 1)) || ' ' || length(pr.profile) || ' ' ||
  coalesce(typeof(pr.patterns) || ' ' || hex(substr(pr.patterns, 1, 1)) || ' ' || length(pr.patterns), 'null')
FROM path_profiles AS pr
JOIN paths AS pt
  ON pt.path_pk = pr.path_pk
WHERE pt.path IN ('a/', 'a/b/', 'x/')
ORDER BY pt.path`)
	if len(stored) != 3 || !strings.HasSuffix(stored[0], " blob 00 25") || !strings.HasSuffix(stored[1], " null") ||
		!strings.HasPrefix(stored[2], "x/ blob 01 ") || !strings.Contains(stored[2], " blob 01 ") {
		t.Fatalf("stored = %q, want a/'s patterns as they are, a/b/ without patterns and x/ compressed", stored)
	}
	var profileBytes, patternsBytes, rulesBytes int
	err := record.store.db.QueryRow(`SELECT length(p.profile), length(p.patterns), length(r.rules)
FROM path_profiles AS p
JOIN path_pattern_rules AS r USING (path_pk)
JOIN paths AS pt USING (path_pk)
WHERE pt.path = 'x/'`).Scan(&profileBytes, &patternsBytes, &rulesBytes)
	if err != nil {
		t.Fatal(err)
	}
	if profileBytes > 30<<10 || patternsBytes > 30<<10 || rulesBytes > 30<<10 {
		t.Errorf("x/ is stored in %d, %d and %d bytes, want each compressed from 115 KB", profileBytes, patternsBytes, rulesBytes)
	}

	layouts, err := record.store.StoredPatterns(t.Context(), record.id, "x/")
	if err != nil || !bytes.Equal(layouts.Summary, large) {
		t.Fatalf("patterns of x/ = %d bytes, %v; want the 115 KB written", len(layouts.Summary), err)
	}
	if layouts, err = record.store.StoredPatterns(t.Context(), record.id, "a/b/"); err != nil || layouts.Summary != nil {
		t.Fatalf("patterns of a/b/ = %q, %v; want none", layouts.Summary, err)
	}
	if layouts, err = record.store.StoredPatterns(t.Context(), record.id, "a/"); err != nil || string(layouts.Summary) != `{"format":1,"path":"a/"}` {
		t.Fatalf("patterns of a/ = %q, %v", layouts.Summary, err)
	}
	rules, err := record.store.PatternRules(t.Context(), record.id)
	if err != nil || !bytes.Equal(rules["x/"].Rules, large) || string(rules["a/"].Rules) != `{"format":1}` {
		t.Fatalf("rules = %d entries, %v", len(rules), err)
	}
	wantProfile(t, record, "x/", figures.Profile)

	// A new version that replaces the keys under a/b/ carries x/'s profile.
	walked := record.listed.Add(time.Hour)
	size := int64(10)
	prefix := storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}}
	_, err = record.store.PublishInventoryVersion(t.Context(), record.id, storage.InventoryVersionUpdate{
		Expected:       storage.InventoryVersion{InventoryID: record.inventory, ManifestSHA256: firstManifest},
		ManifestSHA256: secondManifest,
		PublishedAt:    walked,
		Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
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
	if got := queryLines(t, record.store.db, "SELECT lower(hex(profiles_manifest_sha256)) FROM inventory_selections"); len(got) != 1 || got[0] != secondManifest {
		t.Fatalf("the profiles are at %q, want x/'s carried to the new version", got)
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

// A patterns summary or a rule set that is not one JSON object is refused,
// and the publication writes nothing.
func TestPublishFiguresRefusesJSONThatIsNotAnObject(t *testing.T) {
	for _, value := range []string{`[]`, `"rules"`, `null`, `{"a":1`, `{} {}`, ``, ` `} {
		for _, column := range []string{"patterns", "rules"} {
			t.Run(column+" "+value, func(t *testing.T) {
				record := newFiguresRecord(t)
				publication := record.patternPublication(record.source(t))
				if column == "patterns" {
					publication.Patterns["a/"] = []byte(value)
				} else {
					publication.Rules["a/"] = []byte(value)
				}
				_, err := record.store.PublishFigures(t.Context(), publication)
				if err == nil || !strings.Contains(err.Error(), "not a JSON object") {
					t.Fatalf("publication = %v, want it refused", err)
				}
				wantStored(t, record, nil, nil, nil, false)
			})
		}
	}
}

// SQLite refuses a stored JSON value that is text, too short or of an
// unknown format. A value written past its checks with an unknown format,
// or a compressed one cut short, is refused on read with an error that
// names the column.
func TestStoredJSONRefusesAnUnknownOrCorruptValue(t *testing.T) {
	record := newFiguresRecord(t)
	publication := record.patternPublication(record.source(t))
	large, profile := largeJSON(4<<10), largeProfile(4<<10)
	publish := func(publication storage.FiguresPublication) error {
		publication.Patterns["x/"], publication.Rules["x/"] = large, large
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
		"UPDATE path_profiles SET profile = '{}' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
		"UPDATE path_profiles SET profile = X'00' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
		"UPDATE path_profiles SET profile = X'027B7D' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
		"UPDATE path_profiles SET patterns = X'7B7D' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
		"UPDATE path_pattern_rules SET rules = X'' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
		"UPDATE path_pattern_rules SET rules = X'FF7B7D' WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')",
	} {
		if _, err := record.store.db.Exec(statement); err == nil || !isConstraint(err) {
			t.Errorf("%s = %v, want it refused", statement, err)
		}
	}

	reads := map[string]func() error{
		"patterns summary": func() error {
			_, err := record.store.StoredPatterns(t.Context(), record.id, "x/")
			return err
		},
		"rule set": func() error {
			_, err := record.store.PatternRules(t.Context(), record.id)
			return err
		},
		"profile": func() error {
			_, err := record.store.StoredFigures(t.Context(), record.id, "x/", false)
			return err
		},
	}
	for _, column := range []string{"patterns summary", "rule set", "profile"} {
		if err := reads[column](); err != nil {
			t.Fatalf("%s before = %v", column, err)
		}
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
				fmt.Sprintf("UPDATE path_profiles SET patterns = "+change.set+" WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')", "patterns"),
				fmt.Sprintf("UPDATE path_profiles SET profile = "+change.set+" WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')", "profile"),
				fmt.Sprintf("UPDATE path_pattern_rules SET rules = "+change.set+" WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'x/')", "rules"),
				"PRAGMA ignore_check_constraints = OFF",
			} {
				if _, err := tx.Exec(statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			for _, column := range []string{"patterns summary", "rule set", "profile"} {
				err := reads[column]()
				if err == nil || !strings.HasPrefix(err.Error(), "sqlite: a stored "+column+" ") || strings.Contains(err.Error(), "zstd") {
					t.Errorf("%s = %v, want an error that names the column alone", column, err)
				}
			}

			if err := publish(record.patternPublication(record.source(t))); err != nil {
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
	if value, err := decodeStoredJSON("patterns summary", nil); value != nil || err != nil {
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
