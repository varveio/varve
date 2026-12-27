// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
	"github.com/varveio/varve/internal/teststorage"
)

// storedRows are the stored totals of lake, one line a row: "own PATH",
// "class PATH CLASS", "profile PATH" and "rules PATH", each with its
// values, a profile's without the end of the listing it was counted
// against, which is the record's own, "path PATH" with the registration method of each registered
// path, and "complete" with whether the stamp is complete.
func (record bucketRecord) storedRows(t *testing.T) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+record.Lister.DatabasePath()+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows := map[string]string{}
	read := func(query string, row func(*sql.Rows) (string, string)) {
		t.Helper()
		result, err := db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer result.Close()
		for result.Next() {
			key, value := row(result)
			rows[key] = value
		}
		if err := result.Err(); err != nil {
			t.Fatal(err)
		}
	}
	read(`SELECT path, coalesce(own_file_count, -1), coalesce(own_size_bytes, -1), coalesce(own_unsized_files, -1), coalesce(own_last_modified_at, ''), coalesce(own_newest_files, -1) FROM paths WHERE own_coverage IS NOT NULL`, func(r *sql.Rows) (string, string) {
		var path, newest string
		var files, size, unsized, at int64
		if err := r.Scan(&path, &files, &size, &unsized, &newest, &at); err != nil {
			t.Fatal(err)
		}
		return "own " + path, fmt.Sprintf("%d %d %d %s %d", files, size, unsized, newest, at)
	})
	read(`SELECT p.path, p.registration_method FROM paths AS p JOIN storage_resources AS s USING (storage_pk) WHERE s.slug = 'lake'`, func(r *sql.Rows) (string, string) {
		var path, method string
		if err := r.Scan(&path, &method); err != nil {
			t.Fatal(err)
		}
		return "path " + path, method
	})
	read(`SELECT p.path, c.storage_class, c.object_count, c.size_bytes, c.unsized_objects, c.billable_bytes, c.objects_at_minimum, c.minimum_bytes FROM path_own_classes AS c JOIN paths AS p USING (path_pk)`, func(r *sql.Rows) (string, string) {
		var path, class string
		var values [6]int64
		if err := r.Scan(&path, &class, &values[0], &values[1], &values[2], &values[3], &values[4], &values[5]); err != nil {
			t.Fatal(err)
		}
		return "class " + path + " " + class, fmt.Sprint(values)
	})
	read(`SELECT p.path, h.profiles_manifest_sha256 = h.manifest_sha256, f.profile, coalesce(f.patterns, x'') FROM path_profiles AS f JOIN paths AS p USING (path_pk) JOIN inventory_handles AS h USING (storage_pk)`, func(r *sql.Rows) (string, string) {
		var path string
		var current bool
		var profile, layouts []byte
		if err := r.Scan(&path, &current, &profile, &layouts); err != nil {
			t.Fatal(err)
		}
		// The end of the listing counted from is the record's own.
		decoded, err := sqlite.DecodeStoredJSON(profile)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(decoded, &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, "reference")
		if profile, err = json.Marshal(fields); err != nil {
			t.Fatal(err)
		}
		return "profile " + path, fmt.Sprintf("%t %x %x", current, sha256.Sum256(profile), sha256.Sum256(layouts))
	})
	read(`SELECT p.path, r.rules FROM path_pattern_rules AS r JOIN paths AS p USING (path_pk)`, func(r *sql.Rows) (string, string) {
		var path string
		var rules []byte
		if err := r.Scan(&path, &rules); err != nil {
			t.Fatal(err)
		}
		return "rules " + path, fmt.Sprintf("%x", sha256.Sum256(rules))
	})
	read(`SELECT 'complete', coalesce(h.figures_manifest_sha256 = h.manifest_sha256 AND h.figures_registration_generation = s.registration_generation, 0) FROM inventory_handles AS h JOIN storage_resources AS s USING (storage_pk)`, func(r *sql.Rows) (string, string) {
		var key string
		var complete bool
		if err := r.Scan(&key, &complete); err != nil {
			t.Fatal(err)
		}
		return key, fmt.Sprint(complete)
	})
	return rows
}

// count counts lake's inventory with no rule of automatic registration.
func (record bucketRecord) count(t *testing.T) {
	t.Helper()
	record.build(t, `{"register_parents": false, "register_min_objects": null}`)
}

// wantRefreshKept checks got, the figures a refresh of prefix kept,
// against fresh, a count of the same version: complete; every path's own
// totals and class rows; the profile, patterns and rules of each path at
// or under prefix; none of the profile of a path above it, whose subtree
// changed; and the profile and patterns of every other path. It reports
// whether the refresh kept the figures complete: one that could not tell a
// figure clears them, which a count then restores.
func wantRefreshKept(t *testing.T, step, prefix string, got, fresh map[string]string) bool {
	t.Helper()
	if got["complete"] != "true" {
		return false
	}
	for _, key := range slices.Sorted(maps.Keys(fresh)) {
		kind, path, _ := strings.Cut(key, " ")
		path, _, _ = strings.Cut(path, " ")
		above := strings.HasPrefix(prefix, path) && path != prefix
		switch {
		case kind == "profile" && above:
			if value, ok := got[key]; ok && strings.HasPrefix(value, "true") {
				t.Errorf("%s: %s is still current: its subtree changed", step, key)
			}
		case kind == "rules" && !strings.HasPrefix(path, prefix):
			// Rules belong to the path and stay until an analysis learns others.
		case got[key] != fresh[key]:
			t.Errorf("%s: %s = %q, a fresh count stores %q", step, key, got[key], fresh[key])
		}
	}
	for key := range got {
		kind, path, _ := strings.Cut(key, " ")
		if _, ok := fresh[key]; !ok && (kind == "own" || kind == "class" || kind == "profile" && strings.HasPrefix(path, prefix)) {
			t.Errorf("%s: %s = %q, which a fresh count does not store", step, key, got[key])
		}
	}
	return true
}

// ownCounts are the objects and bytes of the own totals of rows, by path.
func ownCounts(rows map[string]string) map[string][2]int64 {
	counts := map[string][2]int64{}
	for key, value := range rows {
		path, own := strings.CutPrefix(key, "own ")
		if !own {
			continue
		}
		var files, size int64
		if _, err := fmt.Sscan(value, &files, &size); err != nil {
			panic(err)
		}
		counts[path] = [2]int64{files, size}
	}
	return counts
}

// A refresh of a prefix of a Bucket whose figures are complete counts the
// range its version replaces only through a service that reads
// inventories (Readers.Figures): through one that reads none, the version
// carries no figures.
func TestRefreshCountsAVersionOnlyWithAnInventoryReader(t *testing.T) {
	for _, test := range []struct {
		name   string
		paths  func(record bucketRecord) storage.RefreshSupport
		counts bool
	}{
		{"the record's service", func(record bucketRecord) storage.RefreshSupport { return record.Lister.Backend.Service }, true},
		{"a service with no inventory reader", func(record bucketRecord) storage.RefreshSupport {
			return teststorage.New(record.Lister.Store, storage.Machine{}, storage.Readers{}, nil, nil)
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := newBucketRecord(t, swathtest.LakeObjects(), "a/", "a/b/")
			record.count(t)
			record.Store.Put("a/b/more", 53, "STANDARD")

			refreshed := refreshInto(t, record.Lister, record.ID, "a/b/", refreshOptions{paths: test.paths(record)})
			if refreshed.Version == nil {
				t.Fatal("the read was written into no version")
			}
			if counted := refreshed.Version.Counted != nil && refreshed.Version.Figures != nil; counted != test.counts {
				t.Errorf("the version was counted: %t, want %t", counted, test.counts)
			}
		})
	}
}

// A registration that could not tell what the path above keeps leaves its
// path with no figures, and the files stay in that path's own: a group
// counts it as counted above, not unobserved, where that path adds in the
// answer, so that no note says its files are left out, and as uncounted
// where no path of the answer adds them.
func TestGroupsCountAPathWithNoFiguresAboveIt(t *testing.T) {
	// Past the limit the root is not read again, and b/ holds its newest
	// object.
	record := newBucketRecordWithLimits(t, scanLimits(0), map[string]testobjectstore.Object{"a.dat": {Size: 10}, "b/y.dat": {Size: 20}})
	record.count(t)
	record.Register(t, "b/")
	if _, ok := ownCounts(record.storedRows(t))["b/"]; ok {
		t.Fatal("b/ has own totals; want a registration that could not count them")
	}

	for _, test := range []struct {
		scope           string
		above, unscoped float64
		files           any
	}{
		{``, 1, 0, float64(2)},
		{`, "under_path": "b/"`, 0, 1, nil},
	} {
		answer := record.queryAnswer(t, `{"include": ["groups"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.ID.String()+`"]`+test.scope+`}}`)
		values := map[string]map[string]any{}
		for _, value := range swathtest.At(answer, "groups.team.values").([]any) {
			row := value.(map[string]any)
			values[fmt.Sprint(row["value"])] = row
		}
		keep, untagged := values["keep"], values["<nil>"]
		if keep["path_count"] != float64(1) || keep["file_count"] != nil || keep["totals_in_ancestor_count"] != test.above || keep["without_stored_totals_count"] != test.unscoped || keep["unobserved_count"] != float64(0) {
			t.Errorf("scope %q: keep = %v, want b/ with no figures, counted above %v, uncounted %v", test.scope, keep, test.above, test.unscoped)
		}
		if test.files != nil && untagged["file_count"] != test.files {
			t.Errorf("scope %q: the root = %v, want its own files and b/'s, %v", test.scope, untagged, test.files)
		}
	}
}

// A refresh of a folder gives a registered path there that has no figures
// of its own, as a count of the new version would, and the path above
// that held its objects gives them up: a relink leaves its target with
// none, and refreshing the target or a folder above it counts it. Where
// its objects hold the newest of that path above, which could then not
// tell its newest time, the path keeps none, and the figures stay
// complete with the path above holding its objects.
func TestRefreshGivesFiguresToAPathWithNone(t *testing.T) {
	for _, test := range []struct {
		prefix, newest string
		gains          bool
	}{
		{"p/b/", "top.dat", true},
		{"p/", "top.dat", true},
		{"p/b/", "p/b/x.dat", false},
	} {
		objects := map[string]testobjectstore.Object{"top.dat": {Size: 10}, "p/z.dat": {Size: 7}, "p/b/x.dat": {Size: 20}, "p/b/c/y.dat": {Size: 5}}
		size := objects[test.newest].Size
		delete(objects, test.newest)
		record := newBucketRecord(t, objects, "old/", "d/")
		record.Store.Put(test.newest, size, "STANDARD")
		record.List(t)
		record.count(t)
		if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/path/relink?path=old/", `{"to_path": "p/b/"}`); status != http.StatusOK {
			t.Fatalf("relink = %d %v", status, answer)
		}
		if _, ok := ownCounts(record.storedRows(t))["p/b/"]; ok {
			t.Fatal("p/b/ has figures after its relink; want none")
		}

		record.Store.Put("p/b/c/y.dat", 30, "STANDARD")
		if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+test.prefix, `{}`); status != http.StatusOK {
			t.Fatalf("refresh %q = %d %v", test.prefix, status, answer)
		}
		got := record.storedRows(t)
		record.count(t)
		fresh := record.storedRows(t)
		step := fmt.Sprintf("refresh %q, the newest object %s", test.prefix, test.newest)
		gotOwn, freshOwn := ownCounts(got), ownCounts(fresh)
		switch {
		case got["complete"] != "true":
			t.Errorf("%s: the figures are no longer complete", step)
		case test.gains:
			wantRefreshKept(t, step, test.prefix, got, fresh)
			if own := gotOwn["p/b/"]; own != [2]int64{2, 50} {
				t.Errorf("%s: p/b/ owns %v, want 2 objects of 50 bytes", step, own)
			}
		default:
			root := [2]int64{freshOwn[""][0] + freshOwn["p/b/"][0], freshOwn[""][1] + freshOwn["p/b/"][1]}
			if _, ok := gotOwn["p/b/"]; ok || gotOwn[""] != root {
				t.Errorf("%s: own totals %v, want p/b/ with none and the root with its objects, %v", step, gotOwn, root)
			}
		}
	}
}
