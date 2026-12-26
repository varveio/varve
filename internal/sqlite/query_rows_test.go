// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// queryRows runs one query on the record and answers the paths of its
// rows in the query's order, failing when the total does not count them.
// A query that states no limit or sort takes every row in path order.
func queryRows(t *testing.T, store *Store, query storage.PathQuery) []string {
	t.Helper()
	return rowPaths(queryRecords(t, store, query))
}

// queryRecords is queryRows with the rows themselves.
func queryRecords(t *testing.T, store *Store, query storage.PathQuery) []storage.PathRecord {
	t.Helper()
	if query.Limit == 0 {
		query.Limit = 200
	}
	if query.SortField == "" {
		query.SortField = storage.PathQuerySortPath
	}

	result, err := store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != int64(len(result.Records)) {
		t.Fatalf("total = %d for %q", result.Total, rowPaths(result.Records))
	}

	return result.Records
}

// queryPages walks a query one page of limit rows at a time, seeking each
// page after the last row of the one before, and answers every row in
// order, failing when a page's total is not want.
func queryPages(t *testing.T, store *Store, query storage.PathQuery, limit int, want int) []storage.PathRecord {
	t.Helper()
	query.Limit = limit
	if query.SortField == "" {
		query.SortField = storage.PathQuerySortPath
	}

	records := []storage.PathRecord{}
	for {
		page, err := store.QueryPaths(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != int64(want) {
			t.Fatalf("total = %d, want %d", page.Total, want)
		}
		records = append(records, page.Records...)
		if !page.HasMore {
			return records
		}

		last := page.Records[len(page.Records)-1]
		storageID, _ := last.StorageID.Storage()
		query.AfterStorage = &storageID
		query.AfterPath = last.Path
		query.AfterKey = page.LastKey
	}
}

// rowPaths is the path of each row.
func rowPaths(records []storage.PathRecord) []string {
	paths := make([]string, len(records))
	for index, record := range records {
		paths[index] = record.Path
	}

	return paths
}

// rowIdentities is the storage ID and path of each row.
func rowIdentities(records []storage.PathRecord) []string {
	identities := make([]string, len(records))
	for index, record := range records {
		identities[index] = record.StorageID.String() + ":" + record.Path
	}

	return identities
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
	addTestFilesystem(t, store, record, testOwnMachine)

	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
}
