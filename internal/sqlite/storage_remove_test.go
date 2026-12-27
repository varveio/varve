// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// removalRecord is testFilesystem, holding the home, and a Bucket whose
// completed inventory is the one it uses, beside a failed one. The
// Filesystem has the home's rows, the Bucket's own folder with an
// inventory folder, the folder of another storage and a sibling of the
// Bucket's folder; the Bucket has one registered path.
type removalRecord struct {
	store     *Store
	home      string
	holder    extid.StorageID
	bucket    extid.StorageID
	ownFolder string
	completed extid.Payload
}

func newRemovalRecord(t *testing.T) removalRecord {
	t.Helper()
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	holder := testFilesystemAt(t, store, disk)
	home := disk.Address.Path + "/.varve"
	bucket := testInventoryBucket(t, store, 2)

	completed := insertTestInventory(t, store, bucket, 1)
	count := int64(2)
	handle := storage.InventoryHandleRecord{Location: home + "/inventories/run", PublishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("a", 64), AttachedAt: inventoryTestTime}
	use := testInventoryUse(bucket, completed, handle)
	settleTestListing(t, store, storage.ListingSettlement{
		ID:         completed,
		StorageID:  bucket,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: inventoryTestTime,
		Result:     &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, ListingFinishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("a", 64)},
		Use:        &use,
	})
	settleTestInventory(t, store, bucket, insertTestInventory(t, store, bucket, 2), storage.InventoryFailed)

	ownFolder := ".varve/inventories/" + bucket.String()
	other := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{7}}}
	writeTestHome(t, store, holder, ".varve")
	for _, path := range []string{
		".varve/inventories",
		".varve/inventories/" + other.String(),
		ownFolder,
		ownFolder + ".old",
		ownFolder + "/" + extid.NewInventoryID(completed).String(),
	} {
		input := storage.RegisterPathInput{Tags: map[string]string{"varve.contents": "inventories"}}
		registerTestPath(t, store, holder, path, input, inventoryTestTime)
	}
	registerTestPath(t, store, bucket, "atlas/", storage.RegisterPathInput{}, inventoryTestTime)

	return removalRecord{store: store, home: home, holder: holder, bucket: bucket, ownFolder: ownFolder, completed: completed}
}

// writeTestHome registers home in holder as Varve's own write of the
// home's row does.
func writeTestHome(t *testing.T, store *Store, holder extid.StorageID, home string) {
	t.Helper()
	ctx := context.Background()
	queries := sqlcgen.New(store.db)
	holderPK, err := getStoragePK(ctx, queries, holder)
	if err != nil {
		t.Fatal(err)
	}

	description := "Varve's record: its database and its inventories."
	row := storage.OwnFolderRow{Path: home, Description: &description}
	if _, err := writeOwnFolderRow(ctx, queries, holderPK, row, inventoryTestTime); err != nil {
		t.Fatal(err)
	}
}

func (record removalRecord) remove(id extid.StorageID, force bool) (storage.StorageRemoval, error) {
	return teststorage.New(record.store, storage.Machine{}, storage.Readers{}, nil, nil).RemoveStorage(context.Background(), storage.StorageRef{ID: &id}, record.home, force)
}

// paths are the registered paths of id, in path order.
func (record removalRecord) paths(t *testing.T, id extid.StorageID) []string {
	t.Helper()
	// A test reads the table whole; no query of the product does.
	rows, err := record.store.db.QueryContext(context.Background(), `
		SELECT path
		FROM paths
		JOIN storage_resources USING (storage_pk)
		WHERE storage_resources.storage_id = ?
		ORDER BY path`, id.Payload[:])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return paths
}

// count is the number of rows of table, a name the test gives.
func (record removalRecord) count(t *testing.T, table string) int {
	t.Helper()
	var count int
	// The table's name is the test's own constant.
	if err := record.store.db.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// selectedInventory reports whether id's selected inventory is set.
func (record removalRecord) selectedInventory(t *testing.T, id extid.StorageID) bool {
	t.Helper()
	var selected bool
	// A test reads the column directly.
	err := record.store.db.QueryRowContext(context.Background(), `
		SELECT EXISTS (
			SELECT 1
			FROM inventory_handles AS h
			JOIN storage_resources AS s
				ON s.storage_pk = h.storage_pk
			WHERE s.storage_id = ?
		)`, id.Payload[:]).Scan(&selected)
	if err != nil {
		t.Fatal(err)
	}
	return selected
}

func TestRemoveStorageWithItsSelectedInventory(t *testing.T) {
	record := newRemovalRecord(t)
	record.store.SetListingHome(nativeRemovalHome(record.home))
	if !record.selectedInventory(t, record.bucket) {
		t.Fatal("the Bucket uses no inventory")
	}
	holderPaths := record.paths(t, record.holder)

	removal, err := record.remove(record.bucket, true)
	if err != nil {
		t.Fatal(err)
	}
	if removal.Resource.ID() != record.bucket || removal.PathCount != 1 || removal.InventoryCount != 2 || removal.MarkerPath != nil {
		t.Fatalf("removal = %+v", removal)
	}

	handle := removal.Resource.InventoryHandle
	if handle == nil || handle.InventoryID == nil || *handle.InventoryID != record.completed ||
		handle.ManifestSHA256 != strings.Repeat("a", 64) || !handle.AttachedAt.Equal(inventoryTestTime) {
		t.Fatalf("removal handle = %+v, want the selected inventory's receipt", handle)
	}

	if _, err := record.store.GetResource(context.Background(), record.bucket); !errors.Is(err, storage.ErrBucketNotFound) {
		t.Fatalf("read after removal: %v", err)
	}
	for _, table := range []string{"inventories", "inventory_handles", "bucket_bindings"} {
		if got := record.count(t, table); got != 0 {
			t.Fatalf("%s holds %d rows", table, got)
		}
	}
	if got := record.paths(t, record.bucket); len(got) != 0 {
		t.Fatalf("the Bucket's paths remain: %v", got)
	}

	// The Bucket's own folder and the inventory folder in it go; the rest
	// of the Filesystem's rows stay.
	var want []string
	for _, path := range holderPaths {
		if path != record.ownFolder && !strings.HasPrefix(path, record.ownFolder+"/") {
			want = append(want, path)
		}
	}
	if got := record.paths(t, record.holder); !reflect.DeepEqual(got, want) || len(want) != len(holderPaths)-2 {
		t.Fatalf("the Filesystem's paths = %v, want %v", got, want)
	}
}

func TestRemoveStorageRefusedWhileListingDeletesNothing(t *testing.T) {
	record := newRemovalRecord(t)
	active := insertTestInventory(t, record.store, record.bucket, 3)
	holderPaths := record.paths(t, record.holder)

	_, err := record.remove(record.bucket, true)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInventoryActive || failure.Details()["inventory_id"] != extid.NewInventoryID(active).String() {
		t.Fatalf("error = %v", err)
	}

	if _, err := record.store.GetResource(context.Background(), record.bucket); err != nil {
		t.Fatal(err)
	}
	if got := record.count(t, "inventories"); got != 3 {
		t.Fatalf("inventories = %d", got)
	}
	if got := record.paths(t, record.holder); !reflect.DeepEqual(got, holderPaths) {
		t.Fatalf("the Filesystem's paths = %v, want %v", got, holderPaths)
	}
	if got := record.paths(t, record.bucket); !reflect.DeepEqual(got, []string{"", "atlas/"}) {
		t.Fatalf("the Bucket's paths = %v", got)
	}
}

func TestRemoveTheFilesystemThatHoldsTheHome(t *testing.T) {
	record := newRemovalRecord(t)

	// Every path of the Filesystem but the sibling of the Bucket's folder
	// is Varve's alone.
	_, err := record.remove(record.holder, false)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotEmpty || failure.Details()["path_count"] != int64(1) {
		t.Fatalf("error = %v", err)
	}

	removal, err := record.remove(record.holder, true)
	if err != nil || removal.PathCount != 1 || removal.InventoryCount != 0 {
		t.Fatalf("removal = (%+v, %v)", removal, err)
	}
	if got := record.paths(t, record.holder); len(got) != 0 {
		t.Fatalf("the Filesystem's paths remain: %v", got)
	}

	// The Bucket keeps its inventories and the one it uses.
	if got := record.count(t, "inventories"); got != 2 || !record.selectedInventory(t, record.bucket) {
		t.Fatalf("inventories = %d", got)
	}
}

// tagged reports whether path of id is registered and carries the tag key
// with value.
func (record removalRecord) tagged(t *testing.T, id extid.StorageID, path, key, value string) bool {
	t.Helper()
	var found bool
	// A test reads the table directly.
	err := record.store.db.QueryRowContext(context.Background(), `
		SELECT EXISTS (
			SELECT 1
			FROM path_tags
			JOIN paths USING (path_pk)
			JOIN storage_resources USING (storage_pk)
			WHERE storage_resources.storage_id = ?
				AND paths.path = ?
				AND path_tags.key = ?
				AND path_tags.value = ?
		)`, id.Payload[:], path, key, value).Scan(&found)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestRemoveStorageKeepsAPersonsPathsInItsOwnFolder(t *testing.T) {
	record := newRemovalRecord(t)
	notes := record.ownFolder + "/notes"
	input := storage.RegisterPathInput{Tags: map[string]string{"keep": "yes"}}
	registerTestPath(t, record.store, record.holder, notes, input, inventoryTestTime)
	unused := record.ownFolder + "/" + extid.NewInventoryID(extid.Payload{9}).String()
	registerTestPath(t, record.store, record.holder, unused, storage.RegisterPathInput{}, inventoryTestTime)

	if _, err := record.remove(record.bucket, true); err != nil {
		t.Fatal(err)
	}

	got := record.paths(t, record.holder)
	for _, path := range []string{notes, unused} {
		if !slices.Contains(got, path) {
			t.Fatalf("%s is gone: %v", path, got)
		}
	}
	for _, path := range []string{record.ownFolder, record.ownFolder + "/" + extid.NewInventoryID(record.completed).String()} {
		if slices.Contains(got, path) {
			t.Fatalf("%s remains: %v", path, got)
		}
	}
	if !record.tagged(t, record.holder, notes, "keep", "yes") {
		t.Fatal("notes lost its tag")
	}
}

func TestRemoveTheHomeHolderCountsAFolderVarveDidNotRegister(t *testing.T) {
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	holder := testFilesystemAt(t, store, disk)
	home := disk.Address.Path + "/.varve"
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{8}}}
	unused := ".varve/inventories/" + bucket.String() + "/" + extid.NewInventoryID(extid.Payload{9}).String()
	registerTestPath(t, store, holder, unused, storage.RegisterPathInput{}, inventoryTestTime)

	record := removalRecord{store: store, home: home, holder: holder}
	_, err := record.remove(holder, false)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotEmpty || failure.Details()["path_count"] != int64(1) {
		t.Fatalf("error = %v", err)
	}
}

func TestRemoveStorageCascadesPathMetadataOnPKReuse(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	first := testFilesystemAt(t, store, testtemp.NewDisk(t))
	firstPK, err := getStoragePK(ctx, sqlcgen.New(store.db), first)
	if err != nil {
		t.Fatal(err)
	}
	registerTestPath(t, store, first, "runs/alpha", storage.RegisterPathInput{
		Tags:       map[string]string{"team": "old"},
		Attributes: map[string]storage.AttributeValue{"runs": json.Number("7")},
	}, inventoryTestTime)

	record := removalRecord{store: store, home: t.TempDir()}
	if _, err := record.remove(first, true); err != nil {
		t.Fatal(err)
	}
	if tags, attrs := record.count(t, "path_tags"), record.count(t, "path_attributes"); tags != 0 || attrs != 0 {
		t.Fatalf("after removal: path_tags = %d, path_attributes = %d, want 0, 0", tags, attrs)
	}

	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	second := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}}
	addTestFilesystem(t, store, storage.FilesystemRecord{
		ID:              second.Payload,
		Slug:            new("work-next"),
		DeclaredLocator: locator,
		CurrentLocator:  locator,
		CreatedAt:       inventoryTestTime,
		UpdatedAt:       inventoryTestTime,
	}, testOwnMachine)
	secondPK, err := getStoragePK(ctx, sqlcgen.New(store.db), second)
	if err != nil || secondPK != firstPK {
		t.Fatalf("second storage_pk = (%d, %v), want reused %d", secondPK, err, firstPK)
	}

	registerTestPath(t, store, second, "runs/alpha", storage.RegisterPathInput{}, inventoryTestTime)
	got, err := store.GetRegisteredPath(ctx, second.Owner(), "runs/alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attributes) != 0 {
		t.Fatalf("reused storage_pk carried over attributes: %v", got.Attributes)
	}
	queried, err := store.QueryPaths(ctx, storage.PathQuery{
		Filter:      storage.PathFilter{StorageIDs: []extid.StorageID{second}},
		SortField:   storage.PathQuerySortPath,
		Limit:       10,
		IncludeTags: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(queried.Records) != 2 || queried.Records[1].Path != "runs/alpha" {
		t.Fatalf("queried records = %+v, want root and runs/alpha", queried.Records)
	}
	if len(queried.Tags[second.String()]) != 0 {
		t.Fatalf("reused storage_pk carried over tags: %v", queried.Tags)
	}
}
