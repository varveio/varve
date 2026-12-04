// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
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
	filter := newEffectiveTagFilter(request.Tags)
	b.Run("filter_tag_preload", func(b *testing.B) {
		b.ReportAllocs()
		var direct directTagIndex
		b.ResetTimer()
		for iteration := 0; iteration < b.N; iteration++ {
			direct, err = loadFilterTags(ctx, tx, selectedStorage{StoragePK: pk, ID: id}, filter, request.Filter.Path)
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
			rows, err := candidatePathCursor(ctx, tx, selectedStorage{StoragePK: pk, ID: id}, request.Filter)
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
