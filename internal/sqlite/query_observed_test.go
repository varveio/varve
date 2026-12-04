// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryObservedAndMissingTagsOnEverySelectionPath(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

	for _, path := range []string{"never", "absent", "truncated", "full", "team-only", "tagged/child"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	setObservation(t, store, id, "absent", storage.ObservationRecord{
		Kind: observation.KindAbsent, Coverage: observation.CoverageFull, ObservedAt: now,
	})
	setObservation(t, store, id, "truncated", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated, Stats: filesystemStats(1, 10, nil), ObservedAt: now,
	})
	setObservation(t, store, id, "full", storage.ObservationRecord{
		Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: filesystemStats(2, 20, nil), ObservedAt: now,
	})
	if _, err := store.PatchTags(ctx, id.Owner(), "full", map[string]string{"project": "alpha", "team": "core"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "tagged", map[string]string{"project": "beta"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "team-only", map[string]string{"team": "edge"}, now); err != nil {
		t.Fatal(err)
	}

	observed := func(states ...storage.ObservedState) []storage.ObservedState { return states }

	for _, test := range []struct {
		name   string
		filter storage.PathFilter
		tags   map[string][]string
		want   []string
	}{
		// The empty-path root row is registered and never observed.
		{name: "never", filter: storage.PathFilter{Observed: observed(storage.ObservedNever)}, want: []string{"", "never", "tagged", "tagged/child", "team-only"}},
		{name: "absent", filter: storage.PathFilter{Observed: observed(storage.ObservedAbsent)}, want: []string{"absent"}},
		{name: "truncated or full", filter: storage.PathFilter{Observed: observed(storage.ObservedTruncated, storage.ObservedFull)}, want: []string{"full", "truncated"}},
		// An inherited value counts as tagged.
		{name: "missing project", filter: storage.PathFilter{TagsMissing: []string{"project"}}, want: []string{"", "absent", "never", "team-only", "truncated"}},
		{name: "missing both", filter: storage.PathFilter{TagsMissing: []string{"project", "team"}}, want: []string{"", "absent", "never", "truncated"}},
		{name: "missing team then project", filter: storage.PathFilter{TagsMissing: []string{"team", "project"}}, want: []string{"", "absent", "never", "truncated"}},
		{name: "missing and observed", filter: storage.PathFilter{TagsMissing: []string{"project"}, Observed: observed(storage.ObservedNever)}, want: []string{"", "never", "team-only"}},
		{name: "with a tag filter", filter: storage.PathFilter{Observed: observed(storage.ObservedNever)}, tags: map[string][]string{"project": {"beta"}}, want: []string{"tagged", "tagged/child"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := queryRows(t, store, storage.PathQuery{Filter: test.filter, Tags: test.tags}); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("path order = %q, want %q", got, test.want)
			}
			sizeSort := storage.PathQuery{Filter: test.filter, Tags: test.tags, SortField: storage.PathQuerySortSize}
			if got := queryRows(t, store, sizeSort); len(got) != len(test.want) {
				t.Fatalf("size sort = %q, want the %d rows %q", got, len(test.want), test.want)
			}
		})
	}
}

func TestQueryMissingTagsFollowsBucketAncestry(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{
		ID:           extid.Payload{2},
		Slug:         "archive",
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "archive",
		Region:       stringPointer("us-east-1"),
		UsePathStyle: boolPointer(false),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	for _, path := range []string{"logs/", "logs/a", "logsx", "logs"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "logs/", map[string]string{"project": "alpha"}, now); err != nil {
		t.Fatal(err)
	}

	got := queryRows(t, store, storage.PathQuery{Filter: storage.PathFilter{TagsMissing: []string{"project"}}})

	// Bucket ancestry keeps literal delimiter spelling: "logs/" covers "logs/a"
	// but neither "logs" nor "logsx".
	if want := []string{"", "logs", "logsx"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("missing project = %q, want %q", got, want)
	}
}
