// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"

	sqliteDriver "modernc.org/sqlite"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStatusMachineAndCountsShareSnapshot(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "varve.db")
	writer, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()

	var writeErr error
	connector := &interleavingConnector{
		dsn:    existingDataSourceName(path),
		inner:  &sqliteDriver.Driver{},
		before: "-- name: ListOwnContentsRows",
		run: func() {
			_, _, writeErr = writer.CreateFilesystem(ctx, storage.FilesystemRecord{
				ID:              extid.Payload{1},
				Slug:            new("work"),
				DeclaredLocator: locator,
				CurrentLocator:  locator,
				CreatedAt:       inventoryTestTime,
				UpdatedAt:       inventoryTestTime,
			}, testOwnMachine)
		},
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	db.SetMaxOpenConns(1)
	reader := &Store{db: db}

	first, err := reader.ReadStatus(ctx, storage.StatusRequest{})
	if !connector.ran || writeErr != nil {
		t.Fatalf("first Filesystem creation did not commit between reads: run=%t, error=%v", connector.ran, writeErr)
	}
	if err != nil || first.OwnMachine != nil || first.Counts.FilesystemCount != 0 {
		t.Fatalf("first status machine=%+v, Filesystems=%d, error=%v; want nil, 0, nil",
			first.OwnMachine, first.Counts.FilesystemCount, err)
	}

	next, err := reader.ReadStatus(ctx, storage.StatusRequest{})
	if err != nil || next.OwnMachine == nil || next.OwnMachine.ID != testOwnMachine.ID || next.Counts.FilesystemCount != 1 {
		t.Fatalf("next status machine=%+v, Filesystems=%d, error=%v; want own machine, 1, nil",
			next.OwnMachine, next.Counts.FilesystemCount, err)
	}
}

func TestHostedLocatorDoesNotSupplyBootPlacement(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{
		{MachinePath: "/Library", FilesystemPath: "Library"},
	}}
	added, err := store.AddFilesystem(ctx, bootAddition(1, "file://remote/Other", group, false, inventoryTestTime))
	if err != nil {
		t.Fatal(err)
	}

	id := added.Resource.ID()
	if _, err := store.RegisterPath(ctx, id, "Library", nil, inventoryTestTime); err != nil {
		t.Fatal(err)
	}

	var sharePlace *storage.StatusPlace
	if storagepath.NativeWindows {
		sharePlace = &storage.StatusPlace{StorageID: id, Path: "Library"}
	}
	for _, test := range []struct {
		name string
		path string
		want *storage.StatusPlace
	}{
		{"firmlink", "/Library", nil},
		{"share", "/remote/other/Library", sharePlace},
	} {
		t.Run(test.name, func(t *testing.T) {
			scope := &storage.MachineScope{ID: extid.NewMachineID(testOwnMachine.ID), Path: test.path}
			snapshot, err := store.ReadStatus(ctx, storage.StatusRequest{Machine: scope})
			if err != nil || !reflect.DeepEqual(snapshot.Place, test.want) {
				t.Errorf("status at %q = (%+v, %v), want %+v", test.path, snapshot.Place, err, test.want)
			}

			result, err := store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{Machine: scope}, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if test.want == nil {
				if len(result.Records) != 0 {
					t.Errorf("query at %q returned %d rows, want none", test.path, len(result.Records))
				}
				return
			}

			if len(result.Records) != 1 || result.Records[0].StorageID != id.Owner() || result.Records[0].Path != test.want.Path {
				t.Errorf("query at %q returned %+v, want the registered share folder", test.path, result.Records)
			}
		})
	}
}

// TestStatusLeavesOutAnAddressThatIsNotUTF8 reads the status of a path in
// a Filesystem with no slug mounted at a folder whose name is not valid
// UTF-8: it is placed, and neither it nor its nearest registered path, the
// root, has a machine address, which JSON would print as another path.
func TestStatusLeavesOutAnAddressThatIsNotUTF8(t *testing.T) {
	if storagepath.NativeWindows {
		t.Skip("this fixture uses a POSIX locator")
	}
	store := testStore(t)
	ctx := t.Context()
	addition := bootAddition(1, "file:///mnt/%FF", nil, false, inventoryTestTime)
	addition.Record.Slug = nil
	added, err := store.AddFilesystem(ctx, addition)
	if err != nil {
		t.Fatal(err)
	}

	id := added.Resource.ID()
	scope := &storage.MachineScope{ID: extid.NewMachineID(testOwnMachine.ID), Path: "/mnt/\xff/run"}
	snapshot, err := store.ReadStatus(ctx, storage.StatusRequest{Machine: scope})
	if want := (&storage.StatusPlace{StorageID: id, Path: "run"}); err != nil || !reflect.DeepEqual(snapshot.Place, want) || snapshot.PlaceAddress != nil {
		t.Fatalf("status = (place %+v, address %v, %v), want place %+v and no address", snapshot.Place, snapshot.PlaceAddress, err, want)
	}
	if snapshot.Nearest == nil || snapshot.Nearest.Path != "" || snapshot.NearestAddress != nil {
		t.Errorf("status nearest = (%+v, address %v), want the root and no address", snapshot.Nearest, snapshot.NearestAddress)
	}
}
