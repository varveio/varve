// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// settleFixture is a record whose home is a real folder inside the
// Filesystem that holds it, and a Bucket whose inventories are settled.
type settleFixture struct {
	store  *Store
	holder extid.StorageID
	bucket extid.StorageID
	home   storage.OwnHome
	// folder is the Bucket's own folder as a path of the holder.
	folder string
}

func newSettleFixture(t *testing.T) settleFixture {
	t.Helper()
	return newSettleFixtureNamed(t, new("work"))
}

// newSettleFixtureNamed is newSettleFixture whose Filesystem has the slug
// given, none for nil.
func newSettleFixtureNamed(t *testing.T, slug *string) settleFixture {
	t.Helper()
	store := testStore(t)
	disk := testtemp.NewDisk(t)
	root := disk.Path
	locator := disk.Address.String()
	record := storage.FilesystemRecord{ID: extid.Payload{1}, Slug: slug, DeclaredLocator: locator, CurrentLocator: locator, CreatedAt: inventoryTestTime, UpdatedAt: inventoryTestTime}
	addTestFilesystem(t, store, record, testOwnMachine)

	directory := filepath.Join(root, "home")
	folder := func(_ context.Context, relative string) bool {
		info, err := os.Lstat(filepath.Join(directory, filepath.FromSlash(relative)))
		return err == nil && info.IsDir()
	}
	bucket := testInventoryBucket(t, store, 2)
	return settleFixture{
		store:  store,
		holder: extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: record.ID}},
		bucket: bucket,
		home:   storage.OwnHome{Directory: directory, Folder: folder},
		folder: "home/inventories/" + bucket.String(),
	}
}

// managed records a managed listing of the whole Bucket in status, with what
// a listing in it has, and makes its folder with a manifest in it.
func (fixture settleFixture) managed(t *testing.T, value byte, status storage.InventoryStatus) extid.Payload {
	t.Helper()
	id := extid.Payload{0xb0, value}
	at := storedTime(inventoryTestTime)
	columns := map[string]any{
		"inventory_id": id[:],
		"storage_pk":   fixture.storagePK(t),
		"status":       string(status),
		"ownership":    "managed",
		"attempt":      1,
		"created_at":   at,
		"auth_mode":    "signed",
	}
	switch status {
	case storage.InventoryPending:
	case storage.InventoryRunning:
		columns["attempt_started_at"] = at
	case storage.InventoryCanceling:
		columns["cancel_requested_at"] = at
	default:
		columns["finished_at"] = at
	}
	switch status {
	case storage.InventoryCompleted:
		columns["coverage"], columns["file_count"], columns["manifest_sha256"] = "full", 0, storedDigest(strings.Repeat("a", 64))
		columns["observed_from"], columns["observed_at"] = at, at
	case storage.InventoryFailed:
		columns["listing_error"] = `{"code":"LISTING_FAILED","details":{"reason":"unknown"}}`
	}
	names := slices.Sorted(maps.Keys(columns))
	values := make([]any, len(names))
	for index, name := range names {
		values[index] = columns[name]
	}
	statement := "INSERT INTO inventories (" + strings.Join(names, ", ") + ") VALUES (?" + strings.Repeat(", ?", len(names)-1) + ")"
	if _, err := fixture.store.db.Exec(statement, values...); err != nil {
		t.Fatal(err)
	}
	fixture.writeFile(t, filepath.Join(storage.InventoryFolder(fixture.home.Directory, fixture.bucket, id), "manifest.json"))
	return id
}

// recorded records a completed listing that the store did not request:
// a managed listing of one prefix, or an external one at location.
func (fixture settleFixture) recorded(t *testing.T, value byte, ownership string, prefix *string, location string) extid.Payload {
	t.Helper()
	id := extid.Payload{0xb0, value}
	stamp := sql.NullInt64{Int64: storedTime(inventoryTestTime), Valid: true}
	params := sqlcgen.InsertImportedInventoryParams{
		InventoryID:    id[:],
		StoragePk:      fixture.storagePK(t),
		CreatedAt:      stamp.Int64,
		Ownership:      ownership,
		Origin:         string(storage.OriginServer),
		Snapshot:       []byte{},
		FinishedAt:     stamp,
		Coverage:       sql.NullString{String: "full", Valid: true},
		FileCount:      sql.NullInt64{Valid: true},
		ObservedFrom:   stamp,
		ObservedAt:     stamp,
		ManifestSha256: storedDigest(strings.Repeat("a", 64)),
	}
	if prefix != nil {
		params.ScopePrefix = sql.NullString{String: *prefix, Valid: true}
	}
	if ownership != string(storage.InventoryManaged) {
		params.Origin = string(storage.OriginImported)
	}
	if location != "" {
		params.Location = sql.NullString{String: location, Valid: true}
	}
	if ownership == string(storage.InventoryManaged) {
		// A managed inventory has an attempt, which an imported one never has.
		if _, err := fixture.store.db.ExecContext(t.Context(), `INSERT INTO inventories
			(inventory_id, storage_pk, created_at, ownership, origin, attempt, auth_mode, status, finished_at, coverage, file_count, observed_from, observed_at, manifest_sha256, scope_prefix, location)
			VALUES (?, ?, ?, ?, ?, 1, 'signed', 'completed', ?, ?, ?, ?, ?, ?, ?, ?)`,
			params.InventoryID, params.StoragePk, params.CreatedAt, params.Ownership, params.Origin, params.FinishedAt, params.Coverage, params.FileCount,
			params.ObservedFrom, params.ObservedAt, params.ManifestSha256, params.ScopePrefix, params.Location); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := sqlcgen.New(fixture.store.db).InsertImportedInventory(context.Background(), params); err != nil {
		t.Fatal(err)
	}
	return id
}

func (fixture settleFixture) storagePK(t *testing.T) int64 {
	t.Helper()
	storagePK, err := getStoragePK(context.Background(), sqlcgen.New(fixture.store.db), fixture.bucket)
	if err != nil {
		t.Fatal(err)
	}
	return storagePK
}

func (fixture settleFixture) inUse(t *testing.T, id extid.Payload) {
	t.Helper()
	if _, err := fixture.store.db.Exec("UPDATE inventories SET published_at = observed_at WHERE inventory_id = ?", id[:]); err != nil {
		t.Fatal(err)
	}
	if err := sqlcgen.New(fixture.store.db).UpsertInventorySelection(context.Background(), sqlcgen.UpsertInventorySelectionParams{
		StoragePk:      fixture.storagePK(t),
		InventoryID:    id[:],
		ManifestSha256: storedDigest(strings.Repeat("a", 64)),
		PutInUseAt:     storedTime(inventoryTestTime),
	}); err != nil {
		t.Fatal(err)
	}
}

func (fixture settleFixture) writeFile(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture settleFixture) register(t *testing.T, path string, tags map[string]string) {
	t.Helper()
	registerTestPath(t, fixture.store, fixture.holder, path, storage.RegisterPathInput{Tags: tags}, inventoryTestTime)
}

// ended is how the first attempt of the active inventory id of the
// fixture's storage ended in status, with what that status holds.
func (fixture settleFixture) ended(id extid.Payload, status storage.InventoryStatus) storage.ListingSettlement {
	settlement := storage.ListingSettlement{ID: id, StorageID: fixture.bucket, Attempt: 1, Status: status, FinishedAt: inventoryTestTime}
	switch status {
	case storage.InventoryCompleted:
		count, size := int64(1), int64(1)
		settlement.Result = &storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: &count, SizeBytes: &size, ListingStartedAt: new(inventoryTestTime), ListingFinishedAt: inventoryTestTime, ManifestSHA256: strings.Repeat("b", 64)}
	case storage.InventoryFailed:
		settlement.ListingError = &storage.InventoryError{Code: "LISTING_FAILED"}
	}
	return settlement
}

// used is settlement, a listing of the whole storage that completed, put
// in use as the lister asks the settling transaction to put it.
func (fixture settleFixture) used(settlement storage.ListingSettlement) storage.ListingSettlement {
	handle := storage.InventoryHandleRecord{PublishedAt: inventoryTestTime, ManifestSHA256: settlement.Result.ManifestSHA256}
	use := testInventoryUse(settlement.StorageID, settlement.ID, handle)
	settlement.Use = &use
	return settlement
}

// settle settles an active inventory through SettleListing, with, in
// place of the lister's plan, the folders due for it when a holder is
// added (storage.OwnFolderRows), and checks that every file under the
// home is still there. It returns what retention deleted.
func (fixture settleFixture) settle(t *testing.T, settlement storage.ListingSettlement) []storage.ListingFiles {
	t.Helper()
	ctx := context.Background()
	queries := sqlcgen.New(fixture.store.db)
	storagePK, err := getStoragePK(ctx, queries, settlement.StorageID)
	if err != nil {
		t.Fatal(err)
	}
	own, err := ownStorage(ctx, queries, storagePK)
	if err != nil {
		t.Fatal(err)
	}
	plan := func(place storage.OwnFolderPlace, _ storage.ListedStorage) []storage.OwnFolderRow {
		ended := []storage.OwnInventoryFolder{{ID: settlement.ID, Status: settlement.Status}}
		return storage.OwnFolderRows(ctx, fixture.home, place, []storage.OwnStorageFolders{{Storage: own, Inventories: ended}})
	}

	before := fixture.files(t)
	settled, folders, err := fixture.store.SettleListing(ctx, settlement, fixture.home.Directory, plan)
	if err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}
	if after := fixture.files(t); !slices.Equal(after, before) {
		t.Fatalf("files after the settlement = %v, want %v", after, before)
	}
	return folders.Dropped
}

// files is every file under the home.
func (fixture settleFixture) files(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(fixture.home.Directory, func(name string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, name)
		}
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return files
}

func (fixture settleFixture) exists(t *testing.T, id extid.Payload) bool {
	t.Helper()
	_, err := sqlcgen.New(fixture.store.db).GetInventoryByID(context.Background(), id[:])
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return true
}

// tags is a holder row's direct tags, nil when the row is not registered.
func (fixture settleFixture) tags(t *testing.T, path string) map[string]string {
	t.Helper()
	ctx := context.Background()
	queries := sqlcgen.New(fixture.store.db)
	holderPK, err := getStoragePK(ctx, queries, fixture.holder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: holderPK, Path: path}); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	rows, err := queries.ListTagsForPaths(ctx, sqlcgen.ListTagsForPathsParams{StoragePk: holderPK, Paths: []string{path}})
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]string{}
	for _, row := range rows {
		tags[row.Key] = row.Value
	}
	return tags
}

func (fixture settleFixture) inventoryPath(id extid.Payload) string {
	return path.Join(fixture.folder, extid.NewInventoryID(id).String())
}

// TestRetentionDropsOnlyEarlierManagedListings settles a listing of the
// whole Bucket that was put in use, beside a foreign file, a folder holding
// an external listing and paths a person registered with tags, all under
// the holder, one at a dropped listing's folder: retention deletes the
// managed listings of the whole storage that ended, but the one taken out
// of use, with Varve's registrations of their folders, and returns what
// their lister wrote; it touches no file, nor the external listing, the
// listing of one prefix, or the person's paths. The
// folders above the inventory's are registered with their keys.
func TestRetentionDropsOnlyEarlierManagedListings(t *testing.T) {
	fixture := newSettleFixture(t)
	older := fixture.managed(t, 1, storage.InventoryCompleted)
	failed := fixture.managed(t, 2, storage.InventoryFailed)
	replaced := fixture.managed(t, 3, storage.InventoryCompleted)
	external := fixture.recorded(t, 4, "external", nil, filepath.Join(fixture.home.Directory, "inventories", fixture.bucket.String(), "imported"))
	prefix := "atlas/"
	scoped := fixture.recorded(t, 5, "managed", &prefix, "")
	fixture.inUse(t, replaced)
	completed := fixture.managed(t, 6, storage.InventoryRunning)

	bucketFolder := filepath.Join(fixture.home.Directory, "inventories", fixture.bucket.String())
	fixture.writeFile(t, filepath.Join(bucketFolder, "foreign.txt"))
	fixture.writeFile(t, filepath.Join(bucketFolder, "imported", "manifest.json"))
	registerTestInventoryFolder(t, fixture.store, fixture.holder, fixture.inventoryPath(older), older, map[string]string{"varve.in_use": "false", "note": "mine"})
	fixture.register(t, fixture.inventoryPath(failed), map[string]string{"owner": "dana"})
	fixture.register(t, fixture.inventoryPath(older)+"/notes", map[string]string{"owner": "dana"})
	fixture.register(t, fixture.folder+"/foreign.txt", map[string]string{"owner": "dana"})

	dropped := fixture.settle(t, fixture.used(fixture.ended(completed, storage.InventoryCompleted)))

	want := []storage.ListingFiles{
		{StorageID: fixture.bucket, InventoryID: older, Attempts: 1},
		{StorageID: fixture.bucket, InventoryID: failed, Attempts: 1},
	}
	slices.SortFunc(dropped, func(a, b storage.ListingFiles) int { return bytes.Compare(a.InventoryID[:], b.InventoryID[:]) })
	if !slices.Equal(dropped, want) {
		t.Fatalf("dropped = %+v, want %+v", dropped, want)
	}
	for id, kept := range map[extid.Payload]bool{older: false, failed: false, replaced: true, external: true, scoped: true, completed: true} {
		if fixture.exists(t, id) != kept {
			t.Fatalf("inventory %s exists = %v, want %v", extid.NewInventoryID(id), !kept, kept)
		}
	}

	if got := fixture.tags(t, fixture.inventoryPath(older)); got != nil {
		t.Fatalf("dropped folder's row = %v, want it gone", got)
	}
	for _, path := range []string{fixture.inventoryPath(older) + "/notes", fixture.inventoryPath(failed), fixture.folder + "/foreign.txt"} {
		if got := fixture.tags(t, path); !maps.Equal(got, map[string]string{"owner": "dana"}) {
			t.Fatalf("person's row %s = %v, want it kept", path, got)
		}
	}

	for _, path := range []string{"home", "home/inventories", fixture.folder, fixture.inventoryPath(completed)} {
		if fixture.tags(t, path) == nil {
			t.Fatalf("%s is not registered", path)
		}
	}
	storageTags := map[string]string{"varve.storage_id": fixture.bucket.String(), "varve.storage_slug": "bucket-c", "varve.storage_kind": "bucket", "varve.protocol": "gcs"}
	if got := fixture.tags(t, fixture.folder); !maps.Equal(got, storageTags) {
		t.Fatalf("storage folder = %v, want %v", got, storageTags)
	}
	if got := fixture.tags(t, "home/inventories"); !maps.Equal(got, map[string]string{"varve.contents": "inventories"}) {
		t.Fatalf("inventories = %v", got)
	}
	folderTags := map[string]string{"varve.in_use": "true", "varve.inventory_status": "completed"}
	if got := fixture.tags(t, fixture.inventoryPath(completed)); !maps.Equal(got, folderTags) {
		t.Fatalf("inventory folder = %v, want %v", got, folderTags)
	}
}

// TestARefusedUseDropsNothing settles a listing of the whole Bucket whose
// use was refused: no inventory is deleted, and its folder says it is not
// in use.
func TestARefusedUseDropsNothing(t *testing.T) {
	fixture := newSettleFixture(t)
	older := fixture.managed(t, 1, storage.InventoryCompleted)
	failed := fixture.managed(t, 2, storage.InventoryFailed)
	fixture.inUse(t, older)
	completed := fixture.managed(t, 3, storage.InventoryRunning)

	settlement := fixture.ended(completed, storage.InventoryCompleted)
	settlement.UseRefusal = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
	dropped := fixture.settle(t, settlement)
	if len(dropped) != 0 || !fixture.exists(t, older) || !fixture.exists(t, failed) {
		t.Fatalf("dropped = %+v, want nothing", dropped)
	}
	if got := fixture.tags(t, fixture.inventoryPath(completed))["varve.in_use"]; got != "false" {
		t.Fatalf("varve.in_use = %q, want false", got)
	}
}

func TestStorageInventoryRetention(t *testing.T) {
	for _, test := range []struct {
		policy       string
		keepOlder    bool
		keepReplaced bool
	}{
		{policy: "latest"},
		{policy: "two", keepReplaced: true},
		{policy: "all", keepOlder: true, keepReplaced: true},
	} {
		t.Run(test.policy, func(t *testing.T) {
			fixture := newSettleFixture(t)
			if _, err := fixture.store.db.ExecContext(t.Context(),
				"UPDATE storages SET inventory_retention = ? WHERE storage_pk = ?", test.policy, fixture.storagePK(t)); err != nil {
				t.Fatal(err)
			}

			older := fixture.managed(t, 1, storage.InventoryCompleted)
			replaced := fixture.managed(t, 2, storage.InventoryCompleted)
			fixture.inUse(t, replaced)
			external := fixture.recorded(t, 3, "external", nil, filepath.Join(fixture.home.Directory, "imported"))
			adopted := fixture.recorded(t, 4, "managed", nil, filepath.Join(fixture.home.Directory, "adopted"))
			refused := fixture.managed(t, 5, storage.InventoryRunning)

			settlement := fixture.ended(refused, storage.InventoryCompleted)
			settlement.UseRefusal = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}}
			if dropped := fixture.settle(t, settlement); len(dropped) != 0 {
				t.Fatalf("refused activation dropped %+v", dropped)
			}
			for _, id := range []extid.Payload{older, replaced, external, adopted, refused} {
				if !fixture.exists(t, id) {
					t.Fatalf("refused activation deleted %s", extid.NewInventoryID(id))
				}
			}
			if got := fixture.tags(t, fixture.inventoryPath(refused))["varve.in_use"]; got != "false" {
				t.Fatalf("refused listing varve.in_use = %q, want false", got)
			}

			completed := fixture.managed(t, 6, storage.InventoryRunning)
			dropped := fixture.settle(t, fixture.used(fixture.ended(completed, storage.InventoryCompleted)))

			var wantDropped []extid.Payload
			for _, inventory := range []struct {
				id   extid.Payload
				keep bool
			}{
				{older, test.keepOlder},
				{replaced, test.keepReplaced},
				{external, true},
				{adopted, true},
				{refused, test.keepOlder},
				{completed, true},
			} {
				if !inventory.keep {
					wantDropped = append(wantDropped, inventory.id)
				}
				if got := fixture.exists(t, inventory.id); got != inventory.keep {
					t.Errorf("inventory %s exists = %t, want %t", extid.NewInventoryID(inventory.id), got, inventory.keep)
				}
			}
			var gotDropped []extid.Payload
			for _, files := range dropped {
				gotDropped = append(gotDropped, files.InventoryID)
			}
			slices.SortFunc(gotDropped, func(a, b extid.Payload) int { return bytes.Compare(a[:], b[:]) })
			if !slices.Equal(gotDropped, wantDropped) {
				t.Errorf("dropped = %v, want %v", gotDropped, wantDropped)
			}
			if got := fixture.tags(t, fixture.inventoryPath(completed))["varve.in_use"]; got != "true" {
				t.Fatalf("completed listing varve.in_use = %q, want true", got)
			}
		})
	}
}

// TestRetentionKeepsTheInventoryInUse settles a listing put in use while
// the record has another in use: that one, taken out of use, stays.
func TestRetentionKeepsTheInventoryInUse(t *testing.T) {
	fixture := newSettleFixture(t)
	selected := fixture.managed(t, 1, storage.InventoryCompleted)
	fixture.inUse(t, selected)
	completed := fixture.managed(t, 2, storage.InventoryRunning)

	dropped := fixture.settle(t, fixture.used(fixture.ended(completed, storage.InventoryCompleted)))
	if len(dropped) != 0 || !fixture.exists(t, selected) {
		t.Fatalf("dropped = %+v, want the inventory in use kept", dropped)
	}
}

// TestRetentionKeepsAnAdoptedImport adopts a managed import at a folder
// of the Bucket's own, in use, then puts two newer listings of the whole
// Bucket in use in succession: the adopted import, and its folder's
// registration, stay, and no cleanup names a folder of it.
func TestRetentionKeepsAnAdoptedImport(t *testing.T) {
	fixture := newSettleFixture(t)
	location := filepath.Join(fixture.home.Directory, "inventories", fixture.bucket.String(), "copied-run")
	fixture.writeFile(t, filepath.Join(location, "manifest.json"))
	adopted := fixture.recorded(t, 1, "managed", nil, location)
	fixture.inUse(t, adopted)
	row := storage.OwnFolderRow{
		Path:       fixture.folder + "/copied-run",
		Tags:       map[string]string{"varve.in_use": "true"},
		Attributes: map[string]storage.AttributeValue{"varve.inventory_id": extid.NewInventoryID(adopted).String()},
	}
	if _, err := writeOwnFolderRows(context.Background(), sqlcgen.New(fixture.store.db), storage.OwnFolderPlace{Filesystem: fixture.holder}, []storage.OwnFolderRow{row}, inventoryTestTime); err != nil {
		t.Fatal(err)
	}

	first := fixture.managed(t, 2, storage.InventoryRunning)
	fixture.settle(t, fixture.used(fixture.ended(first, storage.InventoryCompleted)))
	second := fixture.managed(t, 3, storage.InventoryRunning)
	dropped := fixture.settle(t, fixture.used(fixture.ended(second, storage.InventoryCompleted)))

	if len(dropped) != 0 || !fixture.exists(t, adopted) {
		t.Fatalf("dropped = %+v, adopted kept = %v, want the adopted import kept", dropped, fixture.exists(t, adopted))
	}
	if got := fixture.tags(t, fixture.folder+"/copied-run"); !maps.Equal(got, map[string]string{"varve.in_use": "false"}) {
		t.Fatalf("adopted folder's row = %v, want it kept, not in use", got)
	}
}

// TestEveryWriterKeepsOneFolderInUse completes and selects a listing
// before the holder is added, then adds it, as a server does: event writer
// first, then the rows due. An adopted import is then selected and its
// event written, and then a newer listing is put in use by its settlement,
// which keeps the import and drops the first: after each step the
// selected inventory's folder says varve.in_use=true, every other
// registered one false, with no other in-use key.
func TestEveryWriterKeepsOneFolderInUse(t *testing.T) {
	ctx := context.Background()
	fixture := newSettleFixture(t)
	service := teststorage.New(fixture.store, storage.Machine{}, storage.Readers{}, func() time.Time { return inventoryTestTime }, nil)
	events := func() {
		t.Helper()
		if _, _, err := service.WriteResourceOwnFolders(ctx, fixture.home, &fixture.bucket); err != nil {
			t.Fatal(err)
		}
	}
	want := func(step string, folders map[string]string) {
		t.Helper()
		for folder, inUse := range folders {
			tags := fixture.tags(t, fixture.folder+"/"+folder)
			if _, other := tags["varve.inventory"]; other || tags["varve.in_use"] != inUse {
				t.Fatalf("%s: %s = %v, want varve.in_use=%s", step, folder, tags, inUse)
			}
		}
	}

	first := fixture.managed(t, 1, storage.InventoryCompleted)
	fixture.inUse(t, first)
	events()
	if _, err := service.WriteOwnFolders(ctx, fixture.home, fixture.holder); err != nil {
		t.Fatal(err)
	}
	firstFolder := extid.NewInventoryID(first).String()
	want("holder added", map[string]string{firstFolder: "true"})

	location := filepath.Join(fixture.home.Directory, "inventories", fixture.bucket.String(), "copied-run")
	fixture.writeFile(t, filepath.Join(location, "manifest.json"))
	adopted := fixture.recorded(t, 2, "managed", nil, location)
	fixture.inUse(t, adopted)
	events()
	want("import selected", map[string]string{firstFolder: "false", "copied-run": "true"})

	newer := fixture.managed(t, 3, storage.InventoryRunning)
	fixture.settle(t, fixture.used(fixture.ended(newer, storage.InventoryCompleted)))
	want("newer settled", map[string]string{"copied-run": "false", extid.NewInventoryID(newer).String(): "true"})
	if tags := fixture.tags(t, fixture.folder+"/"+firstFolder); tags != nil {
		t.Fatalf("newer settled: the dropped %s = %v, want it unregistered", firstFolder, tags)
	}
}

// TestASettlementLeavesAPersonsRowAtAHeldFolder puts an adopted import at
// copied-run in use, whose folder a person registered by hand: settling a
// newer listing of the whole storage leaves that row as the person wrote
// it, while a later one still rewrites the retained listing's folder.
func TestASettlementLeavesAPersonsRowAtAHeldFolder(t *testing.T) {
	fixture := newSettleFixture(t)
	location := filepath.Join(fixture.home.Directory, "inventories", fixture.bucket.String(), "copied-run")
	fixture.writeFile(t, filepath.Join(location, "photo.jpg"))
	adopted := fixture.recorded(t, 1, "managed", nil, location)
	fixture.inUse(t, adopted)
	persons := fixture.folder + "/copied-run"
	fixture.register(t, persons, map[string]string{"owner": "me"})

	newer := fixture.managed(t, 2, storage.InventoryRunning)
	fixture.settle(t, fixture.used(fixture.ended(newer, storage.InventoryCompleted)))
	if got := fixture.tags(t, persons); !maps.Equal(got, map[string]string{"owner": "me"}) {
		t.Fatalf("the person's row %s = %v, want only owner=me", persons, got)
	}

	newest := fixture.managed(t, 3, storage.InventoryRunning)
	fixture.settle(t, fixture.used(fixture.ended(newest, storage.InventoryCompleted)))
	if got := fixture.tags(t, fixture.inventoryPath(newer))["varve.in_use"]; got != "false" {
		t.Fatalf("the retained %s's varve.in_use = %q, want false", fixture.inventoryPath(newer), got)
	}
}

// TestALaterEndThroughALinkedHomeWritesNothing registers an inventory's
// folder on its first end, interrupted, resumes it, then moves the home
// away and leaves a symlink to it in its place: a later end refuses the
// home and leaves the row as it was.
func TestALaterEndThroughALinkedHomeWritesNothing(t *testing.T) {
	fixture := newSettleFixture(t)
	failed := fixture.managed(t, 1, storage.InventoryRunning)
	fixture.settle(t, fixture.ended(failed, storage.InventoryInterrupted))
	resumeAttempt(t, fixture.store, fixture.bucket, failed, 2, true)
	before := fixture.tags(t, fixture.inventoryPath(failed))
	if before == nil {
		t.Fatal("the first end registered no folder")
	}

	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(fixture.home.Directory, moved); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, moved, fixture.home.Directory)
	later := fixture.ended(failed, storage.InventoryCanceled)
	later.Attempt = 2
	fixture.settle(t, later)
	if got := fixture.tags(t, fixture.inventoryPath(failed)); !maps.Equal(got, before) {
		t.Fatalf("folder's row = %v, want it unchanged at %v", got, before)
	}
}

// TestAPrefixListingDropsNothing injects a managed row with a prefix to check
// that settling it preserves the other listings and leaves it out of use.
func TestAPrefixListingDropsNothing(t *testing.T) {
	fixture := newSettleFixture(t)
	atlas, other := "atlas/", "other/"
	earlier := fixture.recorded(t, 1, "managed", &atlas, "")
	another := fixture.recorded(t, 2, "managed", &other, "")
	whole := fixture.managed(t, 3, storage.InventoryFailed)
	external := fixture.recorded(t, 4, "external", &atlas, filepath.Join(t.TempDir(), "elsewhere"))
	completed := fixture.managed(t, 5, storage.InventoryRunning)
	// A create request always records a whole-storage listing.
	if _, err := fixture.store.db.Exec("UPDATE inventories SET scope_prefix = ? WHERE inventory_id = ?", atlas, completed[:]); err != nil {
		t.Fatal(err)
	}

	if dropped := fixture.settle(t, fixture.ended(completed, storage.InventoryCompleted)); len(dropped) != 0 {
		t.Fatalf("dropped = %+v, want nothing", dropped)
	}
	for _, id := range []extid.Payload{earlier, another, whole, external, completed} {
		if !fixture.exists(t, id) {
			t.Fatalf("inventory %s was deleted", extid.NewInventoryID(id))
		}
	}
	if got := fixture.tags(t, fixture.inventoryPath(completed))["varve.in_use"]; got != "false" {
		t.Fatalf("varve.in_use = %q, want false", got)
	}
}

// TestALaterEndRewritesTheFolderStatus settles an inventory again, as a
// resumed one ends: its registered folder gets the new status. A failed
// listing drops nothing.
func TestALaterEndRewritesTheFolderStatus(t *testing.T) {
	fixture := newSettleFixture(t)
	older := fixture.managed(t, 1, storage.InventoryCompleted)
	failed := fixture.managed(t, 2, storage.InventoryRunning)
	fixture.settle(t, fixture.ended(failed, storage.InventoryInterrupted))
	if got := fixture.tags(t, fixture.inventoryPath(failed))["varve.inventory_status"]; got != "interrupted" {
		t.Fatalf("first end: varve.inventory_status = %q, want interrupted", got)
	}

	resumeAttempt(t, fixture.store, fixture.bucket, failed, 2, true)
	later := fixture.ended(failed, storage.InventoryFailed)
	later.Attempt = 2
	if dropped := fixture.settle(t, later); len(dropped) != 0 || !fixture.exists(t, older) {
		t.Fatalf("dropped = %+v, want nothing", dropped)
	}
	if got := fixture.tags(t, fixture.inventoryPath(failed))["varve.inventory_status"]; got != "failed" {
		t.Fatalf("varve.inventory_status = %q, want failed", got)
	}
}

// TestSettlingKeepsAPersonsHomeDescription registers the home with a
// person's description before an inventory first ends: it stays theirs,
// and the folders a person had unregistered above the inventory's are
// registered again.
func TestSettlingKeepsAPersonsHomeDescription(t *testing.T) {
	ctx := context.Background()
	fixture := newSettleFixture(t)
	description := "mine"
	registerTestPath(t, fixture.store, fixture.holder, "home", storage.RegisterPathInput{Description: &description}, time.Now())
	completed := fixture.managed(t, 1, storage.InventoryRunning)

	fixture.settle(t, fixture.ended(completed, storage.InventoryFailed))
	for _, path := range []string{"home/inventories", fixture.folder, fixture.inventoryPath(completed)} {
		if fixture.tags(t, path) == nil {
			t.Fatalf("%s is not registered", path)
		}
	}
	row, err := fixture.store.GetRegisteredPath(ctx, fixture.holder.Owner(), "home")
	if err != nil || row.Description == nil || *row.Description != description {
		t.Fatalf("home = (%+v, %v), want the person's description", row, err)
	}
}

// TestRenamesRewriteTheSettledStorageFolder settles a listing of the
// Filesystem that holds the home: its own folder carries the storage's and
// the machine's slugs, and renaming either rewrites the tag in the
// rename's transaction.
func TestRenamesRewriteTheSettledStorageFolder(t *testing.T) {
	ctx := context.Background()
	fixture := newSettleFixture(t)
	fixture.bucket = fixture.holder
	fixture.folder = "home/inventories/" + fixture.holder.String()
	failed := fixture.managed(t, 1, storage.InventoryRunning)
	fixture.settle(t, fixture.ended(failed, storage.InventoryFailed))

	want := map[string]string{"varve.storage_id": fixture.holder.String(), "varve.storage_slug": "work", "varve.storage_kind": "filesystem", "varve.machine_slug": testOwnMachine.Name}
	if got := fixture.tags(t, fixture.folder); !maps.Equal(got, want) {
		t.Fatalf("storage folder = %v, want %v", got, want)
	}

	rename := func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.Slug = new("cold")
		return current, nil
	}
	if _, err := fixture.store.UpdateStorage(ctx, storage.StorageRef{ID: &fixture.holder}, time.Now(), rename, storage.UpdateStorageOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.UpdateMachine(ctx, testOwnMachine.ID, storage.MachineUpdate{Slug: new("box")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	want["varve.storage_slug"], want["varve.machine_slug"] = "cold", "box"
	if got := fixture.tags(t, fixture.folder); !maps.Equal(got, want) {
		t.Fatalf("storage folder after the renames = %v, want %v", got, want)
	}
}

// TestAFirstSlugTagsTheSettledStorageFolder settles a listing of a
// Filesystem that has no slug, whose own folder then carries none, and
// gives it its first: the tag is written in that transaction.
func TestAFirstSlugTagsTheSettledStorageFolder(t *testing.T) {
	ctx := context.Background()
	fixture := newSettleFixtureNamed(t, nil)
	fixture.bucket = fixture.holder
	fixture.folder = "home/inventories/" + fixture.holder.String()
	failed := fixture.managed(t, 1, storage.InventoryRunning)
	fixture.settle(t, fixture.ended(failed, storage.InventoryFailed))

	want := map[string]string{"varve.storage_id": fixture.holder.String(), "varve.storage_kind": "filesystem", "varve.machine_slug": testOwnMachine.Name}
	if got := fixture.tags(t, fixture.folder); !maps.Equal(got, want) {
		t.Fatalf("storage folder = %v, want %v", got, want)
	}

	name := func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.Slug = new("cold")
		return current, nil
	}
	if _, err := fixture.store.UpdateStorage(ctx, storage.StorageRef{ID: &fixture.holder}, time.Now(), name, storage.UpdateStorageOptions{}); err != nil {
		t.Fatal(err)
	}
	want["varve.storage_slug"] = "cold"
	if got := fixture.tags(t, fixture.folder); !maps.Equal(got, want) {
		t.Fatalf("storage folder after the first slug = %v, want %v", got, want)
	}
}

// TestSettlementLeavesAPersonsEarlierRowAtItsFolder registers an
// inventory's folder by hand before the inventory first ends: settlement
// does not claim that row, and deleting the inventory leaves it as the
// person wrote it.
func TestSettlementLeavesAPersonsEarlierRowAtItsFolder(t *testing.T) {
	fixture := newSettleFixture(t)
	canceled := fixture.managed(t, 1, storage.InventoryRunning)
	mine := map[string]string{"owner": "me"}
	fixture.register(t, fixture.inventoryPath(canceled), mine)

	fixture.settle(t, fixture.ended(canceled, storage.InventoryCanceled))
	if got := fixture.tags(t, fixture.inventoryPath(canceled)); !maps.Equal(got, mine) {
		t.Fatalf("person's row after settlement = %v, want %v", got, mine)
	}

	if _, _, err := fixture.store.DeleteInventory(context.Background(), canceled, fixture.home.Directory); err != nil {
		t.Fatal(err)
	}
	if got := fixture.tags(t, fixture.inventoryPath(canceled)); !maps.Equal(got, mine) {
		t.Fatalf("person's row after the delete = %v, want %v", got, mine)
	}
}
