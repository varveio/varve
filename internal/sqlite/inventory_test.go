// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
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
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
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

// TestGetInventoryHandleReadsConsistentSnapshot verifies that
// GetInventoryHandle reads storage_inventory_handles and inventories within a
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

			// Wait until GetInventoryHandle has read inventory_handles and is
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
