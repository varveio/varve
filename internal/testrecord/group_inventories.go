// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// testGroupsInventoryInUse reads the inventories in use that a grouped query
// and a summary answer (storage.PathQueryResult.InventoryInUse) while versions
// of a storage's inventory are published. The handle is of the version then in
// use, with that version's coverage (storage.InventoryHandleRecord.Coverage).
// It has neither the coverage of the version before nor that of pool's
// inventory, whose first manifest is the same. A storage with no inventory in
// use has none.
//
// Of a Bucket, the own totals counted from a version are truncated where that
// version's listing left something out (storage.GroupOwn.Truncated).
func testGroupsInventoryInUse(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		add  func(r *record) extid.StorageID
		path string
		kind observation.Kind
	}{
		{"Bucket", func(r *record) extid.StorageID { return r.addBucket(r.gcsBucket("lake", "lake")) }, "runs/", observation.KindPrefix},
		{"Filesystem", func(r *record) extid.StorageID { return r.addFilesystem("file:///mnt/a", nil) }, "runs", observation.KindDirectory},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			v := versionRecordOf(r, test.add(r), test.path)
			pool := versionRecordOf(r, r.addBucket(r.gcsBucket("pool", "pool")), "runs/")
			r.external(r.addBucket(r.gcsBucket("unused", "unused")), "gs://inventories/unused", 1, 2)

			v.wantGrouped("before a version", v.first, storage.InventoryCoverageFull, pool)
			current := v.first
			for _, next := range []struct {
				n        int
				coverage storage.InventoryCoverage
			}{{2, storage.InventoryCoverageTruncated}, {3, storage.InventoryCoverageFull}} {
				update := v.update(current, manifest(next.n), 3, 10*next.n)
				seen := subtree(test.kind, 10*next.n, 3, 30, nil, 1)
				update.Coverage, update.Read.Path = next.coverage, test.path
				update.Read.Captured = map[string]bool{test.path: true}
				update.Read.Found = map[string]storage.ObservationRecord{test.path: seen}
				update.Ancestors = []storage.AncestorObservation{{Path: "", Record: seen}}
				if _, err := r.store.PublishInventoryVersion(r.ctx(), v.lake, update); err != nil {
					t.Fatalf("PublishInventoryVersion of manifest %d = %v", next.n, err)
				}
				current.ManifestSHA256 = manifest(next.n)
				v.wantGrouped("after a "+string(next.coverage)+" version", current, next.coverage, pool)
			}
		})
	}
}

// wantGrouped fails the test unless a grouped query and a summary answer lake's
// inventory in use at version with coverage, pool's at its first, full, and no
// other. It then counts a Bucket's figures, and checks what their own totals
// say of that coverage.
func (v versionRecord) wantGrouped(when string, version storage.InventoryVersion, coverage storage.InventoryCoverage, pool versionRecord) {
	v.t.Helper()
	type inUse struct {
		storage.InventoryVersion
		coverage storage.InventoryCoverage
	}
	want := map[extid.StorageID]inUse{v.lake: {version, coverage}, pool.lake: {pool.first, storage.InventoryCoverageFull}}
	queries := map[string]storage.PathQuery{
		"grouped": {GroupKeys: []string{"team"}, Limit: 10},
		"summary": {Summary: true, SkipItems: true},
	}
	read := func(name string) map[extid.StorageID]storage.GroupInventory {
		v.t.Helper()
		result, err := v.store.QueryPaths(v.ctx(), queries[name])
		if err != nil {
			v.t.Fatalf("QueryPaths, %s, %s = %v", name, when, err)
		}
		return result.InventoryInUse
	}
	for name := range queries {
		got := map[extid.StorageID]inUse{}
		for id, inventory := range read(name) {
			handle := inventory.Handle
			if handle.InventoryID == nil {
				v.t.Fatalf("QueryPaths, %s, %s: the handle of %s names no inventory", name, when, id)
			}
			got[id] = inUse{storage.InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}, handle.Coverage}
		}
		if !same(got, want) {
			v.t.Errorf("QueryPaths, %s, %s: inventories in use = %+v, want %+v", name, when, got, want)
		}
	}
	if v.lake.Type != extid.Bucket {
		return
	}

	figuresRecord{record: v.record, lake: v.lake}.publish()
	for name := range queries {
		own := read(name)[v.lake].Own["runs/"]
		if own == nil || own.Truncated != (coverage != storage.InventoryCoverageFull) {
			v.t.Errorf("QueryPaths, %s, %s: own totals of runs/ = %s, want them counted from a %s listing", name, when, format(own), coverage)
		}
	}
}
