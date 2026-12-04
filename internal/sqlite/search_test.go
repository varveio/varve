// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestSearchPathsLiteralFieldsScopeFiltersAndOrdering(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	filesystemID := testFilesystem(t, store)
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	bucketRecord := storage.BucketRecord{
		ID:           extid.Payload{2},
		Slug:         "lake",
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
	archiveRecord := bucketRecord
	archiveRecord.ID = extid.Payload{3}
	archiveRecord.Slug = "archive"
	archiveRecord.Name = "archive-two"
	addTestBucket(t, store, archiveRecord)
	archiveID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: archiveRecord.ID}}

	for _, path := range []string{"March/", "core/", "override/", "tie/"} {
		if _, err := store.RegisterPath(ctx, filesystemID, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RegisterPath(ctx, bucketID, "tie/", nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegisterPath(ctx, archiveID, "tie/", nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "March/", `benchmark CAFÉ literal %_\`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, filesystemID.Owner(), "March/", map[string]string{"note": "march marker"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, filesystemID, "March/", map[string]storage.AttributeValue{
		"alpha": "attribute datum",
		"zeta":  42,
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPathAttributes(ctx, filesystemID, "", map[string]storage.AttributeValue{"parent": "inherited attribute"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "metadata/", "metadata-only", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, filesystemID.Owner(), "", map[string]string{"team": "core", "inherited": "secret"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "core/", "needle", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "override/", "needle", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, filesystemID.Owner(), "override/", map[string]string{"team": "edge"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, filesystemID.Owner(), "tie/", "tie-match", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, bucketID.Owner(), "tie/", "tie-match", now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetDescription(ctx, archiveID.Owner(), "tie/", "tie-match", now); err != nil {
		t.Fatal(err)
	}

	beforePaths, beforeTags := searchRowCounts(t, store)
	matched, err := store.SearchPaths(ctx, storage.PathSearch{
		Terms: []string{"march", "benchmark"},
		Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if matched.Total != 1 || len(matched.Records) != 1 || matched.Records[0].Path != "March/" {
		t.Fatalf("split-field search = %#v", matched)
	}
	wantFields := []storage.SearchMatchedField{
		storage.SearchMatchedPath,
		storage.SearchMatchedDescription,
		storage.SearchMatchedTagValue,
	}
	if !reflect.DeepEqual(matched.Records[0].MatchedFields, wantFields) {
		t.Fatalf("matched fields = %v, want %v", matched.Records[0].MatchedFields, wantFields)
	}
	attribute, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"datum", "alpha"}, Limit: 100})
	if err != nil || attribute.Total != 1 || len(attribute.Records) != 1 || attribute.Records[0].Path != "March/" {
		t.Fatalf("attribute key/value search = (%#v, %v)", attribute, err)
	}
	if got, want := attribute.Records[0].MatchedFields, []storage.SearchMatchedField{storage.SearchMatchedAttribute}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attribute matched fields = %v, want %v", got, want)
	}
	if got, want := attribute.Records[0].MatchedKeys, []string{"alpha"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("attribute matched keys = %v, want %v", got, want)
	}
	if attribute.Records[0].Attributes["alpha"] != "attribute datum" {
		t.Fatalf("search attributes = %#v", attribute.Records[0].Attributes)
	}
	mixedMetadata, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"march marker", "datum"}, Limit: 100})
	if err != nil || mixedMetadata.Total != 1 || len(mixedMetadata.Records) != 1 {
		t.Fatalf("mixed tag/attribute search = (%#v, %v)", mixedMetadata, err)
	}
	if got, want := mixedMetadata.Records[0].MatchedFields, []storage.SearchMatchedField{storage.SearchMatchedTagValue, storage.SearchMatchedAttribute}; !reflect.DeepEqual(got, want) {
		t.Fatalf("mixed matched fields = %v, want %v", got, want)
	}
	if got, want := mixedMetadata.Records[0].MatchedKeys, []string{"alpha"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("mixed matched keys = %v, want %v", got, want)
	}
	for _, term := range []string{"42"} {
		result, searchErr := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{term}, Limit: 100})
		if searchErr != nil || result.Total != 0 {
			t.Fatalf("non-string attribute %q search = (%#v, %v)", term, result, searchErr)
		}
	}
	direct, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"inherited attribute"}, Limit: 100})
	if err != nil || direct.Total != 1 || direct.Records[0].Path != "" {
		t.Fatalf("direct-only attribute search = (%#v, %v)", direct, err)
	}
	missingTerm, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"march", "missing"}, Limit: 100})
	if err != nil || missingTerm.Total != 0 {
		t.Fatalf("missing AND term search = (%#v, %v)", missingTerm, err)
	}

	for _, term := range []string{"%", "_", `\`} {
		literal, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{term}, Limit: 100})
		if err != nil || literal.Total != 1 || literal.Records[0].Path != "March/" {
			t.Fatalf("literal %q search = (%#v, %v)", term, literal, err)
		}
	}
	nonASCII, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"café"}, Limit: 100})
	if err != nil || nonASCII.Total != 0 {
		t.Fatalf("non-ASCII folding search = (%#v, %v)", nonASCII, err)
	}
	inherited, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"secret"}, Limit: 100})
	if err != nil || inherited.Total != 1 || inherited.Records[0].Path != "" {
		t.Fatalf("direct root metadata search = (%#v, %v)", inherited, err)
	}
	for _, excluded := range []string{"team", "work"} {
		result, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{excluded}, Limit: 100})
		if err != nil || result.Total != 0 {
			t.Fatalf("excluded %q field search = (%#v, %v)", excluded, result, err)
		}
	}

	registered, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"metadata-only"}, Limit: 100})
	if err != nil || registered.Total != 1 || registered.Records[0].Path != "metadata/" {
		t.Fatalf("registered search = (%#v, %v)", registered, err)
	}

	filtered, err := store.SearchPaths(ctx, storage.PathSearch{
		Terms: []string{"needle"},
		Tags:  map[string][]string{"team": {"core"}},
		Limit: 100,
	})
	if err != nil || filtered.Total != 1 || len(filtered.Records) != 1 || filtered.Records[0].Path != "core/" {
		t.Fatalf("effective-filter search = (%#v, %v)", filtered, err)
	}
	filteredOR, err := store.SearchPaths(ctx, storage.PathSearch{
		Terms: []string{"needle"},
		Tags: map[string][]string{
			"team":      {"core", "edge"},
			"inherited": {"secret"},
		},
		Limit: 100,
	})
	if err != nil || filteredOR.Total != 2 {
		t.Fatalf("effective-filter OR/AND search = (%#v, %v)", filteredOR, err)
	}
	missingFilter, err := store.SearchPaths(ctx, storage.PathSearch{
		Terms: []string{"needle"},
		Tags:  map[string][]string{"missing": {"value"}},
		Limit: 100,
	})
	if err != nil || missingFilter.Total != 0 {
		t.Fatalf("missing effective-filter key search = (%#v, %v)", missingFilter, err)
	}
	resolved := matched.Tags[filesystemID.String()]
	if len(resolved) == 0 {
		t.Fatal("search omitted ancestor tags needed for effective projection")
	}

	limited, err := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"tie-match"}, Limit: 2})
	if err != nil || limited.Total != 3 || len(limited.Records) != 2 {
		t.Fatalf("limited search = (%#v, %v)", limited, err)
	}
	if limited.Records[0].StorageID != archiveID.Owner() || *limited.Records[0].StorageSlug != "archive" || limited.Records[0].Path != "tie/" {
		t.Fatalf("slug ordering = %#v", limited.Records[0])
	}
	if limited.Records[1].StorageID != bucketID.Owner() || *limited.Records[1].StorageSlug != "lake" || limited.Records[1].Path != "tie/" {
		t.Fatalf("second slug ordering = %#v", limited.Records[1])
	}
	afterPaths, afterTags := searchRowCounts(t, store)
	if beforePaths != afterPaths || beforeTags != afterTags {
		t.Fatalf("search mutated rows: before (%d, %d), after (%d, %d)", beforePaths, beforeTags, afterPaths, afterTags)
	}
}

func TestSearchPathsRejectsLegacyNULWithoutDisclosure(t *testing.T) {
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
  storage_pk,
  path,
  key,
  value
) VALUES ((SELECT storage_pk FROM storage_resources WHERE resource_kind = 'filesystem'), 'legacy/', 'legacy', CAST(x'6265666f726500746f70736563726574' AS TEXT))`)
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			store := testStore(t)
			id := testFilesystem(t, store)
			if _, err := store.RegisterPath(ctx, id, "legacy/", nil, time.Now().UTC()); err != nil {
				t.Fatal(err)
			}
			if err := test.inject(ctx, store); err != nil {
				t.Fatal(err)
			}

			_, searchErr := store.SearchPaths(ctx, storage.PathSearch{Terms: []string{"before"}, Limit: 100})
			_, queryErr := store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"before"}}, Limit: 100})
			for _, err := range []error{searchErr, queryErr} {
				var portable *apierr.Error
				if !errors.As(err, &portable) || portable.Code() != apierr.CodeInternal {
					t.Fatalf("legacy NUL error = %v", err)
				}
				if len(portable.Details()) != 0 || strings.Contains(portable.Error(), "topsecret") || strings.Contains(portable.Error(), "before") {
					t.Fatalf("legacy NUL error disclosed stored text: %#v", portable)
				}
			}
		})
	}
}

func searchRowCounts(t *testing.T, store *Store) (int, int) {
	t.Helper()
	var records, tags int
	if err := store.db.QueryRow("SELECT count(*) FROM paths").Scan(&records); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM path_tags").Scan(&tags); err != nil {
		t.Fatal(err)
	}

	return records, tags
}
