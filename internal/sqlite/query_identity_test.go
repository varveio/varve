// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestQueryPathsUsesBytewiseOrderAcrossCursorPages(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	now := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	for _, path := range []string{"a", "é", "z", "B"} {
		if _, err := store.RegisterPath(context.Background(), id, path, nil, now); err != nil {
			t.Fatal(err)
		}
	}

	query := storage.PathQuery{
		Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}},
		Limit:  3,
	}
	first, err := store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if !first.HasMore || len(first.Records) != 3 {
		t.Fatalf("first page = %#v", first)
	}
	query.AfterStorage = &id
	query.AfterPath = first.Records[len(first.Records)-1].Path
	second, err := store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if second.HasMore {
		t.Fatalf("second page unexpectedly has more rows: %#v", second)
	}

	got := make([]string, 0, len(first.Records)+len(second.Records))
	for _, record := range append(first.Records, second.Records...) {
		got = append(got, record.Path)
	}
	want := []string{"", "B", "a", "z", "é"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paged bytewise order = %q, want %q", got, want)
	}
}
