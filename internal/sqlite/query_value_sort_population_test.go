// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// More storages than SQLite's expression depth limit of 1000 must not make
// the value sort's population expression deeper.
func TestQueryValueSortAcrossMoreStoragesThanExpressionDepth(t *testing.T) {
	if raceEnabled {
		t.Skip("a limit test; the race detector adds nothing")
	}

	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	const count = 1001
	ids := make([]extid.StorageID, count)
	for index := range count {
		createdAt := base
		if index == count-1 {
			createdAt = base.Add(-time.Hour)
		}
		slug := fmt.Sprintf("many-%04d", index)
		disk := testtemp.NewDisk(t)
		locator := disk.Address.String()
		record := storage.FilesystemRecord{
			ID:              extid.Payload{byte(index>>8) + 1, byte(index)},
			Slug:            new(slug),
			DeclaredLocator: locator,
			CurrentLocator:  locator,
			CreatedAt:       createdAt,
			UpdatedAt:       createdAt,
		}
		if _, _, err := store.CreateFilesystem(ctx, record, testOwnMachine); err != nil {
			t.Fatal(err)
		}
		ids[index] = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
	}

	query := storage.PathQuery{Limit: 1, SortField: storage.PathQuerySortRegisteredAt}
	want := []extid.StorageID{ids[count-1], ids[0]}
	for _, wantID := range want {
		page, err := store.QueryPaths(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != count || !page.HasMore || len(page.Records) != 1 {
			t.Fatalf("page total %d, more %v, records %d; want %d, true, 1", page.Total, page.HasMore, len(page.Records), count)
		}

		record := page.Records[0]
		if record.StorageID.String() != wantID.String() || record.Path != "" {
			t.Fatalf("first row %s:%q, want %s root", record.StorageID, record.Path, wantID)
		}
		query.AfterStorage, query.AfterPath, query.AfterKey = &wantID, record.Path, page.LastKey
	}
}

// Storages a machine scope gives different conditions each keep their own:
// the same subtree is "b/q" in the outer Filesystem and "q" in the inner one.
func TestQueryValueSortKeepsEachStorageScope(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	disk := testtemp.NewDisk(t)
	if err := os.Mkdir(filepath.Join(disk.Path, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	nested := disk.Address
	nested.Path += "/b"
	outer := createRegisteredAtFilesystemAt(t, store, 51, "a", disk.Address.String(), base)
	inner := createRegisteredAtFilesystemAt(t, store, 52, "a/b", nested.String(), base.Add(time.Minute))
	other := createRegisteredAtFilesystem(t, store, 53, "c", base.Add(2*time.Minute))
	for _, registration := range []struct {
		id   extid.StorageID
		path string
		at   time.Time
	}{
		{id: outer, path: "x", at: base.Add(5 * time.Minute)},
		{id: outer, path: "b/q", at: base.Add(3 * time.Minute)},
		{id: inner, path: "y", at: base.Add(time.Second)},
		{id: inner, path: "q", at: base.Add(4 * time.Minute)},
		{id: other, path: "z", at: base.Add(time.Second)},
	} {
		if _, err := store.RegisterPath(ctx, registration.id, registration.path, nil, registration.at); err != nil {
			t.Fatal(err)
		}
	}

	scope := storage.MachineScope{ID: extid.NewMachineID(testOwnMachine.ID), Path: nested.Path + "/q"}
	page, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter:    storage.PathFilter{Machine: &scope},
		Limit:     10,
		SortField: storage.PathQuerySortRegisteredAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, record := range page.Records {
		got = append(got, record.StorageID.String()+":"+record.Path)
	}

	want := []string{
		outer.String() + ":b/q",
		inner.String() + ":q",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("value sort = %q, want %q", got, want)
	}
}

// A machine scope gives each of more Filesystems than SQLite's expression
// depth limit its own subtree: roots at /a, /a/a, and so on, scoped to the
// deepest, which only the deepest root's own row is in.
func TestQueryValueSortScopesMoreStoragesThanExpressionDepth(t *testing.T) {
	if raceEnabled {
		t.Skip("a limit test; the race detector adds nothing")
	}

	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	const count = 1001
	var deepest extid.StorageID
	for index := range count {
		location := "/a" + strings.Repeat("/a", index)
		record := storage.FilesystemRecord{
			ID:              extid.Payload{byte(index>>8) + 1, byte(index)},
			Slug:            new(fmt.Sprintf("nested-%04d", index)),
			DeclaredLocator: "file://" + location,
			CurrentLocator:  "file://" + location,
			CreatedAt:       base,
			UpdatedAt:       base,
		}
		if _, _, err := store.CreateFilesystem(ctx, record, testOwnMachine); err != nil {
			t.Fatal(err)
		}
		deepest = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
	}

	scope := storage.MachineScope{ID: extid.NewMachineID(testOwnMachine.ID), Path: "/a" + strings.Repeat("/a", count-1)}
	page, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter:    storage.PathFilter{Machine: &scope},
		Limit:     1,
		SortField: storage.PathQuerySortRegisteredAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.HasMore || len(page.Records) != 1 {
		t.Fatalf("page total %d, more %v, records %d; want 1, false, 1", page.Total, page.HasMore, len(page.Records))
	}

	record := page.Records[0]
	if record.StorageID.String() != deepest.String() || record.Path != "" {
		t.Fatalf("first row %s:%q, want %s root", record.StorageID, record.Path, deepest)
	}
}

// At two bound values per storage, 16,382 storages and the statement's own
// values exceed SQLite's limit of 32,766 variables; the value sort must bind
// no value per storage.
func TestQueryValueSortAcrossMoreStoragesThanVariableLimit(t *testing.T) {
	if raceEnabled {
		t.Skip("a limit test; the race detector adds nothing")
	}

	ctx := context.Background()
	store := testStore(t)
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	// Inline PRAGMA, which sqlc does not take: this checks a query, not the
	// durability of 16,382 commits, each of which flushes the file to disk
	// on Windows. The store's one connection keeps the setting.
	if _, err := store.db.ExecContext(ctx, "PRAGMA synchronous=OFF"); err != nil {
		t.Fatal(err)
	}

	const count = 16382
	// The store reads no folder, so the locators name folders below one.
	disk := testtemp.NewDisk(t)
	ids := make([]extid.StorageID, count)
	for index := range count {
		createdAt := base
		if index == count-1 {
			createdAt = base.Add(-time.Hour)
		}
		slug := fmt.Sprintf("wide-%05d", index)
		address := testtemp.DiskAddress(filepath.Join(disk.Path, slug))
		locator := address.String()
		record := storage.FilesystemRecord{
			ID:              extid.Payload{byte(index>>8) + 1, byte(index)},
			Slug:            new(slug),
			DeclaredLocator: locator,
			CurrentLocator:  locator,
			CreatedAt:       createdAt,
			UpdatedAt:       createdAt,
		}
		if _, _, err := store.CreateFilesystem(ctx, record, testOwnMachine); err != nil {
			t.Fatal(err)
		}
		ids[index] = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}}
	}

	query := storage.PathQuery{Limit: 1, SortField: storage.PathQuerySortRegisteredAt}
	want := []extid.StorageID{ids[count-1], ids[0]}
	for _, wantID := range want {
		page, err := store.QueryPaths(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != count || !page.HasMore || len(page.Records) != 1 {
			t.Fatalf("page total %d, more %v, records %d; want %d, true, 1", page.Total, page.HasMore, len(page.Records), count)
		}

		record := page.Records[0]
		if record.StorageID.String() != wantID.String() || record.Path != "" {
			t.Fatalf("first row %s:%q, want %s root", record.StorageID, record.Path, wantID)
		}
		query.AfterStorage, query.AfterPath, query.AfterKey = &wantID, record.Path, page.LastKey
	}
}
