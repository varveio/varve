// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func BenchmarkQueryPathsRuntimeTags(b *testing.B) {
	for _, fixture := range []queryBenchmarkFixture{
		{name: "prefixes1k_tkey10_k1_depth3_nearroot_low10", records: 1_000, tagsPerKey: 10, keys: 1, depth: 3, placement: nearRoot, selectivity: tenPercent},
		{name: "prefixes10k_tkey100_k1_depth8_nearroot_low1", records: 10_000, tagsPerKey: 100, keys: 1, depth: 8, placement: nearRoot, selectivity: onePercent},
		{name: "prefixes100k_tkey2500_k1_depth15_nearroot_broad50", records: 100_000, tagsPerKey: 2_500, keys: 1, depth: 15, placement: nearRoot, selectivity: fiftyPercent},
		{name: "prefixes10k_tkey100_k1_depth8_deep_low1", records: 10_000, tagsPerKey: 100, keys: 1, depth: 8, placement: deepAncestor, selectivity: onePercent},
		{name: "prefixes10k_tkey100_k3_depth8_nearroot_broad50", records: 10_000, tagsPerKey: 100, keys: 3, depth: 8, placement: nearRoot, selectivity: fiftyPercent},
		{name: "prefixes10k_tkey100_k1_depth8_nearroot_broad50_desc_2stores", records: 10_000, tagsPerKey: 100, keys: 1, depth: 8, placement: nearRoot, selectivity: fiftyPercent, descending: true, storages: 2},
		{name: "prefixes10k_tkey10k_k1_depth1_dense_broad50", records: 10_000, tagsPerKey: 10_000, keys: 1, depth: 1, placement: nearRoot, selectivity: fiftyPercent},
		{name: "prefixes10k_tkey100_k1_depth8_nearroot_broad50_pathscope_group00000", records: 10_000, tagsPerKey: 100, keys: 1, depth: 8, placement: nearRoot, selectivity: fiftyPercent, pathScope: "group00000"},
		{name: "prefixes100k_tkey100k_k1_depth1_dense_broad50_pathscope_group00000", records: 100_000, tagsPerKey: 100_000, keys: 1, depth: 1, placement: nearRoot, selectivity: fiftyPercent, pathScope: "group00000"},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			store, ids := newQueryBenchmarkStore(b, fixture)
			defer store.Close()

			base := storage.PathQuery{
				Filter: storage.PathFilter{StorageIDs: ids, Descending: fixture.descending},
				Limit:  50,
			}
			if fixture.pathScope != "" {
				pathScope := fixture.pathScope
				base.Filter.Path = &pathScope
			}
			b.Run("untagged_page", func(b *testing.B) {
				benchmarkPathQuery(b, store, base)
			})

			filtered := base
			filtered.Tags = fixture.filter()
			b.Run("filter_page", func(b *testing.B) {
				benchmarkPathQuery(b, store, filtered)
			})

			if fixture.pathScope != "" {
				benchmarkScopedQueryWork(b, store, ids[0], filtered)
			}

			filtered.IncludeTags = true
			b.Run("filter_page_provenance", func(b *testing.B) {
				benchmarkPathQuery(b, store, filtered)
			})
		})
	}
}

type tagPlacement string

const (
	nearRoot     tagPlacement = "nearroot"
	deepAncestor tagPlacement = "deep"
)

type tagSelectivity int

const (
	onePercent   tagSelectivity = 1
	tenPercent   tagSelectivity = 10
	fiftyPercent tagSelectivity = 50
)

type queryBenchmarkFixture struct {
	name        string
	records     int
	tagsPerKey  int
	keys        int
	depth       int
	placement   tagPlacement
	selectivity tagSelectivity
	descending  bool
	storages    int
	pathScope   string
}

func (fixture queryBenchmarkFixture) filter() map[string][]string {
	result := make(map[string][]string, fixture.keys)
	for index := 0; index < fixture.keys; index++ {
		result[fmt.Sprintf("cohort%d", index)] = []string{"selected"}
	}
	return result
}

func (fixture queryBenchmarkFixture) storageCount() int {
	if fixture.storages == 0 {
		return 1
	}
	return fixture.storages
}

func (fixture queryBenchmarkFixture) selected(anchor, anchors int) string {
	if anchor*100 < anchors*int(fixture.selectivity) {
		return "selected"
	}
	return "other"
}

func (fixture queryBenchmarkFixture) anchorPath(_ int, anchor int) string {
	path := fmt.Sprintf("group%05d", anchor)
	if fixture.placement == nearRoot {
		return path
	}
	for level := 2; level < fixture.depth; level++ {
		path += fmt.Sprintf("/level%02d-%05d", level, anchor)
	}
	return path
}

func (fixture queryBenchmarkFixture) childPath(storage, anchor, child int) string {
	path := fixture.anchorPath(storage, anchor)
	if fixture.placement == nearRoot {
		for level := 2; level < fixture.depth; level++ {
			path += fmt.Sprintf("/level%02d-%05d", level, child)
		}
	}
	return fmt.Sprintf("%s/leaf%06d", path, child)
}

func newQueryBenchmarkStore(b testing.TB, fixture queryBenchmarkFixture) (*Store, []extid.StorageID) {
	b.Helper()

	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(b.TempDir(), "varve.db"))
	if err != nil {
		b.Fatal(err)
	}
	now := time.Date(2026, 8, 14, 0, 0, 0, 0, time.UTC)
	storageCount := fixture.storageCount()
	pathsPerStorage := fixture.records / storageCount
	tagsPerKeyPerStorage := fixture.tagsPerKey / storageCount
	ids := make([]extid.StorageID, 0, storageCount)
	for index := 0; index < storageCount; index++ {
		disk := testtemp.NewDisk(b)
		locator := disk.Address.String()
		id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{byte(index + 1)}}}
		if _, _, err := store.CreateFilesystem(ctx, storage.FilesystemRecord{
			ID:              id.Payload,
			Slug:            new(fmt.Sprintf("benchmark-%d", index)),
			DeclaredLocator: locator,
			CurrentLocator:  locator,
			CreatedAt:       now,
			UpdatedAt:       now,
		}, testOwnMachine); err != nil {
			b.Fatal(err)
		}
		ids = append(ids, id)
	}

	// Use the supported atomic batch so fixture creation follows registration
	// semantics without a durable transaction for every benchmark row.
	for storageIndex, id := range ids {
		writes := make([]storage.RegistrationWrite, 0, pathsPerStorage)
		for anchor := 0; anchor < tagsPerKeyPerStorage; anchor++ {
			tags := make(map[string]string, fixture.keys)
			for key := 0; key < fixture.keys; key++ {
				tags[fmt.Sprintf("cohort%d", key)] = fixture.selected(anchor, tagsPerKeyPerStorage)
			}
			writes = append(writes, storage.RegistrationWrite{
				Path:  fixture.anchorPath(storageIndex, anchor),
				Input: storage.RegisterPathInput{Tags: tags},
			})
		}
		for index := tagsPerKeyPerStorage; index < pathsPerStorage; index++ {
			anchor := index % tagsPerKeyPerStorage
			writes = append(writes, storage.RegistrationWrite{Path: fixture.childPath(storageIndex, anchor, index)})
		}
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, now); err != nil {
			b.Fatal(err)
		}
	}

	return store, ids
}

func benchmarkPathQuery(b *testing.B, store *Store, request storage.PathQuery) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		result, err := store.QueryPaths(context.Background(), request)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(result.Total), "matches/op")
	}
}

// benchmarkScopedQueryWork separates the two selection costs for scoped fixtures.
// Preload includes requested-key assignments needed by the scoped candidates.
func benchmarkScopedQueryWork(b *testing.B, store *Store, id extid.StorageID, request storage.PathQuery) {
	b.Helper()

	ctx := context.Background()
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	pk, err := getStoragePK(ctx, sqlcgen.New(tx), id)
	if err != nil {
		b.Fatal(err)
	}
	keys := loadedTagKeys(request)
	b.Run("filter_tag_preload", func(b *testing.B) {
		b.ReportAllocs()
		var direct directTagIndex
		b.ResetTimer()
		for iteration := 0; iteration < b.N; iteration++ {
			direct, err = loadFilterTags(ctx, tx, selectedStorage{StoragePK: pk, ID: id}, keys, request.Filter.Path)
			if err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
		var count int
		for _, tags := range direct {
			count += len(tags)
		}
		b.ReportMetric(float64(count), "tags/op")
	})

	b.Run("scope_candidate_scan", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for iteration := 0; iteration < b.N; iteration++ {
			rows, err := candidatePathCursor(ctx, tx, selectedStorage{StoragePK: pk, ID: id}, request.Filter, candidateColumns{condition: request.Filter.Condition})
			if err != nil {
				b.Fatal(err)
			}
			count := 0
			for rows.Next() {
				var path string
				if err := rows.Scan(&path); err != nil {
					_ = rows.Close()
					b.Fatal(err)
				}
				count++
			}
			if err := rows.Err(); err != nil {
				b.Fatal(err)
			}
			if err := rows.Close(); err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(count), "paths/op")
		}
	})
}

func TestQueryBenchmarkFixture(t *testing.T) {
	fixture := queryBenchmarkFixture{records: 12, tagsPerKey: 2, keys: 1, depth: 3, placement: nearRoot, selectivity: fiftyPercent}
	store, ids := newQueryBenchmarkStore(t, fixture)
	defer store.Close()

	ctx := context.Background()
	if _, err := store.PatchTags(ctx, ids[0].Owner(), "", map[string]string{"cohort0": "selected"}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	result, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: ids},
		Tags:   fixture.filter(), Limit: 50, IncludeTags: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Root plus six paths below group00000 match. The other group's direct
	// override must hide the root's selected value on itself and its children.
	if result.Total != 7 || len(result.Records) != 7 {
		t.Fatalf("filtered population = %d (%d records), want 7", result.Total, len(result.Records))
	}
	for _, record := range result.Records {
		if strings.HasSuffix(record.Path, "/") {
			t.Fatalf("noncanonical Filesystem fixture path %q", record.Path)
		}
	}

	// This scope has no row of its own; its leaf inherits from above the scope.
	scope := "group00000/level02-00002"
	result, err = store.QueryPaths(ctx, storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: ids, Path: &scope},
		Tags:   fixture.filter(), Limit: 50, IncludeTags: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 1 || len(result.Records) != 1 || result.Records[0].Path != scope+"/leaf000002" {
		t.Fatalf("scoped inherited result = %+v", result)
	}
	tags := result.Tags[ids[0].String()]
	if len(tags) != 2 || tags[0].Path != "" || tags[1].Path != "group00000" || tags[1].Value != "selected" {
		t.Fatalf("scoped provenance = %+v", tags)
	}
}

// BenchmarkQueryPathsRuns times one page of a query by each filter, sort
// and grouping alone, C01 to C18, and by sorts and conditions combined,
// X1 to X9, over a record of VARVE_BENCH_PATHS paths, as 100000: 50
// project folders tagged with one of 20 pipelines, and runs of 40 paths
// below them, each run tagged with its outcome and holding 39 tasks, each
// tagged with its kind and carrying a cpu attribute. VARVE_BENCH_DIR keeps
// the record between runs; it is built on the first.
func BenchmarkQueryPathsRuns(b *testing.B) {
	count, _ := strconv.Atoi(os.Getenv("VARVE_BENCH_PATHS"))
	if count == 0 {
		b.Skip("VARVE_BENCH_PATHS is the number of paths to time queries over, as 100000")
	}
	directory := os.Getenv("VARVE_BENCH_DIR")
	if directory == "" {
		directory = b.TempDir()
	}
	store, id := openRunsBenchmarkStore(b, filepath.Join(directory, fmt.Sprintf("varve-%d.db", count)), count)
	defer store.Close()

	condition := func(text string) storage.PathCondition {
		query, err := pathquery.Parse(text, time.Now())
		if err != nil || query.Condition == nil {
			b.Fatalf("condition %q: %v", text, err)
		}
		return query.Condition
	}
	tags := func(key, value string) map[string][]string { return map[string][]string{key: {value}} }
	cpu := storage.PathQuery{SortField: storage.PathQuerySortAttribute, SortKey: "cpu"}
	for _, test := range []struct {
		name  string
		query storage.PathQuery
	}{
		{"C01_path_order", storage.PathQuery{}},
		{"C02_sort_registered_at", storage.PathQuery{SortField: storage.PathQuerySortRegisteredAt}},
		{"C03_sort_attribute", cpu},
		{"C04_tag_sparse", storage.PathQuery{Tags: tags("pipeline", "pipe03")}},
		{"C05_tag_runs", storage.PathQuery{Tags: tags("outcome", "failed")}},
		{"C06_tag_dense", storage.PathQuery{Tags: tags("kind", "task")}},
		{"C07_tag_runs_sort_attribute", storage.PathQuery{Tags: tags("outcome", "failed"), SortField: cpu.SortField, SortKey: cpu.SortKey}},
		{"C08_tag_dense_sort_attribute", storage.PathQuery{Tags: tags("kind", "task"), SortField: cpu.SortField, SortKey: cpu.SortKey}},
		{"C09_tag_missing", storage.PathQuery{Filter: storage.PathFilter{TagsMissing: []string{"outcome"}}}},
		{"C10_direct_tag", storage.PathQuery{Filter: storage.PathFilter{DirectTags: tags("kind", "file")}}},
		{"C11_condition_attribute", storage.PathQuery{Filter: storage.PathFilter{Condition: condition("@cpu:>90")}}},
		{"C12_condition_path", storage.PathQuery{Filter: storage.PathFilter{Condition: condition("path:*/w/t07")}}},
		{"C13_condition_not_tag", storage.PathQuery{Filter: storage.PathFilter{Condition: condition("-outcome:ok")}}},
		{"C14_term", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"t07"}}}},
		{"C15_groups", storage.PathQuery{GroupKeys: []string{"outcome"}, GroupRecordOnly: true, SkipItems: true}},
		{"C16_groups_attribute", storage.PathQuery{GroupKeys: []string{"outcome"}, GroupAttributes: []string{"cpu"}, GroupRecordOnly: true, SkipItems: true}},
		{"C17_summary_tag_sparse", storage.PathQuery{Tags: tags("pipeline", "pipe03"), Summary: true, GroupRecordOnly: true, SkipItems: true}},
		{"C18_groups_dense", storage.PathQuery{GroupKeys: []string{"kind"}, GroupRecordOnly: true, SkipItems: true}},
		// A filter by tag under each other sort, the sorts by tag, a
		// condition that joins an attribute to a tag or a path, and a
		// filtered view.
		{"X1_tag_runs_sort_registered_at", storage.PathQuery{Tags: tags("outcome", "failed"), SortField: storage.PathQuerySortRegisteredAt}},
		{"X2_tag_dense_sort_files", storage.PathQuery{Tags: tags("kind", "task"), SortField: storage.PathQuerySortFileCount}},
		{"X3_sort_tag_runs", storage.PathQuery{SortField: storage.PathQuerySortTag, SortKey: "outcome"}},
		{"X4_sort_tag_sparse", storage.PathQuery{SortField: storage.PathQuerySortTag, SortKey: "pipeline"}},
		{"X5_tag_runs_sort_tag_dense", storage.PathQuery{Tags: tags("outcome", "failed"), SortField: storage.PathQuerySortTag, SortKey: "kind"}},
		{"X6_condition_attribute_or", storage.PathQuery{Filter: storage.PathFilter{Condition: condition("@cpu:>90 OR outcome:cancelled")}}},
		{"X7_condition_attribute_and_tag", storage.PathQuery{Filter: storage.PathFilter{Condition: condition("@cpu:>90 (outcome:failed OR path:*t07)")}}},
		{"X8_tag_sparse_sort_attribute", storage.PathQuery{Tags: tags("pipeline", "pipe03"), SortField: cpu.SortField, SortKey: cpu.SortKey}},
		{"X9_view_tag_dense", storage.PathQuery{Tags: tags("kind", "task"), GroupKeys: []string{"outcome"}, Summary: true, GroupRecordOnly: true, ListAttributeKeys: true}},
	} {
		b.Run(test.name, func(b *testing.B) {
			query := test.query
			query.Filter.StorageIDs = []extid.StorageID{id}
			query.Limit = 50
			benchmarkPathQuery(b, store, query)
		})
	}
}

// openRunsBenchmarkStore opens the record at path, building it first when
// it has no paths.
func openRunsBenchmarkStore(b *testing.B, path string, count int) (*Store, extid.StorageID) {
	b.Helper()
	ctx := context.Background()
	store, err := Open(ctx, path)
	if err != nil {
		b.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	var existing int
	if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM paths").Scan(&existing); err != nil {
		b.Fatal(err)
	}
	if existing > 0 {
		return store, id
	}

	now := time.Date(2026, 8, 14, 0, 0, 0, 0, time.UTC)
	disk := testtemp.NewDisk(b)
	locator := disk.Address.String()
	if _, _, err := store.CreateFilesystem(ctx, storage.FilesystemRecord{ID: id.Payload, Slug: new("bench"), DeclaredLocator: locator, CurrentLocator: locator, CreatedAt: now, UpdatedAt: now}, testOwnMachine); err != nil {
		b.Fatal(err)
	}
	const projects, perRun = 50, 40
	writes := make([]storage.RegistrationWrite, 0, 40_000+perRun)
	flush := func() {
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, now); err != nil {
			b.Fatal(err)
		}
		writes = writes[:0]
	}
	for project := range projects {
		writes = append(writes, storage.RegistrationWrite{Path: fmt.Sprintf("p%03d", project), Input: storage.RegisterPathInput{Tags: map[string]string{"pipeline": fmt.Sprintf("pipe%02d", project%20)}}})
	}
	for run := range count / perRun {
		outcome := "ok"
		switch {
		case run%20 == 0:
			outcome = "cancelled"
		case run%20 < 4:
			outcome = "failed"
		}
		runPath := fmt.Sprintf("p%03d/r%06d", run%projects, run)
		writes = append(writes, storage.RegistrationWrite{Path: runPath, Input: storage.RegisterPathInput{Tags: map[string]string{"outcome": outcome}}})
		for task := 1; task < perRun; task++ {
			kind := "task"
			if task%4 == 0 {
				kind = "file"
			}
			attributes := map[string]storage.AttributeValue{"cpu": float64((run*31+task*17)%1000) / 10}
			if task%10 == 0 {
				attributes["exit"] = float64(137)
			}
			writes = append(writes, storage.RegistrationWrite{Path: fmt.Sprintf("%s/w/t%02d", runPath, task), Input: storage.RegisterPathInput{Tags: map[string]string{"kind": kind}, Attributes: attributes}})
		}
		if len(writes) >= 40_000 {
			flush()
		}
	}
	flush()
	if _, err := store.db.ExecContext(ctx, "ANALYZE"); err != nil {
		b.Fatal(err)
	}

	return store, id
}
