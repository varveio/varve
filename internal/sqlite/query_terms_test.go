// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryTermsMatchSearchFieldsOnEverySelectionPath(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

	for _, path := range []string{"by-path-march", "by-description", "by-tag", "by-attribute-key", "by-attribute-value", "by-number", "by-tag-key", "inherits/child"} {
		if _, err := store.RegisterPath(ctx, id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.SetDescription(ctx, id.Owner(), "by-description", "MARCH 100% done", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "by-tag", map[string]string{"note": "march"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, id, "by-attribute-key", map[string]storage.AttributeValue{"march_run": true}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, id, "by-attribute-value", map[string]storage.AttributeValue{"month": "march"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, id, "by-number", map[string]storage.AttributeValue{"count": 3}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "by-tag-key", map[string]string{"march": "yes"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, id.Owner(), "inherits", map[string]string{"note": "march"}, now); err != nil {
		t.Fatal(err)
	}

	query := func(t *testing.T, filter storage.PathFilter, field storage.PathQuerySortField) []string {
		t.Helper()
		return queryRows(t, store, storage.PathQuery{Filter: filter, SortField: field})
	}

	// Inherited tag values, tag keys, and number attributes never match; the
	// inherits row matches only through its own direct tag value.
	matched := []string{"by-attribute-key", "by-attribute-value", "by-description", "by-path-march", "by-tag", "inherits"}
	if got := query(t, storage.PathFilter{Terms: []string{"march"}}, ""); !reflect.DeepEqual(got, matched) {
		t.Fatalf("path order = %q, want %q", got, matched)
	}

	tagged := storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"by-"}}, Tags: map[string][]string{"note": {"march"}}}
	if got, want := queryRows(t, store, tagged), []string{"by-tag"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tag-filtered = %q, want %q", got, want)
	}

	if got := query(t, storage.PathFilter{Terms: []string{"march"}}, storage.PathQuerySortSize); len(got) != len(matched) {
		t.Fatalf("size sort = %q, want the %d matched rows", got, len(matched))
	}

	if got, want := query(t, storage.PathFilter{Terms: []string{"march", "100%"}}, ""), []string{"by-description"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("every term must match = %q, want %q", got, want)
	}
	if got := query(t, storage.PathFilter{Terms: []string{"_"}}, ""); len(got) != 1 || got[0] != "by-attribute-key" {
		t.Fatalf("underscore is literal = %q", got)
	}
}

// TestQueryTermsAgreeWithSearch pins the query filter's hand-composed term
// condition to SearchPathCandidates, which defines the same match in sqlc.
func TestQueryTermsAgreeWithSearch(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	filesystemID := testFilesystem(t, store)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	bucketRecord := storage.BucketRecord{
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
	addTestBucket(t, store, bucketRecord)
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucketRecord.ID}}

	for _, path := range []string{"Runs/March", "runs/april", "plain", "inherits/child"} {
		if _, err := store.RegisterPath(ctx, filesystemID, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RegisterPath(ctx, bucketID, "logs//march_%/", nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "runs/april", `quarterly CAFÉ 100% \done`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, filesystemID.Owner(), "plain", map[string]string{"team": "orbit"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, filesystemID.Owner(), "inherits", map[string]string{"team": "nebula"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, filesystemID, "plain", map[string]storage.AttributeValue{
		"owner":   "marigold",
		"retries": 7,
		"pinned":  true,
	}, now); err != nil {
		t.Fatal(err)
	}

	for _, terms := range [][]string{
		{"march"},
		{"MARCH"},
		{"runs"},
		{"runs", "april"},
		{"quarterly"},
		{"café"},
		{"CAFÉ"},
		{"100%"},
		{`\done`},
		{"_"},
		{"%"},
		{"//"},
		{"orbit"},
		{"team"},
		{"nebula"},
		{"marigold"},
		{"owner"},
		{"7"},
		{"true"},
		{"r"},
		{"absent"},
	} {
		t.Run(strings.Join(terms, " "), func(t *testing.T) {
			searched, err := store.SearchPaths(ctx, storage.PathSearch{Terms: terms, Tags: map[string][]string{}, Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			queried, err := store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{Terms: terms}, Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}

			want := []string{}
			for _, record := range searched.Records {
				want = append(want, record.StorageID.String()+":"+record.Path)
			}
			got := []string{}
			for _, record := range queried.Records {
				got = append(got, record.StorageID.String()+":"+record.Path)
			}
			sort.Strings(want)
			sort.Strings(got)

			if !reflect.DeepEqual(got, want) || queried.Total != int64(len(want)) {
				t.Fatalf("query matched (%d) %q, search matched %q", queried.Total, got, want)
			}
		})
	}
}
