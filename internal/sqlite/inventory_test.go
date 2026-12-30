// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	modernsqlite "modernc.org/sqlite"
)

func TestInventoryHandleAttachmentLeavesRefreshGenerationAlone(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "fixture", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture", CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	publishObservation(t, store, id, "", storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{SizeBytes: new(int64(0))},
		ObservedAt: now,
	})
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || before.RefreshGeneration <= 0 {
		t.Fatalf("root generation before attachment = %d, %v; want positive", before.RefreshGeneration, err)
	}

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if bucket, ok := binding.Bucket(); !ok || bucket.Name != "fixture" {
		t.Fatalf("binding = %+v", binding)
	}
	inventory := extid.Payload{0xaa}
	handle := storage.InventoryHandleRecord{Location: "s3://fixtures/run/", PublishedAt: now, ManifestSHA256: strings.Repeat("0", 64), Snapshot: []byte(`{"sealed":"pins"}`)}
	if _, _, err := store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: handle.Location, Snapshot: handle.Snapshot, ImportedAt: now,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(now), ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
	}); err != nil {
		t.Fatal(err)
	}
	useTestInventory(t, store, id, inventory, handle)

	root, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || root.RefreshGeneration != before.RefreshGeneration {
		t.Fatalf("root generation after attachment = %d, %v; want %d", root.RefreshGeneration, err, before.RefreshGeneration)
	}
	stored, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || stored.Location != handle.Location || string(stored.Snapshot) != string(handle.Snapshot) || !stored.AttachedAt.Equal(inventoryTestTime) {
		t.Fatalf("handle round trip = (%+v, %t, %v)", stored, found, err)
	}

	missing := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	if _, err := store.InventoryAttachmentBinding(ctx, missing); !errors.Is(err, storage.ErrStorageNotFound) {
		t.Fatalf("missing Bucket binding = %v", err)
	}
}

// TestGetInventoryHandleQueryCount verifies that reading a managed Bucket's
// inventory handle executes exactly two queries (storage key lookup and handle
// read) without a third GetInventoryByID query, while external Bucket and
// managed Filesystem handles read the inventory row as well (three queries).
func TestGetInventoryHandleQueryCount(t *testing.T) {
	ctx := t.Context()
	now := useBegan.Add(time.Minute)
	manifest := strings.Repeat("a", 64)

	countQueries := func(t *testing.T, path string, storageID extid.StorageID) (storage.InventoryHandleRecord, []string) {
		t.Helper()
		var queries []string
		db := sql.OpenDB(&barrierConnector{
			driver: &modernsqlite.Driver{},
			dsn:    readDataSourceName(path),
			beforeQuery: func(query string) {
				queries = append(queries, query)
			},
		})
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		reader := &Store{db: db, listingHome: filepath.Dir(path)}

		handle, found, err := reader.GetInventoryHandle(ctx, storageID)
		if err != nil || !found {
			t.Fatalf("GetInventoryHandle(%s) = (%+v, %t, %v), want found handle", storageID, handle, found, err)
		}
		return handle, queries
	}

	t.Run("managed bucket skips inventory row lookup", func(t *testing.T) {
		record := newUseRecord(t)
		id := record.managedInUse(t)

		handle, queries := countQueries(t, record.path, record.bucket)
		if len(queries) != 2 {
			t.Fatalf("managed Bucket GetInventoryHandle executed %d queries, want 2:\n%s", len(queries), strings.Join(queries, "\n---\n"))
		}
		wantLocation := storage.InventoryFolder(filepath.Dir(record.path), record.bucket, id)
		if !handle.Managed || handle.InventoryID == nil || *handle.InventoryID != id || handle.Location != wantLocation || handle.ScopePrefix != "" || handle.VolumeID != nil {
			t.Errorf("handle = %+v, want managed Bucket handle for %s at %q", handle, id, wantLocation)
		}
	})

	t.Run("external bucket reads inventory row for scope", func(t *testing.T) {
		record := newUseRecord(t)
		extID := extid.Payload{0xcc, 1}
		if _, _, err := record.store.InsertExternalInventory(ctx, storage.ExternalInventory{
			ID: extID, StorageID: record.holder, Location: "s3://fixtures/sub/", ScopePrefix: "sub", ImportedAt: now,
			Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(now), ListingFinishedAt: now, ManifestSHA256: manifest},
		}); err != nil {
			t.Fatal(err)
		}
		useTestInventory(t, record.store, record.holder, extID, storage.InventoryHandleRecord{
			Location: "s3://fixtures/sub/", PublishedAt: now, ManifestSHA256: manifest,
		})

		handle, queries := countQueries(t, record.path, record.holder)
		if len(queries) != 3 {
			t.Fatalf("external Bucket GetInventoryHandle executed %d queries, want 3:\n%s", len(queries), strings.Join(queries, "\n---\n"))
		}
		if handle.Managed || handle.ScopePrefix != "sub" {
			t.Errorf("handle = %+v, want external Bucket handle with ScopePrefix %q", handle, "sub")
		}
	})

	t.Run("managed filesystem reads inventory row for volume ID", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "varve.db")
		store, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		store.SetListingHome(filepath.Dir(path))

		fsID := testFilesystem(t, store)
		invID := insertTestInventory(t, store, fsID, 3)
		count := int64(1)
		vol := &storage.VolumeID{Kind: "apfs_volume_uuid", Value: "11111111-1111-4111-8111-111111111111"}
		settleTestListing(t, store, storage.ListingSettlement{
			ID:         invID,
			StorageID:  fsID,
			Attempt:    1,
			Status:     storage.InventoryCompleted,
			FinishedAt: now,
			Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, ListingStartedAt: &useBegan, ListingFinishedAt: now, ManifestSHA256: manifest, VolumeID: vol},
		})
		useTestInventory(t, store, fsID, invID, storage.InventoryHandleRecord{
			Location: storage.ManagedListingLocation(fsID, invID), PublishedAt: now, ManifestSHA256: manifest,
		})

		handle, queries := countQueries(t, path, fsID)
		if len(queries) != 3 {
			t.Fatalf("managed Filesystem GetInventoryHandle executed %d queries, want 3:\n%s", len(queries), strings.Join(queries, "\n---\n"))
		}
		if !handle.Managed || handle.VolumeID == nil || *handle.VolumeID != *vol {
			t.Errorf("handle = %+v, want managed Filesystem handle with VolumeID %+v", handle, *vol)
		}
	})
}

// TestGetInventoryHandleReadsConsistentSnapshot verifies that
// GetInventoryHandle reads inventory_selections and inventories within a
// single read-only snapshot on both writable and read-only SQLite connections,
// even when a concurrent writer switches the active handle and deletes the
// superseded inventory row between the two queries.
func TestGetInventoryHandleReadsConsistentSnapshot(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	firstID := extid.Payload{0xbb, 1}
	secondID := extid.Payload{0xbb, 2}
	firstManifest := strings.Repeat("b", 64)
	secondManifest := strings.Repeat("c", 64)
	firstScope := "sub"
	firstUnread := int64(3)

	for _, mode := range []struct {
		name string
		dsn  func(path string) string
	}{
		{"writable", func(path string) string { return writableDataSourceName(path, "rw") }},
		{"read-only", readDataSourceName},
	} {
		t.Run(mode.name, func(t *testing.T) {
			path := t.TempDir() + "/varve.db"
			writer, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = writer.Close() })

			id := testFilesystem(t, writer)
			if _, _, err := writer.InsertExternalInventory(ctx, storage.ExternalInventory{
				ID: firstID, StorageID: id, Location: "/listings/sub", ScopePrefix: firstScope, ImportedAt: now,
				Result: storage.InventoryResult{
					Coverage:          storage.InventoryCoverageTruncated,
					UnreadEntriesOnly: &firstUnread,
					ListingStartedAt:  &now,
					FileCount:         new(int64(0)),
					ListingFinishedAt: now,
					ManifestSHA256:    firstManifest,
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := writer.InsertExternalInventory(ctx, storage.ExternalInventory{
				ID: secondID, StorageID: id, Location: "/listings/full", ScopePrefix: "", ImportedAt: now.Add(time.Minute),
				Result: storage.InventoryResult{
					Coverage:          storage.InventoryCoverageFull,
					ListingStartedAt:  &now,
					FileCount:         new(int64(0)),
					ListingFinishedAt: now.Add(time.Minute),
					ManifestSHA256:    secondManifest,
				},
			}); err != nil {
				t.Fatal(err)
			}
			useTestInventory(t, writer, id, firstID, storage.InventoryHandleRecord{
				Location: "/listings/sub", PublishedAt: now, ManifestSHA256: firstManifest,
			})

			beforeInventory := make(chan struct{})
			writerDone := make(chan struct{})
			var once sync.Once
			db := sql.OpenDB(&barrierConnector{
				driver: &modernsqlite.Driver{},
				dsn:    mode.dsn(path),
				beforeQuery: func(query string) {
					if strings.Contains(query, "FROM inventories") {
						once.Do(func() {
							close(beforeInventory)
							<-writerDone
						})
					}
				},
			})
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = db.Close() })
			reader := &Store{db: db}

			type readOutcome struct {
				handle storage.InventoryHandleRecord
				found  bool
				err    error
			}
			gotCh := make(chan readOutcome, 1)
			go func() {
				h, found, err := reader.GetInventoryHandle(ctx, id)
				gotCh <- readOutcome{h, found, err}
			}()

			// Wait until GetInventoryHandle has read inventory_selections and is
			// about to query inventories for firstID.
			<-beforeInventory

			// Switch the active handle to secondID and delete firstID; without
			// a single read snapshot, the second query fails with ErrNoRows.
			useTestInventory(t, writer, id, secondID, storage.InventoryHandleRecord{
				Location: "/listings/full", PublishedAt: now.Add(time.Minute), ManifestSHA256: secondManifest,
			})
			if _, _, err := writer.DeleteInventory(ctx, firstID, ""); err != nil {
				t.Fatal(err)
			}
			close(writerDone)

			res := <-gotCh
			if res.err != nil || !res.found {
				t.Fatalf("%s GetInventoryHandle = (%+v, %t, %v), want consistent snapshot of first inventory", mode.name, res.handle, res.found, res.err)
			}
			if res.handle.InventoryID == nil || *res.handle.InventoryID != firstID ||
				res.handle.ManifestSHA256 != firstManifest || res.handle.ScopePrefix != firstScope ||
				res.handle.Coverage != storage.InventoryCoverageTruncated ||
				res.handle.UnreadEntriesOnly == nil || *res.handle.UnreadEntriesOnly != firstUnread {
				t.Fatalf("%s GetInventoryHandle = %+v, want consistent snapshot of first inventory", mode.name, res.handle)
			}

			// A subsequent call sees the newly committed second inventory.
			after, found, err := reader.GetInventoryHandle(ctx, id)
			if err != nil || !found || after.InventoryID == nil || *after.InventoryID != secondID ||
				after.ManifestSHA256 != secondManifest || after.Coverage != storage.InventoryCoverageFull ||
				after.UnreadEntriesOnly != nil {
				t.Fatalf("%s GetInventoryHandle after commit = (%+v, %t, %v), want second inventory", mode.name, after, found, err)
			}
		})
	}
}

type barrierConnector struct {
	driver      driver.Driver
	dsn         string
	beforeQuery func(query string)
}

func (c *barrierConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &barrierConn{Conn: conn, beforeQuery: c.beforeQuery}, nil
}

func (c *barrierConnector) Driver() driver.Driver { return c.driver }

type barrierConn struct {
	driver.Conn
	beforeQuery func(query string)
}

func (c *barrierConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *barrierConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.beforeQuery != nil {
		c.beforeQuery(query)
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *barrierConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}
