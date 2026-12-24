// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// statusRules are the rules of the record's status (server.Store's
// ReadStatus): the record's own machine, its counts, a place in it and its
// placement examples, read in one snapshot.
var statusRules = []rule{
	{"Counts", testStatusCounts, core},
	{"NewerObservations", testStatusNewerObservations, core},
	{"PlaceOfAHostedLocator", testStatusPlaceOfAHostedLocator, core},
	{"PlaceWithoutAnAddress", testStatusPlaceWithoutAnAddress, core},
	{"Examples", testStatusExamples, core},
}

// testStatusCounts reads the status of an empty record and of one with
// storages and registered paths: no own machine before one is created,
// then the machine the first Filesystem's addition created, the
// Filesystems and Buckets, the registered paths, every storage's root
// among them and an automatic registration not (RecordStatus in the HTTP
// contract), those of them that have no observation, never refreshed, and
// the inventories pending and running.
func testStatusCounts(t *testing.T, s *suite) {
	r := newRecord(t, s)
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

// newerRecord is two Buckets, lake and pool, and a Filesystem, disk, each
// with a and b registered, with a final "/" in a Bucket.
type newerRecord struct {
	*record
	lake, pool, disk extid.StorageID
}

// list puts in use an inventory of id, of manifest n, whose listing ended at
// ended. The use, at minute 9, observes id's root from that inventory.
func (r newerRecord) list(id extid.StorageID, n, ended int) storage.InventoryRecord {
	r.t.Helper()
	inventory, _ := r.external(id, "gs://inventories/"+id.String(), n, ended)
	r.use(id, inventory, 9)
	return inventory
}

// see observes path in id live at minutes.
func (r newerRecord) see(id extid.StorageID, path string, minutes int) {
	r.t.Helper()
	r.observe(id, path, observed(observation.KindAbsent, minutes))
}

// testStatusNewerObservations counts the storages with an observation newer
// than their inventory in use (RecordStatus's newer_observation_storage_count
// in the HTTP contract). Such an observation is of a path
// registered_path_count counts, ended after the listing of the inventory its
// own storage has in use, and does not name that inventory. A storage counts
// once however many it has. The example is the counted storage with the
// smallest ID, none where the count is 0.
func testStatusNewerObservations(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		set  func(r newerRecord)
		// want are the storages counted, the example first.
		want func(r newerRecord) []extid.StorageID
	}{
		{name: "NoneInUse", set: func(r newerRecord) {
			r.external(r.lake, "gs://inventories/lake", 1, 5)
			r.see(r.lake, "a/", 6)
		}},
		{name: "Before", set: func(r newerRecord) {
			r.list(r.lake, 1, 5)
			r.see(r.lake, "a/", 4)
		}},
		{name: "AtTheEnd", set: func(r newerRecord) {
			r.list(r.lake, 1, 5)
			r.see(r.lake, "a/", 5)
		}},
		{name: "OnePath", set: func(r newerRecord) {
			r.list(r.lake, 1, 5)
			r.see(r.lake, "a/", 6)
			r.see(r.lake, "b/", 4)
		}, want: func(r newerRecord) []extid.StorageID { return []extid.StorageID{r.lake} }},
		{name: "TwoPaths", set: func(r newerRecord) {
			r.list(r.lake, 1, 5)
			r.see(r.lake, "a/", 6)
			r.see(r.lake, "b/", 7)
		}, want: func(r newerRecord) []extid.StorageID { return []extid.StorageID{r.lake} }},
		{name: "EveryStorage", set: func(r newerRecord) {
			for n, id := range []extid.StorageID{r.disk, r.pool, r.lake} {
				r.list(id, n+1, 5)
			}
			r.see(r.disk, "a", 6)
			r.see(r.pool, "a/", 6)
			r.see(r.lake, "a/", 6)
		}, want: func(r newerRecord) []extid.StorageID {
			every := []extid.StorageID{r.disk, r.lake, r.pool}
			slices.SortFunc(every, func(left, right extid.StorageID) int { return strings.Compare(left.String(), right.String()) })
			return every
		}},
		{name: "OtherStoragesInventory", set: func(r newerRecord) {
			r.list(r.lake, 1, 3)
			r.list(r.pool, 2, 7)
			r.see(r.pool, "a/", 5)
		}},
		{name: "InventoryNotInUse", set: func(r newerRecord) {
			r.external(r.lake, "gs://inventories/lake", 1, 3)
			r.list(r.lake, 2, 7)
			r.see(r.lake, "a/", 5)
		}},
		{name: "NamesAnotherInventory", set: func(r newerRecord) {
			// The root, observed from the first at minute 9, keeps naming
			// it: the second's use observes nothing.
			r.list(r.lake, 1, 3)
			second, _ := r.external(r.lake, "gs://inventories/lake", 2, 5)
			use := useOf(r.lake, second, 10)
			use.Read.Captured, use.Read.Found = map[string]bool{}, map[string]storage.ObservationRecord{}
			if result, err := r.store.PutInventoryInUse(r.ctx(), use, at(10)); err != nil || !result.Changed {
				r.t.Fatalf("PutInventoryInUse = (%s, %v), want it put in use", format(result), err)
			}
		}, want: func(r newerRecord) []extid.StorageID { return []extid.StorageID{r.lake} }},
		{name: "WrittenIntoTheInventory", set: func(r newerRecord) {
			// A refresh of runs/ writes it into the inventory in use, whose
			// ID its observation then has (Observation.inventory_id).
			v := versionRecordOf(r.record, r.lake, "runs/", "runs/a/")
			if _, err := r.store.PublishInventoryVersion(r.ctx(), r.lake, v.update(v.first, manifest(2), 3, 10)); err != nil {
				r.t.Fatalf("PublishInventoryVersion = %v", err)
			}
		}},
		{name: "AutomaticRegistration", set: func(r newerRecord) {
			// registered_path_count leaves automatic registrations out.
			r.list(r.lake, 1, 5)
			f := figuresRecord{record: r.record, lake: r.lake}
			source := f.source()
			publication := f.publication(source, append(slices.Clone(source.Paths), "q/"))
			publication.Register = map[string]storage.RegistrationMethod{"q/": storage.RegisteredByObjectCount}
			if _, err := r.store.PublishFigures(r.ctx(), publication); err != nil {
				r.t.Fatalf("PublishFigures = %v", err)
			}
			r.see(r.lake, "q/", 6)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newerRecord{record: newRecord(t, s)}
			r.lake, r.pool = r.addBucket(r.gcsBucket("lake", "lake")), r.addBucket(r.gcsBucket("pool", "pool"))
			r.disk = r.addFilesystem("file:///mnt/disk", nil)
			for id, paths := range map[extid.StorageID][]string{r.lake: {"a/", "b/"}, r.pool: {"a/", "b/"}, r.disk: {"a", "b"}} {
				for _, path := range paths {
					r.register(id, path, storage.RegisterPathInput{}, at(1))
				}
			}
			test.set(r)

			var want []extid.StorageID
			var example *extid.StorageID
			if test.want != nil {
				want = test.want(r)
				example = &want[0]
			}
			status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{})
			if err != nil {
				t.Fatalf("ReadStatus = %v", err)
			}
			if got := status.Counts.NewerObservationStorageCount; got != int64(len(want)) {
				t.Errorf("storages with newer observations = %d, want %d", got, len(want))
			}
			wantSame(t, "the example storage", status.ExampleStorage, example)
		})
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
func testStatusPlaceOfAHostedLocator(t *testing.T, s *suite) {
	r := newRecord(t, s)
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
func testStatusPlaceWithoutAnAddress(t *testing.T, s *suite) {
	if storagepath.NativeWindows {
		s.notHere(t, "the locator is a POSIX path")
	}
	r := newRecord(t, s)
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

// testStatusExamples asks for placement examples (RecordStatus.conventions in
// the HTTP contract) of the tag team=atlas from runs/new/ in lake, whose
// nearest registration is runs/. Described prefixes come before the others,
// then nearest first, then by storage and path. At most one shared example
// follows those near the place, and a broader sample is told by no local
// one. A scope asked for replaces the place, with no shared example. An
// answer holds at most one more than the five shown, to tell there are more.
func testStatusExamples(t *testing.T, s *suite) {
	// registration is a prefix of lake, or of pool, which team=atlas is set
	// on when tagged.
	type registration struct {
		pool      bool
		path      string
		described bool
		tagged    bool
	}
	near := registration{path: "runs/", described: true, tagged: true}
	for _, test := range []struct {
		name  string
		paths []registration
		// under scopes the examples to a prefix of lake.
		under *string
		want  []string
		local int
		more  bool
		// unsaid is a case whose count near the place the contract does not state.
		unsaid bool
	}{
		{name: "NearestFirst", paths: []registration{near, {path: "runs/a/b/", described: true}, {path: "runs/z/", described: true}, {path: "runs/y/", described: true}},
			want: []string{"lake:runs/", "lake:runs/y/", "lake:runs/z/", "lake:runs/a/b/"}, local: 4},
		{name: "DescribedFirst", paths: []registration{{path: "runs/", tagged: true}, {path: "runs/a/"}, {path: "runs/b/c/", described: true}},
			want: []string{"lake:runs/b/c/", "lake:runs/", "lake:runs/a/"}, local: 3},
		{name: "OneShared", paths: []registration{near, {path: "z/", described: true, tagged: true}},
			want: []string{"lake:runs/", "lake:z/"}, local: 1},
		{name: "MoreShared", paths: []registration{near, {pool: true, path: "a/", described: true, tagged: true}, {path: "z/", described: true, tagged: true}},
			want: []string{"lake:runs/", "lake:z/"}, local: 1, more: true},
		{name: "Broader", paths: []registration{{path: "runs/", described: true}, {pool: true, path: "a/", described: true, tagged: true},
			{path: "b/", tagged: true}, {path: "z/", described: true, tagged: true}, {path: "c/d/", described: true, tagged: true}},
			want: []string{"lake:c/d/", "lake:z/", "pool:a/", "lake:b/"}},
		{name: "OneExtra", paths: []registration{near, {path: "a/", described: true, tagged: true}, {path: "runs/1/", described: true}, {path: "runs/2/", described: true},
			{path: "runs/3/", described: true}, {path: "runs/4/", described: true}, {path: "runs/5/", described: true}, {path: "runs/6/", described: true}},
			want: []string{"lake:runs/", "lake:runs/1/", "lake:runs/2/", "lake:runs/3/", "lake:runs/4/", "lake:runs/5/"}, local: 6, more: true},
		{name: "Under", paths: []registration{near, {path: "z/", described: true, tagged: true}, {path: "z/a/", described: true}, {pool: true, path: "z/", described: true, tagged: true}},
			under: new("z/"), want: []string{"lake:z/", "lake:z/a/"}},
		{name: "UnderAroundThePlace", paths: []registration{near, {path: "y/", described: true, tagged: true}, {path: "z/", described: true, tagged: true}, {pool: true, path: "a/", described: true, tagged: true}},
			under: new(""), want: []string{"lake:runs/", "lake:y/", "lake:z/"}, unsaid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake, pool := r.addBucket(r.gcsBucket("lake", "lake")), r.addBucket(r.gcsBucket("pool", "pool"))
			for _, path := range test.paths {
				id, input := lake, storage.RegisterPathInput{}
				if path.pool {
					id = pool
				}
				if path.described {
					input.Description = new("what goes here")
				}
				if path.tagged {
					input.Tags = map[string]string{"team": "atlas"}
				}
				r.register(id, path.path, input, at(1))
			}

			filter := storage.PathFilter{LeaveOutOwn: true, LeaveOutAutomatic: true}
			if test.under != nil {
				filter.StorageIDs, filter.Ancestor = []extid.StorageID{lake}, test.under
			}
			status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{
				Place:       &storage.StatusPlace{StorageID: lake, Path: "runs/new/"},
				Examples:    &filter,
				ExampleTags: map[string][]string{"team": {"atlas"}},
			})
			if err != nil || status.ExamplesError != nil {
				t.Fatalf("ReadStatus = %v, examples error %v", err, status.ExamplesError)
			}
			names := map[extid.Payload]string{lake.Payload: "lake:", pool.Payload: "pool:"}
			var got []string
			for _, example := range status.Examples {
				got = append(got, names[example.StorageID.Payload]+example.Path)
			}
			wantSame(t, "the examples", got, test.want)
			if !test.unsaid && status.LocalExampleCount != test.local {
				t.Errorf("examples near the place = %d, want %d", status.LocalExampleCount, test.local)
			}
			if more := status.MoreExamples || len(got) > 5; more != test.more {
				t.Errorf("more than shown = %t, want %t", more, test.more)
			}
		})
	}
}
