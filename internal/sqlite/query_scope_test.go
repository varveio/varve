// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestScopedEffectiveTagsMatchUnscopedPopulation(t *testing.T) {
	for _, resourceType := range []extid.Type{extid.Filesystem, extid.Bucket} {
		t.Run(fmt.Sprint(resourceType), func(t *testing.T) {
			store := testStore(t)
			ctx := context.Background()
			now := time.Now().UTC()
			id := extid.StorageID{ID: extid.ID{Type: resourceType, Payload: extid.Payload{1}}}
			if resourceType == extid.Filesystem {
				id = testFilesystem(t, store)
			} else {
				addTestBucket(t, store, storage.BucketRecord{
					ID: id.Payload, Slug: "scoped", Provider: storage.BucketProviderS3, Namespace: "aws",
					Name: "scoped", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false),
					CreatedAt: now, UpdatedAt: now,
				})
			}

			paths := map[string]string{
				"": "root", "a": "alpha", "a/b": "beta", "a/b/leaf": "",
				"a/q/leaf": "", "a-b": "punct", "a.": "punct", "a0": "punct", "ab": "punct",
			}
			scopes := []string{"", "a", "a/b", "a/q", "a/b/leaf", "missing"}
			if resourceType == extid.Bucket {
				paths = map[string]string{
					"": "root", "a": "exact", "a/": "alpha", "a/b": "exact", "a/b/c": "",
					"a/b/": "beta", "a/b/leaf": "", "a//": "repeat", "a//leaf": "",
					"a/q/leaf": "", "a-b": "punct", "a.": "punct", "a0": "punct", "ab": "punct",
				}
				scopes = []string{"", "a", "a/", "a/b", "a/b/", "a//", "a/q/", "missing/"}
			}
			for path, value := range paths {
				var tags map[string]string
				if value != "" {
					tags = map[string]string{"project": value}
				}
				if path == "" {
					tags["team"] = "core"
				}
				if _, err := store.RegisterPath(ctx, id, path, tags, now); err != nil {
					t.Fatal(err)
				}
			}

			t.Run("preload_membership", func(t *testing.T) {
				tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback() }()

				resources, err := selectedStorages(ctx, tx, storage.PathFilter{StorageIDs: []extid.StorageID{id}})
				if err != nil {
					t.Fatal(err)
				}
				if len(resources) != 1 {
					t.Fatalf("selected resources = %d, want 1", len(resources))
				}

				scope := "a"
				want := []string{"", "a", "a/b"}
				if resourceType == extid.Bucket {
					scope = "a/"
					want = []string{"", "a/", "a//", "a/b", "a/b/"}
				}
				filter := newEffectiveTagFilter(map[string][]string{"project": {"alpha"}, "team": {"core"}})
				direct, err := loadFilterTags(ctx, tx, resources[0], filter, &scope)
				if err != nil {
					t.Fatal(err)
				}

				got := make([]string, 0, len(direct))
				for path := range direct {
					got = append(got, path)
				}
				slices.Sort(got)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("preloaded paths = %q, want %q", got, want)
				}
			})

			for _, value := range []string{"root", "alpha", "beta", "exact", "repeat", "punct"} {
				filterTags := map[string][]string{"project": {value}, "team": {"core"}}
				base := storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}}, Tags: filterTags, Limit: 100}
				unscoped, err := store.QueryPaths(ctx, base)
				if err != nil {
					t.Fatal(err)
				}
				for _, scope := range scopes {
					t.Run(value+"/"+scope, func(t *testing.T) {
						var want []string
						for _, record := range unscoped.Records {
							if queryTestPathInScope(resourceType, scope, record.Path) {
								want = append(want, record.Path)
							}
						}
						request := base
						request.Filter.Path = &scope
						got, err := store.QueryPaths(ctx, request)
						if err != nil {
							t.Fatal(err)
						}
						var gotPaths []string
						for _, record := range got.Records {
							gotPaths = append(gotPaths, record.Path)
						}
						if got.Total != int64(len(want)) || !reflect.DeepEqual(gotPaths, want) {
							t.Fatalf("scoped population = %q (%d), want %q", gotPaths, got.Total, want)
						}
					})
				}
			}
		})
	}
}

func queryTestPathInScope(resourceType extid.Type, scope, path string) bool {
	if scope == "" || scope == path {
		return true
	}
	if resourceType == extid.Filesystem {
		return strings.HasPrefix(path, scope+"/")
	}
	return strings.HasSuffix(scope, "/") && strings.HasPrefix(path, scope)
}

func TestScopedEffectiveTagsOnDeepSyntheticPath(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	ctx := context.Background()
	now := time.Now().UTC()
	scope := strings.Repeat("a/", 500) + "scope"
	for _, write := range []storage.RegistrationWrite{
		{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"project": "root"}}},
		{Path: "a", Input: storage.RegisterPathInput{Tags: map[string]string{"project": "nearest"}}},
		{Path: scope + "/leaf"},
	} {
		if _, err := store.RegisterPathWithMetadata(ctx, id, write.Path, write.Input, now); err != nil {
			t.Fatal(err)
		}
	}
	result, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Path: &scope},
		Tags:   map[string][]string{"project": {"nearest"}}, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 1 || len(result.Records) != 1 || result.Records[0].Path != scope+"/leaf" {
		t.Fatalf("deep scoped inherited result = %+v", result)
	}
}
