// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// testStatus states the rules of the record's status (server.Store's
// ReadStatus): the record's own machine and its counts, read in one
// snapshot.
func testStatus(t *testing.T, open Open) {
	runRules(t, open, []rule{
		{"Counts", testStatusCounts},
		{"PlaceOfAHostedLocator", testStatusPlaceOfAHostedLocator},
		{"PlaceWithoutAnAddress", testStatusPlaceWithoutAnAddress},
	})
}

// testStatusCounts reads the status of an empty record and of one with
// storages and registered paths: no own machine before one is created,
// then the machine the first Filesystem's addition created, the
// Filesystems and Buckets, the registered paths, every storage's root
// among them and an automatic registration not (RecordStatus in the HTTP
// contract), those of them that have no observation, never refreshed, and
// the inventories pending and running.
func testStatusCounts(t *testing.T, open Open) {
	r := newRecord(t, open)
	empty, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{})
	if err != nil {
		t.Fatalf("ReadStatus = %v", err)
	}
	if empty.OwnMachine != nil || empty.Counts != (storage.StatusCounts{}) || empty.Activity != (storage.StatusActivity{}) {
		t.Errorf("ReadStatus of an empty record = %s, want nothing", format(empty))
	}

	disk := r.addFilesystem("file:///mnt/a", new("disk"))
	r.addFilesystem("file:///mnt/b", nil)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(disk, "runs", storage.RegisterPathInput{}, at(1))
	r.register(lake, "runs/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "logs/", storage.RegisterPathInput{}, at(1))
	r.observe(disk, "runs", observed(observation.KindAbsent, 2))
	r.observe(lake, "", subtree(observation.KindPrefix, 2, 1, 10, nil, 1))
	f := figuresRecord{record: r, lake: lake}
	f.listed, _ = r.external(lake, "gs://inventories/lake", 1, 0)
	r.use(lake, f.listed, 2)
	source := f.source()
	publication := f.publication(source, append(slices.Clone(source.Paths), "q/"))
	publication.Register = map[string]storage.RegistrationMethod{"q/": storage.RegisteredByObjectCount}
	if automatic, err := f.store.PublishFigures(f.ctx(), publication); err != nil || automatic != 1 {
		t.Fatalf("PublishFigures registering q/ = (%d, %v), want 1", automatic, err)
	}

	status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{})
	if err != nil {
		t.Fatalf("ReadStatus = %v", err)
	}
	wantSame(t, "ReadStatus own machine", status.OwnMachine, &storage.MachineRecord{ID: ownMachine.ID, Name: ownMachine.Name, FilesystemCount: 2, CreatedAt: base, UpdatedAt: base})
	want := storage.StatusCounts{FilesystemCount: 2, BucketCount: 1, RegisteredPathCount: 6, NeverRefreshedPathCount: 4}
	if status.Counts != want || status.Activity != (storage.StatusActivity{}) {
		t.Errorf("ReadStatus counts = %s and activity %s, want %s and none", format(status.Counts), format(status.Activity), format(want))
	}

	r.pending(disk, 2)
	for _, id := range []extid.StorageID{lake, r.addBucket(r.gcsBucket("pool", "pool"))} {
		pending := r.pending(id, 2)
		if started, err := r.store.StartInventoryAttempt(r.ctx(), pending.ID, 1, at(3)); err != nil || !started {
			t.Fatalf("StartInventoryAttempt = (%t, %v)", started, err)
		}
	}
	status, err = r.store.ReadStatus(r.ctx(), storage.StatusRequest{})
	if err != nil {
		t.Fatalf("ReadStatus = %v", err)
	}
	if want := (storage.StatusActivity{PendingCount: 1, RunningCount: 2}); status.Activity != want {
		t.Errorf("ReadStatus activity = %s, want %s", format(status.Activity), format(want))
	}
}

// testStatusPlaceOfAHostedLocator places machine paths of the record's own
// machine (storage.StatusRequest.Machine) on a Filesystem whose locator
// names a host and which has a boot volume group: the group's firmlink
// places nothing, and neither does the share's path except on Windows,
// where it is the Filesystem's. A path query scoped to the same machine
// path returns the registered path placed, and nothing where none is.
//
// That a Filesystem with a host in its locator supplies no boot placement
// is current behavior, not stated in the contract.
func testStatusPlaceOfAHostedLocator(t *testing.T, open Open) {
	r := newRecord(t, open)
	addition := r.filesystemAddition("file://remote/Other", nil)
	addition.Record.BootVolumeGroup = &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Library", FilesystemPath: "Library"}}}
	added, err := r.store.AddFilesystem(r.ctx(), addition)
	if err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}
	id := added.Resource.ID()
	r.register(id, "Library", storage.RegisterPathInput{}, at(1))

	var share *storage.StatusPlace
	if storagepath.NativeWindows {
		share = &storage.StatusPlace{StorageID: id, Path: "Library"}
	}
	for _, test := range []struct {
		name string
		path string
		want *storage.StatusPlace
	}{
		{"Firmlink", "/Library", nil},
		{"Share", "/remote/other/Library", share},
	} {
		scope := &storage.MachineScope{ID: extid.NewMachineID(ownMachine.ID), Path: test.path}
		status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{Machine: scope})
		if err != nil {
			t.Fatalf("%s: ReadStatus = %v", test.name, err)
		}
		wantSame(t, test.name+": ReadStatus place", status.Place, test.want)

		result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: storage.PathFilter{Machine: scope}, Limit: 10})
		if err != nil {
			t.Fatalf("%s: QueryPaths = %v", test.name, err)
		}
		var got []storage.StatusPlace
		for _, record := range result.Records {
			got = append(got, storage.StatusPlace{StorageID: storageID(record.StorageID.Type, record.StorageID.Payload), Path: record.Path})
		}
		var want []storage.StatusPlace
		if test.want != nil {
			want = []storage.StatusPlace{*test.want}
		}
		wantSame(t, test.name+": QueryPaths", got, want)
	}
}

// testStatusPlaceWithoutAnAddress places a machine path in a Filesystem
// with no slug mounted at a folder whose name is not valid UTF-8: the path
// is placed, and neither it nor its nearest registered path, the root, has
// a machine address, which JSON would print as another path.
func testStatusPlaceWithoutAnAddress(t *testing.T, open Open) {
	if storagepath.NativeWindows {
		t.Skip("the locator is a POSIX path")
	}
	r := newRecord(t, open)
	id := r.addFilesystem("file:///mnt/%FF", nil)

	scope := &storage.MachineScope{ID: extid.NewMachineID(ownMachine.ID), Path: "/mnt/\xff/run"}
	status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{Machine: scope})
	if err != nil {
		t.Fatalf("ReadStatus = %v", err)
	}
	wantSame(t, "ReadStatus place", status.Place, &storage.StatusPlace{StorageID: id, Path: "run"})
	if status.PlaceAddress != nil {
		t.Errorf("ReadStatus place address = %q, want none", *status.PlaceAddress)
	}
	if status.Nearest == nil || status.Nearest.Path != "" || status.NearestAddress != nil {
		t.Errorf("ReadStatus nearest = (%s, address %s), want the root and no address", format(status.Nearest), format(status.NearestAddress))
	}
}
