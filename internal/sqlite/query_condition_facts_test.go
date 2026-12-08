// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// TestConditionFactsMatchMembers checks each built-in field read as a
// condition, which Go evaluates, against the same term at the top level,
// which SQL evaluates as a filter member: under OR the two select the
// same paths, and after - the paths the member does not, on a Filesystem
// and a Bucket.
func TestConditionFactsMatchMembers(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	bucket := addTestBucket(t, store, storage.BucketRecord{
		ID: extid.Payload{94}, Slug: "facts", Provider: storage.BucketProviderS3, Namespace: "aws",
		Name: "facts", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false),
		CreatedAt: now, UpdatedAt: now,
	})
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucket.ID}}

	old, recent := now.AddDate(0, -6, 0), now.AddDate(0, 0, -1)
	register := func(id extid.StorageID, path string, registered time.Time, record *storage.ObservationRecord) {
		t.Helper()
		if _, err := store.RegisterPath(ctx, id, path, nil, registered); err != nil {
			t.Fatal(err)
		}
		if record != nil {
			setObservation(t, store, id, path, *record)
		}
	}
	size := int64(2048)
	register(filesystem, "big", old, &storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: filesystemStats(3, 1<<20, &old), ObservedAt: recent})
	register(filesystem, "small", recent, &storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated, Stats: filesystemStats(1, 100, &recent), ObservedAt: old})
	register(filesystem, "file", recent, &storage.ObservationRecord{Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: fileFacts(4096), ObservedAt: recent})
	register(filesystem, "gone", old, &storage.ObservationRecord{Kind: observation.KindAbsent, Coverage: observation.CoverageFull, ObservedAt: recent})
	register(filesystem, "never", now, nil)
	register(bucketID, "logs/", old, &storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 2, Bytes: size, SizeBytes: &size, ModifiedAt: &recent}, ObservedAt: recent})
	register(bucketID, "logs/a", recent, &storage.ObservationRecord{Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 512, SizeBytes: new(int64(512)), ModifiedAt: &old}, ObservedAt: old})
	register(bucketID, "unread/", now, nil)

	paths := func(filter storage.PathFilter) []string {
		t.Helper()
		filter.MatchNoStorage = false
		return rowIdentities(queryRecords(t, store, storage.PathQuery{Filter: filter}))
	}
	every := paths(storage.PathFilter{})
	condition := func(text string) []string {
		t.Helper()
		query, err := pathquery.Parse(text, now)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if query.Condition == nil {
			t.Fatalf("%s lowers to members", text)
		}
		return paths(storage.PathFilter{Condition: query.Condition})
	}

	for _, term := range []string{
		"size:>1K", "size:<=2K", "size:100..1M", "size:*",
		"file_size:>=512", "file_size:<1K", "file_size:*",
		"on_disk:>1K", "on_disk:*",
		"files:1", "files:>=2", "files:*",
		"modified:<now-90d", "modified:>=now-7d", "modified:*",
		"registered:<now-90d", "registered:>=now-1h", "registered:*",
		"refreshed:<now-90d", "refreshed:>=now-7d", "refreshed:*",
		"refresh:never", "refresh:absent", "refresh:truncated", "refresh:full,never",
	} {
		query, err := pathquery.Parse(term, now)
		if err != nil || query.Condition != nil {
			t.Fatalf("%s: %v, %v; want members", term, err, query.Condition)
		}
		member := paths(memberFilter(query))
		if len(member) == 0 || len(member) == len(every) && term != "registered:*" {
			t.Fatalf("%s: the member selects %d of %d paths; the test needs some of them", term, len(member), len(every))
		}

		if got := condition(term + " OR zz:never"); !slices.Equal(got, member) {
			t.Errorf("%s under OR = %q, the member %q", term, got, member)
		}
		if got, want := condition("-"+term), slices.DeleteFunc(slices.Clone(every), func(path string) bool { return slices.Contains(member, path) }); !slices.Equal(got, want) {
			t.Errorf("-%s = %q, want %q", term, got, want)
		}
	}
}

// memberFilter is the filter members a query of built-in terms lowers to,
// as the server sets them.
func memberFilter(query pathquery.Query) storage.PathFilter {
	return storage.PathFilter{
		Observed:       query.Refresh,
		ShownBytes:     query.Size,
		SizeBytes:      query.FileSize,
		AllocatedBytes: query.OnDisk,
		FileCount:      query.Files,
		ModifiedAt:     query.Modified,
		RegisteredAt:   query.Registered,
		ObservedAt:     query.Refreshed,
	}
}

// TestConditionFactsAtTheLatestTime checks times at the last day a query
// takes, 9999-12-31: every time is at or before it and none after, as a
// member, under OR and after -.
func TestConditionFactsAtTheLatestTime(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	filesystem := testFilesystem(t, store)
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	modified := now.AddDate(0, 0, -1)
	// The Filesystem's root is registered too, and so are a and b.
	for _, path := range []string{"a", "b"} {
		if _, err := store.RegisterPath(ctx, filesystem, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	setObservation(t, store, filesystem, "a", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: filesystemStats(1, 100, &modified), ObservedAt: now})

	paths := func(filter storage.PathFilter) []string {
		t.Helper()
		return rowIdentities(queryRecords(t, store, storage.PathQuery{Filter: filter}))
	}
	every := paths(storage.PathFilter{})
	condition := func(text string) []string {
		t.Helper()
		query, err := pathquery.Parse(text, now)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		return paths(storage.PathFilter{Condition: query.Condition})
	}

	for term, matches := range map[string]int{
		"registered:<=9999-12-31":                     3,
		"registered:<=9999-12-31T23:59:59.999999999Z": 3,
		"registered:2026-01-01..9999-12-31":           3,
		"registered:9999-12-31":                       0,
		"registered:>9999-12-31":                      0,
		"registered:>9999-12-31T23:59:59.999999999Z":  0,
		"registered:>=9999-12-31T23:59:59.999999999Z": 0,
		"modified:<=9999-12-31":                       1,
		"refreshed:2026-12-07..9999-12-31":            1,
	} {
		query, err := pathquery.Parse(term, now)
		if err != nil {
			t.Fatalf("%s: %v", term, err)
		}
		member := []string{}
		if !query.MatchesNothing {
			member = paths(memberFilter(query))
		}
		if len(member) != matches {
			t.Errorf("%s as a member = %q, want %d paths", term, member, matches)
		}
		if got := condition(term + " OR zz:never"); !slices.Equal(got, member) {
			t.Errorf("%s under OR = %q, the member %q", term, got, member)
		}
		if got, want := condition("-"+term), slices.DeleteFunc(slices.Clone(every), func(path string) bool { return slices.Contains(member, path) }); !slices.Equal(got, want) {
			t.Errorf("-%s = %q, want %q", term, got, want)
		}
	}
}
