// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// homeName is the home's folder inside the folder a test's Filesystem is
// added at.
const homeName = "varve-home"

// The keys and values of Varve's own rows, as a reader sees them.
const (
	stateKey    = "varve.in_use"
	inUse       = "true"
	notInUse    = "false"
	inventoryID = "varve.inventory_id"
)

// openRecordInside opens a record whose home is homeName inside a fresh
// folder, and returns the record, the home and that folder.
func openRecordInside(t *testing.T) (*v1Record, Home, string) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "outer")
	home := Home(filepath.Join(parent, homeName))
	return openV1RecordAt(t, home), home, parent
}

// addFilesystemAt adds a Filesystem at directory and returns its ID.
func addFilesystemAt(t *testing.T, selected *v1Record, directory string) extid.StorageID {
	t.Helper()
	return swathtest.StorageIDOf(t, selected.AddFilesystem(t, directory))
}

// registerAllOwnFolders writes Varve's own rows as a server start does,
// through the own-folder writer the server runs.
func registerAllOwnFolders(selected *v1Record) {
	newOwnFolders(selected.home, selected.backend.Service, nil).RegisterAll(context.Background())
}

// assertFolderRow checks an inventory folder's registered path: its
// attribute names the inventory, and its direct tag is state.
func assertFolderRow(t *testing.T, selected *v1Record, filesystem extid.StorageID, path, inventory, state string) {
	t.Helper()
	detail, err := selected.Path(context.Background(), filesystem.String(), path)
	if err != nil {
		t.Fatalf("folder row %s = %v", path, err)
	}
	tag, tagged := detail.Tags[stateKey]
	if detail.Attributes[inventoryID] != inventory || !tagged || tag != state {
		t.Fatalf("folder row %s = attributes %v, tags %+v; want %s and a direct %s", path, detail.Attributes, detail.Tags, inventory, state)
	}
}

// assertNotRegistered fails when path is a registered path of filesystem.
func assertNotRegistered(t *testing.T, selected *v1Record, filesystem extid.StorageID, path string) {
	t.Helper()
	if read, err := selected.Path(context.Background(), filesystem.String(), path); err == nil {
		t.Fatalf("%s is registered: %+v", path, read)
	}
}

// assertUnobserved fails unless path is a registered path of filesystem
// with no observation.
func assertUnobserved(t *testing.T, selected *v1Record, filesystem extid.StorageID, path string) {
	t.Helper()
	if row, err := selected.Path(context.Background(), filesystem.String(), path); err != nil || row.Observation != nil {
		t.Fatalf("row %s = (%+v, %v), want it registered and unobserved", path, row, err)
	}
}

// directTags is a row's direct varve. tags and its attributes.
func directTags(t *testing.T, selected *v1Record, filesystem extid.StorageID, path string) map[string]string {
	t.Helper()
	row, err := selected.Path(context.Background(), filesystem.String(), path)
	if err != nil {
		t.Fatalf("row %s = %v", path, err)
	}
	keys := map[string]string{}
	for key, value := range row.Tags {
		if strings.HasPrefix(key, "varve.") {
			keys[key] = value
		}
	}
	for key, value := range row.Attributes {
		keys[key] = fmt.Sprint(value)
	}
	return keys
}

// registeredRows is every registered path of the record, Varve's own
// included, each with its description, direct tags and attributes as one
// comparable string.
func registeredRows(t *testing.T, selected *v1Record) map[string]string {
	t.Helper()
	include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeItems}
	limit := 200
	page, err := selected.Query(context.Background(), apiv1.PathQuery{Include: &include, Limit: &limit, Filter: &apiv1.PathFilter{IncludeVarve: new(true)}})
	if err != nil {
		t.Fatal(err)
	}
	if page.NextCursor != nil {
		t.Fatalf("more than %d registered paths", limit)
	}
	rows := map[string]string{}
	for _, item := range page.Items {
		var state []string
		if item.Description != nil {
			state = append(state, *item.Description)
		}
		for key, value := range item.Tags {
			state = append(state, key+"="+value)
		}
		for key, value := range item.Attributes {
			state = append(state, fmt.Sprintf("%s=%v", key, value))
		}
		slices.Sort(state)
		rows[item.StorageID+":"+item.Path] = strings.Join(state, " ")
	}
	return rows
}

// filesystemIDs lists the Filesystem IDs in the record.
func filesystemIDs(t *testing.T, selected *v1Record) []string {
	t.Helper()
	response, err := selected.Client.ListStorageWithResponse(context.Background(), &apiv1.ListStorageParams{})
	if err != nil {
		t.Fatal(err)
	}
	page, err := swathtest.FirstBody(response.StatusCode(), response.Body, response.JSON200)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, item := range page.Items {
		if item.Kind == apiv1.StorageKindFilesystem {
			ids = append(ids, item.ID)
		}
	}
	return ids
}

// listedFilesystem adds a new empty directory as a Filesystem, lists it
// once as a new inventory, which is put in use, and returns the Filesystem
// and the inventory's ID: a managed inventory with its folder in the home.
func listedFilesystem(t *testing.T, selected *v1Record) (extid.StorageID, string) {
	t.Helper()
	id, _ := selected.InventoryFilesystemID(t)
	return id, requestListing(t, selected, id)
}

// openHeldRecordInside opens a record whose home is homeName inside a fresh
// folder, with held wrapping its repository so a test can run one step at the
// entry of the next WriteResourceOwnFolders transaction.
func openHeldRecordInside(t *testing.T) (*v1Record, Home, string, *heldOwnFolderStore) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "outer")
	home := Home(filepath.Join(parent, homeName))
	store, err := sqlite.Open(t.Context(), home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	held := &heldOwnFolderStore{Store: store}
	record := composeOver(store, held, testMachine(), localfs.NewSource("test"), home, "test", teststorage.CursorSecret(), listingread.Options{})
	backend := record.backend()
	closeRecord := closeAfterListings(backend, record.close)
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	backend.Service.SetPlacement(ownClient)
	return v1Over(t, backend, home), home, parent, held
}

// TestOwnFoldersAreRegisteredInTheFilesystemThatHoldsTheHome lists a
// Filesystem in a home that lies inside two Filesystems, the outer one
// added last: the deepest gets the home with its description, db and
// inventories with what they hold, the listed Filesystem's folder with
// what it is and the inventory's folder with its ID and state. The home
// and db, registered when the Filesystem was added, are not observed
// (the folders registered when the listing settles are observed after it
// commits: TestSettlementObservesTheFoldersItRegisters). A later
// inventory put in use moves in-use to it. Writing
// again changes nothing, and no Filesystem is ever added for the home.
func TestOwnFoldersAreRegisteredInTheFilesystemThatHoldsTheHome(t *testing.T) {
	ctx := context.Background()
	selected, _, parent := openRecordInside(t)
	holding := addFilesystemAt(t, selected, parent)
	outer := addFilesystemAt(t, selected, filepath.Dir(parent))

	target, first := listedFilesystem(t, selected)
	resourceFolder := homeName + "/inventories/" + target.String()
	assertFolderRow(t, selected, holding, resourceFolder+"/"+first, first, inUse)

	read, err := selected.GetStorage(ctx, target.String())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"varve.storage_id":   target.String(),
		"varve.storage_kind": "filesystem",
		"varve.machine_slug": machineSlug(t, selected, read),
	}
	if read.Slug != nil {
		want["varve.storage_slug"] = *read.Slug
	}
	if got := directTags(t, selected, holding, resourceFolder); !maps.Equal(got, want) {
		t.Fatalf("Filesystem's folder = %v, want %v", got, want)
	}
	for path, contents := range map[string]string{homeName + "/db": "database", homeName + "/inventories": "inventories"} {
		if got := directTags(t, selected, holding, path); !maps.Equal(got, map[string]string{"varve.contents": contents}) {
			t.Fatalf("row %s = %v, want varve.contents=%s", path, got, contents)
		}
	}
	homeRow, err := selected.Path(ctx, holding.String(), homeName)
	if err != nil || homeRow.Description == nil || *homeRow.Description != "Varve's record: its database and its inventories." {
		t.Fatalf("home row = (%+v, %v), want its description", homeRow, err)
	}
	assertNotRegistered(t, selected, outer, "outer/"+homeName)

	for _, path := range []string{homeName, homeName + "/db"} {
		assertUnobserved(t, selected, holding, path)
	}

	// A second listing put in use takes in-use from the first.
	newer := requestListing(t, selected, target)
	assertFolderRow(t, selected, holding, resourceFolder+"/"+newer, newer, inUse)
	assertFolderRow(t, selected, holding, resourceFolder+"/"+first, first, notInUse)

	// Writing again, by putting the inventory in use again and by a server
	// start, changes nothing.
	before := registeredRows(t, selected)
	if _, err := selected.UpdateStorage(ctx, target.String(), apiv1.StoragePatch{InventoryID: wire.Of(newer)}); err != nil {
		t.Fatal(err)
	}
	registerAllOwnFolders(selected)
	if after := registeredRows(t, selected); !maps.Equal(after, before) {
		t.Fatalf("rows after writing again = %v, want %v", after, before)
	}

	if count := len(filesystemIDs(t, selected)); count != 3 {
		t.Fatalf("%d Filesystems, want only the three added", count)
	}
}

// machineSlug is the slug of the machine of a Filesystem the v1 API
// answered.
func machineSlug(t *testing.T, selected *v1Record, filesystem apiv1.Storage) string {
	t.Helper()
	response, err := selected.Client.GetMachineWithResponse(context.Background(), swathtest.FilesystemSettings(t, filesystem).MachineID)
	if err != nil {
		t.Fatal(err)
	}
	machine, err := swathtest.FirstBody(response.StatusCode(), response.Body, response.JSON200)
	if err != nil {
		t.Fatal(err)
	}
	return machine.Slug
}

// TestOwnFoldersWaitForTheFilesystemThatHoldsTheHome records an inventory
// while no Filesystem holds the home: nothing is written and no Filesystem
// is added. Adding the Filesystem that holds the home registers the
// folders right after.
func TestOwnFoldersWaitForTheFilesystemThatHoldsTheHome(t *testing.T) {
	selected, _, parent := openRecordInside(t)
	target, listed := listedFilesystem(t, selected)
	for row := range registeredRows(t, selected) {
		if !strings.HasSuffix(row, ":") {
			t.Fatalf("registered %s with no Filesystem holding the home", row)
		}
	}
	if ids := filesystemIDs(t, selected); len(ids) != 1 || ids[0] != target.String() {
		t.Fatalf("Filesystem IDs = %v, want only %s", ids, target)
	}

	holding := addFilesystemAt(t, selected, parent)
	assertFolderRow(t, selected, holding, homeName+"/inventories/"+target.String()+"/"+listed, listed, inUse)
}

// TestServerStartRegistersOwnFolders opens a record whose Filesystem
// holding the home was added without Varve's own folders, as by a version
// that did not register them: a server start registers them.
func TestServerStartRegistersOwnFolders(t *testing.T) {
	ctx := context.Background()
	parent := filepath.Join(t.TempDir(), "outer")
	home := Home(filepath.Join(parent, homeName))

	backend, closeRecord, err := OpenBackendWith(ctx, home, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	target, listed := listedFilesystem(t, v1Over(t, backend, home))
	if err := closeRecord(); err != nil {
		t.Fatal(err)
	}
	holding := addFilesystemWithoutOwnFolders(t, home, parent)

	selected := openV1RecordAt(t, home)
	path := homeName + "/inventories/" + target.String() + "/" + listed
	assertNotRegistered(t, selected, holding, path)

	registerAllOwnFolders(selected)
	assertFolderRow(t, selected, holding, path, listed, inUse)
}

// endedInventory records, through a second connection, a managed inventory
// of storageID that ended in status, makes its folder in the home and
// returns its ID.
func endedInventory(t *testing.T, home Home, storageID extid.StorageID, value byte, status storage.InventoryStatus) string {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().UTC()
	id := extid.Payload{0xc0, value}
	if _, created, err := store.InsertPendingInventory(ctx, storage.PendingInventory{ID: id, StorageID: storageID, RequestedAt: now}); err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}
	settlement := storage.ListingSettlement{
		ID:           id,
		StorageID:    storageID,
		Attempt:      1,
		Status:       status,
		FinishedAt:   now,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED"},
	}
	noFolders := func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil }
	if settled, _, err := store.SettleListing(ctx, settlement, "", noFolders); err != nil || !settled {
		t.Fatalf("settle = (%t, %v)", settled, err)
	}
	if err := os.MkdirAll(storage.InventoryFolder(string(home), storageID, id), 0o700); err != nil {
		t.Fatal(err)
	}
	return extid.NewInventoryID(id).String()
}

// TestAddingTheHolderRegistersTheDueFolders records ended inventories of a
// Bucket and of another Filesystem while no Filesystem holds the home:
// nothing is registered. Adding the Filesystem that holds the home
// registers the home with its description, db, inventories, each
// storage's own folder and each inventory's folder, with their keys as the
// record stands, and none of them measured.
func TestAddingTheHolderRegistersTheDueFolders(t *testing.T) {
	ctx := context.Background()
	selected, home, parent := openRecordInside(t)
	bucket := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))
	other := addFilesystemAt(t, selected, t.TempDir())
	failed := endedInventory(t, home, bucket, 1, storage.InventoryFailed)
	canceled := endedInventory(t, home, bucket, 2, storage.InventoryCanceled)
	interrupted := endedInventory(t, home, other, 3, storage.InventoryInterrupted)
	if rows := ownRows(t, selected); len(rows) != 0 {
		t.Fatalf("registered %v with no Filesystem holding the home", rows)
	}

	holding := addFilesystemAt(t, selected, parent)
	inventories := homeName + "/inventories"
	machine, err := selected.GetStorage(ctx, other.String())
	if err != nil {
		t.Fatal(err)
	}
	bucketRead, err := selected.GetStorage(ctx, bucket.String())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]string{
		homeName + "/db": {"varve.contents": "database"},
		inventories:      {"varve.contents": "inventories"},
		inventories + "/" + bucket.String(): {
			"varve.storage_id": bucket.String(), "varve.storage_slug": *bucketRead.Slug, "varve.storage_kind": "bucket", "varve.protocol": "s3",
		},
		inventories + "/" + other.String(): {
			"varve.storage_id": other.String(), "varve.storage_kind": "filesystem", "varve.machine_slug": machineSlug(t, selected, machine),
		},
		inventories + "/" + bucket.String() + "/" + failed:     {"varve.in_use": "false", "varve.inventory_status": "failed", "varve.inventory_id": failed},
		inventories + "/" + bucket.String() + "/" + canceled:   {"varve.in_use": "false", "varve.inventory_status": "canceled", "varve.inventory_id": canceled},
		inventories + "/" + other.String() + "/" + interrupted: {"varve.in_use": "false", "varve.inventory_status": "interrupted", "varve.inventory_id": interrupted},
	}
	for path, keys := range want {
		if got := directTags(t, selected, holding, path); !maps.Equal(got, keys) {
			t.Fatalf("row %s = %v, want %v", path, got, keys)
		}
		assertUnobserved(t, selected, holding, path)
	}
	homeRow, err := selected.Path(ctx, holding.String(), homeName)
	if err != nil || homeRow.Description == nil || *homeRow.Description != "Varve's record: its database and its inventories." {
		t.Fatalf("home row = (%+v, %v), want its description", homeRow, err)
	}
	if rows := ownRows(t, selected); len(rows) != len(want)+1 {
		t.Fatalf("registered %v, want %d rows", rows, len(want)+1)
	}
}

// TestAnInventoryFolderThatIsGoneLeavesItsAncestorsDue records an ended
// inventory, then removes its folder from the disk and leaves its
// storage's own folder and inventories: adding the Filesystem that holds
// the home registers both of them, with their keys, and not the missing
// folder.
func TestAnInventoryFolderThatIsGoneLeavesItsAncestorsDue(t *testing.T) {
	selected, home, parent := openRecordInside(t)
	bucket := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))
	id := endedInventory(t, home, bucket, 1, storage.InventoryFailed)
	if err := os.Remove(filepath.Join(home.InventoriesDirectory(), bucket.String(), id)); err != nil {
		t.Fatal(err)
	}

	holding := addFilesystemAt(t, selected, parent)
	storageFolder := homeName + "/inventories/" + bucket.String()
	if got := directTags(t, selected, holding, homeName+"/inventories"); !maps.Equal(got, map[string]string{"varve.contents": "inventories"}) {
		t.Fatalf("inventories = %v, want it registered", got)
	}
	if got := directTags(t, selected, holding, storageFolder)["varve.storage_id"]; got != bucket.String() {
		t.Fatalf("storage folder's varve.storage_id = %q, want it registered", got)
	}
	assertNotRegistered(t, selected, holding, storageFolder+"/"+id)
}

// TestAnInventoryFolderReachedThroughASymlinkGetsNoRow records an ended
// inventory whose folder is then moved out of the home and replaced by a
// symlink: adding the Filesystem that holds the home registers no row for
// that folder, and still registers its storage's own folder.
func TestAnInventoryFolderReachedThroughASymlinkGetsNoRow(t *testing.T) {
	selected, home, parent := openRecordInside(t)
	bucket := swathtest.StorageIDOf(t, selected.SwathTestBucket(t, "fixture-bucket"))
	id := endedInventory(t, home, bucket, 1, storage.InventoryFailed)
	folder := filepath.Join(home.InventoriesDirectory(), bucket.String(), id)
	outside := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(folder, outside); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, folder)

	holding := addFilesystemAt(t, selected, parent)
	storageFolder := homeName + "/inventories/" + bucket.String()
	assertNotRegistered(t, selected, holding, storageFolder+"/"+id)
	if _, err := selected.Path(context.Background(), holding.String(), storageFolder); err != nil {
		t.Fatalf("storage folder = %v, want it registered", err)
	}
}

// ownRows are the registered rows below a storage's root.
func ownRows(t *testing.T, selected *v1Record) []string {
	t.Helper()
	var rows []string
	for row := range registeredRows(t, selected) {
		if !strings.HasSuffix(row, ":") {
			rows = append(rows, row)
		}
	}
	return rows
}

// TestFixedOwnFoldersNeedNoInventory adds the Filesystem that holds the
// home to a record with no inventory: the home and db are registered at
// once, inventories, not yet a folder, is not, and nothing is measured.
func TestFixedOwnFoldersNeedNoInventory(t *testing.T) {
	selected, home, parent := openRecordInside(t)
	if _, err := os.Lstat(home.InventoriesDirectory()); err == nil {
		t.Fatal("a new record has an inventories folder")
	}
	holding := addFilesystemAt(t, selected, parent)
	assertNotRegistered(t, selected, holding, homeName+"/inventories")

	for _, path := range []string{homeName, homeName + "/db"} {
		assertUnobserved(t, selected, holding, path)
	}
}

// TestAHomeReachedThroughASymlinkListsAndGetsNoRows opens a record whose
// home's path goes through a symlink: it lists a Filesystem and puts the
// listing in use, read from the resolved home, and that process registers
// none of Varve's folders, whatever the symlink points at.
func TestAHomeReachedThroughASymlinkListsAndGetsNoRows(t *testing.T) {
	base := t.TempDir()
	parent := filepath.Join(base, "outer")
	if err := os.MkdirAll(filepath.Join(parent, homeName), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	testtemp.DirectoryLink(t, filepath.Join(parent, homeName), link)

	selected := openV1RecordAt(t, Home(link))
	holding := addFilesystemAt(t, selected, parent)
	listedFilesystem(t, selected)
	registerAllOwnFolders(selected)
	for row := range registeredRows(t, selected) {
		if !strings.HasSuffix(row, ":") {
			t.Fatalf("registered %s through a home reached by a symlink", row)
		}
	}
	assertNotRegistered(t, selected, holding, homeName)
}

// TestAMovedHolderGetsNoOwnRows moves the Filesystem that holds the home
// elsewhere just before Varve writes its rows: the write finds no
// Filesystem holding the home and writes nothing.
func TestAMovedHolderGetsNoOwnRows(t *testing.T) {
	selected, home, parent, held := openHeldRecordInside(t)
	target, _ := listedFilesystem(t, selected)
	elsewhere := t.TempDir()
	held.once(func() {
		moveFilesystem(t, home, fileuri.FromPath(parent), fileuri.FromPath(elsewhere))
	})

	holding := addFilesystemAt(t, selected, parent)
	read, err := selected.GetStorage(context.Background(), holding.String())
	if err != nil || swathtest.FilesystemSettings(t, read).Path != elsewhere {
		t.Fatalf("Filesystem = (%+v, %v), want it moved", read, err)
	}
	for _, path := range []string{homeName, homeName + "/db", homeName + "/inventories", homeName + "/inventories/" + target.String()} {
		assertNotRegistered(t, selected, holding, path)
	}
}

// TestAPersonsHomeDescriptionIsKept has a person describe the home's row
// just before Varve writes it: the description is the person's.
func TestAPersonsHomeDescriptionIsKept(t *testing.T) {
	ctx := context.Background()
	selected, _, parent, held := openHeldRecordInside(t)
	target, _ := listedFilesystem(t, selected)
	var holding extid.StorageID
	held.once(func() {
		response, err := selected.Client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{})
		if err != nil || response.JSON200 == nil || len(response.JSON200.Items) != 2 {
			t.Fatalf("storage = (%s, %v)", response.Body, err)
		}
		for _, item := range response.JSON200.Items {
			if item.ID != target.String() {
				holding = swathtest.StorageIDOf(t, item)
			}
		}
		if _, err := selected.Register(ctx, holding.String(), apiv1.CreatePathRequest{Path: homeName, Description: wire.Of("mine"), Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	})

	addFilesystemAt(t, selected, parent)
	row, err := selected.Path(ctx, holding.String(), homeName)
	if err != nil || row.Description == nil || *row.Description != "mine" {
		t.Fatalf("home row = (%+v, %v), want the person's description", row, err)
	}
}

// TestOverlappingEventsLeaveOneFolderInUse puts a newer inventory in use
// while a server start's write of the older one's rows waits: both done,
// only the newer folder is in-use.
func TestOverlappingEventsLeaveOneFolderInUse(t *testing.T) {
	ctx := context.Background()
	selected, _, parent, held := openHeldRecordInside(t)
	holding := addFilesystemAt(t, selected, parent)
	target, older := listedFilesystem(t, selected)
	newer := requestListing(t, selected, target)
	if _, err := selected.UpdateStorage(ctx, target.String(), apiv1.StoragePatch{InventoryID: wire.Of(older)}); err != nil {
		t.Fatal(err)
	}

	held.once(func() {
		if _, err := selected.UpdateStorage(ctx, target.String(), apiv1.StoragePatch{InventoryID: wire.Of(newer)}); err != nil {
			t.Error(err)
		}
	})
	registerAllOwnFolders(selected)

	folder := homeName + "/inventories/" + target.String()
	assertFolderRow(t, selected, holding, folder+"/"+newer, newer, inUse)
	assertFolderRow(t, selected, holding, folder+"/"+older, older, notInUse)
}

// TestAFolderReachedThroughASymlinkGetsNoRow lists a Filesystem, then
// moves the inventory's folder out of the home and leaves a symlink at it:
// adding the Filesystem that holds the home registers no row for that
// folder, and registers its storage's folder and inventories, which are
// due while the storage has an ended managed inventory (updateStorage,
// Varve's folders for inventories).
func TestAFolderReachedThroughASymlinkGetsNoRow(t *testing.T) {
	selected, home, parent := openRecordInside(t)
	target, listed := listedFilesystem(t, selected)
	folder := filepath.Join(home.InventoriesDirectory(), target.String(), listed)
	outside := filepath.Join(t.TempDir(), "moved-run")
	if err := os.Rename(folder, outside); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, outside, folder)

	holding := addFilesystemAt(t, selected, parent)
	assertNotRegistered(t, selected, holding, homeName+"/inventories/"+target.String()+"/"+listed)
	for _, path := range []string{homeName + "/inventories/" + target.String(), homeName + "/inventories", homeName + "/db"} {
		if _, err := selected.Path(context.Background(), holding.String(), path); err != nil {
			t.Fatalf("%s = %v, want it registered", path, err)
		}
	}
}

// TestAHomeReplacedBySymlinkGetsNoRows opens a record, then moves its home
// away and leaves a symlink to another folder with a db folder in its
// place: adding the Filesystem that holds the home's path registers
// nothing.
func TestAHomeReplacedBySymlinkGetsNoRows(t *testing.T) {
	selected, home, parent := recordForHomeSwap(t)
	base := t.TempDir()
	if err := os.Rename(string(home), filepath.Join(base, "moved")); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(base, "other")
	if err := os.MkdirAll(filepath.Join(other, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, other, string(home))

	holding := addFilesystemAt(t, selected, parent)
	for _, path := range []string{homeName, homeName + "/db"} {
		assertNotRegistered(t, selected, holding, path)
	}
}

// TestASearchOnlyFolderIsRegistered makes db searchable but not readable:
// it is still registered, since entering a folder needs only search
// permission. (Fifth check.)
func TestASearchOnlyFolderIsRegistered(t *testing.T) {
	selected, home, parent := openRecordInside(t)
	database := filepath.Dir(home.DatabasePath())
	testtemp.SearchOnly(t, database)

	holding := addFilesystemAt(t, selected, parent)
	if _, err := selected.Path(context.Background(), holding.String(), homeName+"/db"); err != nil {
		t.Fatalf("db = %v, want it registered", err)
	}
}

// moveFilesystem moves the Filesystem at from to to in home's record, as a
// marker move commits it, through a second connection.
func moveFilesystem(t *testing.T, home Home, from, to string) {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	record, err := store.GetFilesystemByLocator(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	id := (storage.Resource{Filesystem: &record}).ID()
	moved, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, time.Now().UTC(), func(resource storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		resource.Filesystem.DeclaredLocator = to
		resource.Filesystem.CurrentLocator = to
		resource.Filesystem.MarkerExpected = true
		return resource, nil
	}, storage.UpdateStorageOptions{})
	if err != nil || moved.Filesystem.CurrentLocator != to {
		t.Fatalf("move = (%+v, %v)", moved, err)
	}
}

// addFilesystemWithoutOwnFolders adds a Filesystem at directory to home's
// record through the storage service alone, which registers nothing of
// Varve's.
func addFilesystemWithoutOwnFolders(t *testing.T, home Home, directory string) extid.StorageID {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	service := teststorage.New(store, testMachine(), storage.Readers{}, nil, nil)
	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory})
	if err != nil {
		t.Fatal(err)
	}
	return added.Resource.ID()
}

// heldOwnFolderStore is the record's store with each write of Varve's own
// rows held at its transaction's entry: entry runs once at the next write's
// entry, after anything the storage service read before it.
type heldOwnFolderStore struct {
	*sqlite.Store
	mu    sync.Mutex
	entry func()
}

func (store *heldOwnFolderStore) once(action func()) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.entry = action
}

func (store *heldOwnFolderStore) WriteResourceOwnFolders(ctx context.Context, home string, resource *extid.StorageID, plan storage.OwnFolderPlan, now time.Time) (storage.OwnFolderPlace, bool, error) {
	store.mu.Lock()
	action := store.entry
	store.entry = nil
	store.mu.Unlock()
	if action != nil {
		action()
	}
	return store.Store.WriteResourceOwnFolders(ctx, home, resource, plan, now)
}

// TestARenameBeforeTheFolderWriteKeepsTheNewSlug holds a write of a
// listed Filesystem's own folders at its transaction's entry and commits a
// rename of the Filesystem there: the folder carries the new slug, not the
// one the Filesystem had when the write started.
func TestARenameBeforeTheFolderWriteKeepsTheNewSlug(t *testing.T) {
	ctx := context.Background()
	selected, home, parent := openRecordInside(t)
	holding := addFilesystemAt(t, selected, parent)
	target, _ := listedFilesystem(t, selected)

	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite", home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	renamed := false
	rename := func() {
		// The rename's own write, slug only: the test stands in for it.
		if _, err := db.Exec("UPDATE storage_resources SET slug = 'renamed-filesystem' WHERE storage_id = ?", target.Payload[:]); err != nil {
			t.Error(err)
		}
		renamed = true
	}

	service := teststorage.New(&heldOwnFolderStore{Store: store, entry: rename}, testMachine(), storage.Readers{}, nil, nil)
	if _, ok := newOwnFolders(home, service, nil).write(ctx, &target); !ok || !renamed {
		t.Fatalf("the held folder write = %v, renamed = %v", ok, renamed)
	}

	folder := homeName + "/inventories/" + target.String()
	if got := directTags(t, selected, holding, folder)["varve.storage_slug"]; got != "renamed-filesystem" {
		t.Fatalf("%s's varve.storage_slug = %q, want the new slug", folder, got)
	}
}

// requestListing requests a listing of the whole of id, waits for it to
// settle and returns its ID.
func requestListing(t *testing.T, selected *v1Record, id extid.StorageID) string {
	t.Helper()
	settled := selected.ListInventory(t, id.String())
	if settled.Status != apiv1.InventoryStatusCompleted || !settled.InUse {
		t.Fatalf("listing of %s = %+v, want it completed and in use", id, settled)
	}
	return settled.ID
}

// TestASettlementLeavesAPersonsRowAtAnInventoryFolder lists a Filesystem,
// unregisters the inventory's folder, puts an unrelated directory in its
// place and registers that by hand: a newer listing of the whole storage
// settles and leaves the person's row without varve.in_use, while a
// listing's retained folder of another storage still has it rewritten.
func TestASettlementLeavesAPersonsRowAtAnInventoryFolder(t *testing.T) {
	ctx := context.Background()
	selected, home, parent := openRecordInside(t)
	holding := addFilesystemAt(t, selected, parent)
	target, listed := listedFilesystem(t, selected)
	folder := homeName + "/inventories/" + target.String() + "/" + listed
	assertFolderRow(t, selected, holding, folder, listed, inUse)

	unregisterRow(t, home, folder)
	location := filepath.Join(home.InventoriesDirectory(), target.String(), listed)
	if err := os.RemoveAll(location); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(location, "photos"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := selected.Register(ctx, holding.String(), apiv1.CreatePathRequest{Path: folder, Description: wire.Of("my photos"), Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}

	requestListing(t, selected, target)
	if got := directTags(t, selected, holding, folder); len(got) != 0 {
		t.Fatalf("the person's row %s = %v after a newer listing settled, want no varve. keys", folder, got)
	}

	other, _ := selected.InventoryFilesystemID(t)
	first := requestListing(t, selected, other)
	second := requestListing(t, selected, other)
	runs := homeName + "/inventories/" + other.String() + "/"
	assertFolderRow(t, selected, holding, runs+first, first, notInUse)
	assertFolderRow(t, selected, holding, runs+second, second, inUse)
}

// unregisterRow deletes the registered path at path, through a second
// connection, as unregistering it does.
func unregisterRow(t *testing.T, home Home, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", home.DatabasePath()+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	result, err := db.Exec("DELETE FROM paths WHERE path = ?", path)
	if err != nil {
		t.Fatal(err)
	}
	if deleted, err := result.RowsAffected(); err != nil || deleted != 1 {
		t.Fatalf("unregister %s = (%d, %v), want one row", path, deleted, err)
	}
}
