// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestQueryRegisteredAtCursorPaginatesTiedTimestamps(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	tie := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	low := createRegisteredAtFilesystem(t, store, 21, "low", tie.Add(-time.Hour))
	high := createRegisteredAtFilesystem(t, store, 22, "high", tie.Add(-time.Hour))
	for _, id := range []extid.StorageID{high, low} {
		for _, path := range []string{"b", "a"} {
			if _, err := store.RegisterPath(ctx, id, path, nil, tie); err != nil {
				t.Fatal(err)
			}
		}
	}

	want := []string{
		low.String() + ":a",
		low.String() + ":b",
		high.String() + ":a",
		high.String() + ":b",
	}
	window := storage.TimeRange{GTE: &tie, Given: true}
	for _, descending := range []bool{false, true} {
		query := storage.PathQuery{
			Filter:    storage.PathFilter{RegisteredAt: window, Descending: descending},
			Limit:     1,
			SortField: storage.PathQuerySortRegisteredAt,
		}
		got := []string{}
		for {
			page, err := store.QueryPaths(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			if page.Total != int64(len(want)) || len(page.Records) != 1 {
				t.Fatalf("descending %v page = %+v", descending, page)
			}
			record := page.Records[0]
			if !record.RegisteredAt.Equal(tie) {
				t.Fatalf("descending %v registered_at = %v", descending, record.RegisteredAt)
			}
			got = append(got, record.StorageID.String()+":"+record.Path)
			if !page.HasMore {
				break
			}
			if page.LastKey.Time == nil || !page.LastKey.Time.Equal(tie) {
				t.Fatalf("descending %v seek registered_at = %v, want %v", descending, page.LastKey.Time, tie)
			}
			storageID, _ := record.StorageID.Storage()
			query.AfterStorage, query.AfterPath, query.AfterKey = &storageID, record.Path, page.LastKey
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("descending %v items = %q, want %q", descending, got, want)
		}
	}
}

func TestQueryRegisteredAtPredicateHonorsBounds(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	id := createRegisteredAtFilesystem(t, store, 31, "bounds", base.Add(-time.Hour))
	for path, registeredAt := range map[string]time.Time{
		"fractional":     base.Add(500 * time.Millisecond),
		"short-fraction": base.Add(100 * time.Millisecond),
	} {
		if _, err := store.RegisterPath(ctx, id, path, nil, registeredAt); err != nil {
			t.Fatal(err)
		}
	}

	preciseBound := base.Add(123456789 * time.Nanosecond)
	for _, test := range []struct {
		name   string
		window storage.TimeRange
		want   []string
	}{
		{name: "gte whole second", window: storage.TimeRange{GTE: &base, Given: true}, want: []string{"fractional", "short-fraction"}},
		{name: "lt whole second", window: storage.TimeRange{LT: &base, Given: true}, want: []string{""}},
		{name: "more bound precision", window: storage.TimeRange{GTE: &preciseBound, Given: true}, want: []string{"fractional"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := queryRows(t, store, storage.PathQuery{Filter: storage.PathFilter{RegisteredAt: test.window}})
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("bounded registration query = %q, want %q", got, test.want)
			}
		})
	}
}

func TestQueryRegisteredAtOrdersTimesThenIdentity(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	oldest := time.Date(2026, 8, 26, 9, 0, 0, 0, time.UTC)
	middle := oldest.Add(time.Hour)
	newest := middle.Add(time.Hour)
	low := createRegisteredAtFilesystem(t, store, 41, "order-low", oldest)
	high := createRegisteredAtFilesystem(t, store, 42, "order-high", middle)
	for _, registration := range []struct {
		id   extid.StorageID
		path string
		at   time.Time
	}{
		{id: low, path: "a", at: middle},
		{id: high, path: "a", at: middle},
		{id: low, path: "z", at: newest},
	} {
		if _, err := store.RegisterPath(ctx, registration.id, registration.path, nil, registration.at); err != nil {
			t.Fatal(err)
		}
	}

	identity := func(id extid.StorageID, path string) string {
		return id.String() + ":" + path
	}

	tests := []struct {
		descending bool
		want       []string
	}{
		{
			descending: false,
			want: []string{
				identity(low, ""),
				identity(low, "a"),
				identity(high, ""),
				identity(high, "a"),
				identity(low, "z"),
			},
		},
		{
			descending: true,
			want: []string{
				identity(low, "z"),
				identity(low, "a"),
				identity(high, ""),
				identity(high, "a"),
				identity(low, ""),
			},
		},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("descending %v", test.descending), func(t *testing.T) {
			got := rowIdentities(queryRecords(t, store, storage.PathQuery{
				Filter:    storage.PathFilter{Descending: test.descending},
				SortField: storage.PathQuerySortRegisteredAt,
			}))

			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("items = %q, want %q", got, test.want)
			}
		})
	}
}

func createRegisteredAtFilesystem(t *testing.T, store *Store, value byte, slug string, createdAt time.Time) extid.StorageID {
	t.Helper()
	disk := testtemp.NewDisk(t)
	return createRegisteredAtFilesystemAt(t, store, value, slug, disk.Address.String(), createdAt)
}

func createRegisteredAtFilesystemAt(t *testing.T, store *Store, value byte, slug, locator string, createdAt time.Time) extid.StorageID {
	t.Helper()

	record := storage.FilesystemRecord{
		ID:              extid.Payload{value},
		Slug:            new(slug),
		DeclaredLocator: locator,
		CurrentLocator:  locator,
		CreatedAt:       createdAt,
		UpdatedAt:       createdAt,
	}
	if _, _, err := store.CreateFilesystem(context.Background(), record, testOwnMachine); err != nil {
		t.Fatal(err)
	}

	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
}
