// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryTermsMatchSearchFieldsOnEverySelectionPath(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

	writes := []storage.RegistrationWrite{
		{Path: "by-path-march"},
		{Path: "by-description", Input: storage.RegisterPathInput{Description: new("MARCH 100% done")}},
		{Path: "by-tag", Input: storage.RegisterPathInput{Tags: map[string]string{"note": "march"}}},
		{Path: "by-attribute-key", Input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"march_run": true}}},
		{Path: "by-attribute-value", Input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"month": "march"}}},
		{Path: "by-number", Input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"count": 3}}},
		{Path: "by-tag-key", Input: storage.RegisterPathInput{Tags: map[string]string{"march": "yes"}}},
		{Path: "inherits", Input: storage.RegisterPathInput{Tags: map[string]string{"note": "march"}}},
		{Path: "inherits/child"},
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, now); err != nil {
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

func TestQueryTermsHandleLiteralsCaseAndAttributeTypes(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	filesystemID := testFilesystem(t, store)
	now := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	bucketRecord := storage.BucketRecord{
		ID:        extid.Payload{2},
		Slug:      "archive",
		Provider:  storage.BucketProviderS3,
		Namespace: "aws",
		Name:      "archive",
		Options:   map[string]string{"region": "us-east-1", "path_style": "false"},
		CreatedAt: now,
		UpdatedAt: now,
	}
	addTestBucket(t, store, bucketRecord)
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: bucketRecord.ID}}

	fsWrites := []storage.RegistrationWrite{
		{Path: "Runs/March"},
		{Path: "runs/april", Input: storage.RegisterPathInput{Description: new(`quarterly CAFÉ 100% \done`)}},
		{Path: "plain", Input: storage.RegisterPathInput{
			Tags: map[string]string{"team": "orbit"},
			Attributes: map[string]storage.AttributeValue{
				"owner":   "marigold",
				"retries": 7,
				"pinned":  true,
			},
		}},
		{Path: "inherits", Input: storage.RegisterPathInput{Tags: map[string]string{"team": "nebula"}}},
		{Path: "inherits/child"},
	}
	if _, err := store.ApplyRegistrationsAtomically(ctx, filesystemID, fsWrites, now); err != nil {
		t.Fatal(err)
	}
	registerTestPath(t, store, bucketID, "logs//march_%/", storage.RegisterPathInput{}, now)

	fs := func(path string) string { return filesystemID.String() + ":" + path }
	bk := func(path string) string { return bucketID.String() + ":" + path }

	for _, tc := range []struct {
		terms []string
		want  []string
	}{
		{[]string{"march"}, []string{bk("logs//march_%/"), fs("Runs/March")}},
		{[]string{"MARCH"}, []string{bk("logs//march_%/"), fs("Runs/March")}},
		{[]string{"runs"}, []string{fs("Runs/March"), fs("runs/april")}},
		{[]string{"runs", "april"}, []string{fs("runs/april")}},
		{[]string{"quarterly"}, []string{fs("runs/april")}},
		{[]string{"café"}, []string{}},
		{[]string{"CAFÉ"}, []string{fs("runs/april")}},
		{[]string{"100%"}, []string{fs("runs/april")}},
		{[]string{`\done`}, []string{fs("runs/april")}},
		{[]string{"_"}, []string{bk("logs//march_%/")}},
		{[]string{"%"}, []string{bk("logs//march_%/"), fs("runs/april")}},
		{[]string{"//"}, []string{bk("logs//march_%/")}},
		{[]string{"orbit"}, []string{fs("plain")}},
		{[]string{"team"}, []string{}},
		{[]string{"nebula"}, []string{fs("inherits")}},
		{[]string{"marigold"}, []string{fs("plain")}},
		{[]string{"owner"}, []string{fs("plain")}},
		{[]string{"7"}, []string{}},
		{[]string{"true"}, []string{}},
		{[]string{"absent"}, []string{}},
	} {
		t.Run(strings.Join(tc.terms, " "), func(t *testing.T) {
			queried, err := store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{Terms: tc.terms}, Limit: 1000})
			if err != nil {
				t.Fatal(err)
			}
			got := []string{}
			for _, record := range queried.Records {
				got = append(got, record.StorageID.String()+":"+record.Path)
			}
			want := append([]string{}, tc.want...)
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) || queried.Total != int64(len(want)) {
				t.Fatalf("query matched (%d) %q, want %q", queried.Total, got, want)
			}
		})
	}
}

func TestQueryPathsRejectsLegacyNULWithoutDisclosure(t *testing.T) {
	for _, test := range []struct {
		name   string
		inject func(context.Context, *Store) error
	}{
		{
			name: "description",
			inject: func(ctx context.Context, store *Store) error {
				_, err := store.db.ExecContext(ctx, `UPDATE paths
SET description = CAST(x'6265666f726500746f70736563726574' AS TEXT)
WHERE path = 'legacy/'`)
				return err
			},
		},
		{
			name: "tag value",
			inject: func(ctx context.Context, store *Store) error {
				_, err := store.db.ExecContext(ctx, `INSERT INTO path_tags (
  path_pk,
  key,
  value
) VALUES ((SELECT p.path_pk FROM paths AS p JOIN storage_resources AS s ON s.storage_pk = p.storage_pk WHERE s.resource_kind = 'filesystem' AND p.path = 'legacy/'), 'legacy', CAST(x'6265666f726500746f70736563726574' AS TEXT))`)
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			store := testStore(t)
			id := testFilesystem(t, store)
			registerTestPath(t, store, id, "legacy/", storage.RegisterPathInput{}, time.Now().UTC())
			if err := test.inject(ctx, store); err != nil {
				t.Fatal(err)
			}

			_, err := store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"before"}}, Limit: 100})
			var portable *apierr.Error
			if !errors.As(err, &portable) || portable.Code() != apierr.CodeInternal {
				t.Fatalf("legacy NUL error = %v", err)
			}
			if len(portable.Details()) != 0 || strings.Contains(portable.Error(), "topsecret") || strings.Contains(portable.Error(), "before") {
				t.Fatalf("legacy NUL error disclosed stored text: %#v", portable)
			}
		})
	}
}
