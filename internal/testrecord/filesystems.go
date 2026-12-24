// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// filesystemRules are the rules of the record's Filesystems
// (storage.FilesystemRepository and the server's Filesystem reads).
var filesystemRules = []rule{
	{"ReadsOfNone", testFilesystemReadsOfNone, core},
	{"ReadsAgree", testFilesystemReadsAgree, core},
	{"AddAtARecordedPlace", testFilesystemAddAtARecordedPlace, core},
	{"AddRefused", testFilesystemAddRefused, core},
	{"Folder", testFilesystemFolder, core},
	{"Order", testFilesystemOrder, core},
	{"BootVolumeGroup", testFilesystemBootVolumeGroup, core},
	{"AddAfterAMove", testFilesystemAddAfterAMove, core},
}

// testFilesystemReadsOfNone reads Filesystems the record does not hold: by
// ID, slug or locator each is storage.ErrFilesystemNotFound, the slug's
// alone so (server.Store), a Bucket's slug included, and the lists are
// empty.
func testFilesystemReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addBucket(r.gcsBucket("lake", "lake"))

	_, err := r.store.GetFilesystemByID(r.ctx(), extid.Payload{'f', 99})
	wantIs(t, "GetFilesystemByID", err, storage.ErrFilesystemNotFound)
	for _, slug := range []string{"nowhere", "lake"} {
		_, err := r.store.GetFilesystemBySlug(r.ctx(), slug)
		wantIs(t, "GetFilesystemBySlug("+slug+")", err, storage.ErrFilesystemNotFound)
	}
	_, err = r.store.GetFilesystemByLocator(r.ctx(), "file:///mnt/a")
	wantIs(t, "GetFilesystemByLocator", err, storage.ErrFilesystemNotFound)
	filesystems, err := r.store.ListFilesystems(r.ctx())
	wantNone(t, "ListFilesystems", filesystems, err)
	locators, err := r.store.ListFilesystemLocators(r.ctx())
	wantNone(t, "ListFilesystemLocators", locators, err)
}

// testFilesystemReadsAgree adds a Filesystem and reads it back by every
// read: as it was written, its volume's ID among it, on the record's own
// machine, its instants to the microsecond, with the addition's description
// and tags on its root; a listing of it is bound to its current locator.
func testFilesystemReadsAgree(t *testing.T, s *suite) {
	r := newRecord(t, s)
	addition := r.filesystemAddition("file:///mnt/a", new("disk"))
	addition.Record.DeclaredLocator = "file:///Volumes/a"
	addition.Record.LiveListing = false
	addition.Record.InventoryRetention = storage.RetentionLatest
	addition.Record.UpdatedAt = at(1)
	addition.Record.VolumeID = &storage.VolumeID{Kind: "apfs_volume_uuid", Value: "11111111-1111-4111-8111-111111111111"}
	addition.Description = new("scratch disk")
	addition.Tags = map[string]string{"team": "ops"}

	added, err := r.store.AddFilesystem(r.ctx(), addition)
	if err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}
	want := addition.Record
	want.Machine = storage.MachineRef{ID: ownMachine.ID, Name: ownMachine.Name}
	want.OnRecordMachine = true
	if !added.Created || added.Resource.Filesystem == nil {
		t.Fatalf("AddFilesystem = %s, want a new Filesystem", format(added))
	}
	wantSame(t, "AddFilesystem", *added.Resource.Filesystem, want)
	wantSame(t, "AddFilesystem description", added.Resource.Description, addition.Description)
	wantSame(t, "AddFilesystem tags", added.Resource.Tags, addition.Tags)

	byID, err := r.store.GetFilesystemByID(r.ctx(), want.ID)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	wantSame(t, "GetFilesystemByID", byID, want)
	bySlug, err := r.store.GetFilesystemBySlug(r.ctx(), "disk")
	if err != nil {
		t.Fatalf("GetFilesystemBySlug = %v", err)
	}
	wantSame(t, "GetFilesystemBySlug", bySlug, want)
	byLocator, err := r.store.GetFilesystemByLocator(r.ctx(), "file:///mnt/a")
	if err != nil {
		t.Fatalf("GetFilesystemByLocator = %v", err)
	}
	wantSame(t, "GetFilesystemByLocator", byLocator, want)
	listed, err := r.store.ListFilesystems(r.ctx())
	if err != nil {
		t.Fatalf("ListFilesystems = %v", err)
	}
	wantSame(t, "ListFilesystems", listed, []storage.FilesystemRecord{want})

	locators, err := r.store.ListFilesystemLocators(r.ctx())
	if err != nil || !same(locators, []string{"file:///mnt/a"}) {
		t.Errorf("ListFilesystemLocators = (%q, %v), want the current locator", locators, err)
	}
	binding, err := r.store.InventoryListingBinding(r.ctx(), added.Resource.ID())
	if locator, ok := binding.FilesystemLocator(); err != nil || !ok || locator != "file:///mnt/a" || binding.Kind() != storage.RefreshBindingFilesystem {
		t.Errorf("InventoryListingBinding = (%s, %v), want the Filesystem's current locator", format(binding), err)
	}
}

// testFilesystemAddAtARecordedPlace adds at a place the record holds a
// Filesystem at: the judge is shown it, the add answers it and creates
// nothing, and a marker the judge reports as its own makes it expect its
// marker. The first add's judge is shown none.
//
// Requiring the marker found is the one thing a repeat changes in a storage,
// moving its update time (addStorage in the HTTP contract). A repeat whose
// judge reports no marker of its own keeps the update time.
func testFilesystemAddAtARecordedPlace(t *testing.T, s *suite) {
	for _, ownMarker := range []bool{false, true} {
		name := "NoOwnMarker"
		if ownMarker {
			name = "OwnMarker"
		}
		t.Run(name, func(t *testing.T) {
			r := newRecord(t, s)
			first := r.filesystemAddition("file:///mnt/a", new("disk"))
			var shown []*storage.Resource
			first.Judge = func(recorded *storage.Resource, _ storage.FilesystemByID) (bool, error) {
				shown = append(shown, recorded)
				return false, nil
			}
			if _, err := r.store.AddFilesystem(r.ctx(), first); err != nil {
				t.Fatalf("first AddFilesystem = %v", err)
			}

			repeat := r.filesystemAddition("file:///mnt/a", new("other"))
			repeat.Now = at(1)
			repeat.Judge = func(recorded *storage.Resource, _ storage.FilesystemByID) (bool, error) {
				shown = append(shown, recorded)
				return ownMarker, nil
			}
			added, err := r.store.AddFilesystem(r.ctx(), repeat)
			if err != nil {
				t.Fatalf("repeated AddFilesystem = %v", err)
			}

			if len(shown) != 2 || shown[0] != nil || shown[1] == nil || shown[1].ID() != added.Resource.ID() {
				t.Errorf("judge was shown %s, want nothing and then the recorded Filesystem", format(shown))
			}
			if added.Created || added.Resource.Filesystem == nil || added.Resource.Filesystem.ID != first.Record.ID {
				t.Fatalf("repeated AddFilesystem = %s, want the first Filesystem, not created", format(added))
			}
			got := added.Resource.Filesystem
			if got.MarkerExpected != ownMarker || got.Slug == nil || *got.Slug != "disk" {
				t.Errorf("repeated AddFilesystem = %s, want slug disk and marker expected %t", format(got), ownMarker)
			}
			updated := base
			if ownMarker {
				updated = at(1)
			}
			if !got.UpdatedAt.Equal(updated) {
				t.Errorf("repeated AddFilesystem update time = %v, want %v", got.UpdatedAt, updated)
			}
			read, err := r.store.GetFilesystemByID(r.ctx(), first.Record.ID)
			if err != nil {
				t.Fatalf("GetFilesystemByID = %v", err)
			}
			wantSame(t, "GetFilesystemByID after the repeat", read, *got)
			filesystems, err := r.store.ListFilesystems(r.ctx())
			if len(filesystems) != 1 || err != nil {
				t.Errorf("ListFilesystems = (%s, %v), want one", format(filesystems), err)
			}
		})
	}
}

// testFilesystemAddRefused refuses an add, by its judge, its recheck of the
// mount or a slug another storage holds (*storage.SlugConflictError), and
// finds nothing written: no Filesystem, and no machine when the record had
// none.
func testFilesystemAddRefused(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// bucket, when set, is a Bucket's slug added first.
		bucket string
		refuse func(*storage.FilesystemAddition)
		check  func(t *testing.T, err error, bucket extid.StorageID)
	}{
		{
			name: "Judge",
			refuse: func(addition *storage.FilesystemAddition) {
				addition.Judge = func(*storage.Resource, storage.FilesystemByID) (bool, error) { return false, errRefused }
			},
			check: func(t *testing.T, err error, _ extid.StorageID) { wantIs(t, "AddFilesystem", err, errRefused) },
		},
		{
			name: "Recheck",
			refuse: func(addition *storage.FilesystemAddition) {
				addition.Recheck = func(context.Context) error { return errRefused }
			},
			check: func(t *testing.T, err error, _ extid.StorageID) { wantIs(t, "AddFilesystem", err, errRefused) },
		},
		{
			name: "PlacementCheck",
			refuse: func(addition *storage.FilesystemAddition) {
				addition.Check = func([]storage.FilesystemPlace) error { return errRefused }
			},
			check: func(t *testing.T, err error, _ extid.StorageID) { wantIs(t, "AddFilesystem", err, errRefused) },
		},
		{
			name:   "SlugOfABucket",
			bucket: "lake",
			refuse: func(addition *storage.FilesystemAddition) { addition.Record.Slug = new("lake") },
			check: func(t *testing.T, err error, bucket extid.StorageID) {
				wantSlugConflict(t, "AddFilesystem", err, "lake", bucket.ID)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			var bucket extid.StorageID
			if test.bucket != "" {
				bucket = r.addBucket(r.gcsBucket(test.bucket, test.bucket))
			}
			addition := r.filesystemAddition("file:///mnt/a", nil)
			addition.Folder = "work"
			test.refuse(&addition)
			held := r.everything()

			_, err := r.store.AddFilesystem(r.ctx(), addition)
			test.check(t, err, bucket)

			r.wantNoOwnMachine("after a refusal")
			filesystems, err := r.store.ListFilesystems(r.ctx())
			if len(filesystems) != 0 || err != nil {
				t.Errorf("ListFilesystems after a refusal = (%s, %v), want none", format(filesystems), err)
			}
			wantHeld(t, "after the refusal", r.everything(), held)
		})
	}
}

// testFilesystemFolder registers the addition's folder with the Filesystem,
// and finds it registered once: a repeat of the add answers the same
// registration, by its key, and registers nothing. The top of the
// Filesystem, "", has no folder state. FilesystemAdded.Folder is the
// caller's to fill, and the suite does not read it.
func testFilesystemFolder(t *testing.T, s *suite) {
	r := newRecord(t, s)
	addition := r.filesystemAddition("file:///mnt/a", nil)
	addition.Folder = "work/data"
	first, err := r.store.AddFilesystem(r.ctx(), addition)
	if err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}
	if !first.FolderCreated || first.FolderState.Registration == nil ||
		first.FolderState.Registration.Path != "work/data" || first.FolderState.RegistrationKey == 0 {
		t.Fatalf("AddFilesystem = %s, want work/data registered with a key", format(first))
	}

	repeat := r.filesystemAddition("file:///mnt/a", nil)
	repeat.Folder = "work/data"
	again, err := r.store.AddFilesystem(r.ctx(), repeat)
	if err != nil {
		t.Fatalf("repeated AddFilesystem = %v", err)
	}
	if again.FolderCreated || again.FolderState.RegistrationKey != first.FolderState.RegistrationKey {
		t.Errorf("repeated AddFilesystem = %s, want work/data as registered first", format(again))
	}
	registered, err := r.store.GetRegisteredPath(r.ctx(), first.Resource.ID().Owner(), "work/data")
	if err != nil || registered.Path != "work/data" {
		t.Errorf("GetRegisteredPath(work/data) = (%s, %v)", format(registered), err)
	}

	top := r.filesystemAddition("file:///mnt/b", nil)
	added, err := r.store.AddFilesystem(r.ctx(), top)
	if err != nil {
		t.Fatalf("AddFilesystem of the top = %v", err)
	}
	if added.FolderCreated || !same(added.FolderState, storage.MetadataState{}) {
		t.Errorf("AddFilesystem of the top = %s, want no folder state", format(added))
	}
}

// testFilesystemOrder lists Filesystems and their locators: every one
// once, ListFilesystems first those with no slug, by ID, then those with
// one, by slug.
//
// That order is the HTTP contract's: MachineRefresh's items state it, and
// a machine's refresh lists its Filesystems in the order ListFilesystems
// gives (storage.InventoryLister.RefreshMachine). The order of
// ListFilesystemLocators is not a rule.
func testFilesystemOrder(t *testing.T, s *suite) {
	r := newRecord(t, s)
	for _, place := range []struct {
		locator string
		slug    *string
	}{
		{"file:///mnt/a", new("c")},
		{"file:///mnt/b", nil},
		{"file:///mnt/c", new("a")},
		{"file:///mnt/d", new("b")},
		{"file:///mnt/e", nil},
	} {
		r.addFilesystem(place.locator, place.slug)
	}
	all := []string{"file:///mnt/a", "file:///mnt/b", "file:///mnt/c", "file:///mnt/d", "file:///mnt/e"}
	identity := func(locator string) string { return locator }

	filesystems, err := r.store.ListFilesystems(r.ctx())
	if err != nil {
		t.Fatalf("ListFilesystems = %v", err)
	}
	var listed []string
	for _, filesystem := range filesystems {
		listed = append(listed, filesystem.CurrentLocator)
	}
	wantSame(t, "ListFilesystems", listed, []string{"file:///mnt/b", "file:///mnt/e", "file:///mnt/c", "file:///mnt/d", "file:///mnt/a"})

	locators, err := r.store.ListFilesystemLocators(r.ctx())
	if err != nil {
		t.Fatalf("ListFilesystemLocators = %v", err)
	}
	wantSameSet(t, "ListFilesystemLocators", locators, all, identity)
}

// testFilesystemBootVolumeGroup adds a Filesystem with a boot volume group
// (storage.BootVolumeGroup) and reads the group back as it was written.
// The placement check of a second Filesystem is shown the first, its place
// and its group, and its refusal writes nothing. A repeat at the first's
// place with the same group writes nothing; one with no group, whose judge
// reports the marker its own, clears the group, expects the marker and
// takes now as the update time.
func testFilesystemBootVolumeGroup(t *testing.T, s *suite) {
	r := newRecord(t, s)
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{
		{MachinePath: "/Users", FilesystemPath: "Users"},
		{MachinePath: "/usr/local", FilesystemPath: "usr/local"},
	}}
	addition := r.filesystemAddition("file:///System/Volumes/Data", new("data"))
	addition.Record.BootVolumeGroup = group
	added, err := r.store.AddFilesystem(r.ctx(), addition)
	if err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}
	first := added.Resource.ID()
	wantSame(t, "AddFilesystem group", added.Resource.Filesystem.BootVolumeGroup, group)
	read, err := r.store.GetFilesystemByID(r.ctx(), first.Payload)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	wantSame(t, "GetFilesystemByID group", read.BootVolumeGroup, group)

	var seen []storage.FilesystemPlace
	other := r.filesystemAddition("file:///mnt/b", nil)
	other.Check = func(others []storage.FilesystemPlace) error {
		seen = others
		return errRefused
	}
	held := r.everything()
	_, err = r.store.AddFilesystem(r.ctx(), other)
	wantIs(t, "AddFilesystem refused by its placement check", err, errRefused)
	wantHeld(t, "after the refusal", r.everything(), held)
	wantSame(t, "placement check shown", seen, []storage.FilesystemPlace{{ID: first.Payload, Locator: "file:///System/Volumes/Data", BootVolumeGroup: group}})
	_, err = r.store.GetFilesystemByID(r.ctx(), other.Record.ID)
	wantIs(t, "GetFilesystemByID of the refused Filesystem", err, storage.ErrFilesystemNotFound)

	for _, test := range []struct {
		name      string
		group     *storage.BootVolumeGroup
		ownMarker bool
		want      storage.FilesystemRecord
	}{
		{"SameGroup", group, false, read},
		{"NoGroupAndItsMarker", nil, true, func() storage.FilesystemRecord {
			cleared := read
			cleared.BootVolumeGroup, cleared.MarkerExpected, cleared.UpdatedAt = nil, true, at(2)
			return cleared
		}()},
	} {
		repeat := r.filesystemAddition("file:///System/Volumes/Data", new("data"))
		repeat.Record.BootVolumeGroup, repeat.Now = test.group, at(2)
		repeat.Judge = func(*storage.Resource, storage.FilesystemByID) (bool, error) { return test.ownMarker, nil }
		again, err := r.store.AddFilesystem(r.ctx(), repeat)
		if err != nil || again.Created || again.Resource.Filesystem == nil {
			t.Fatalf("%s: repeated AddFilesystem = (%s, %v), want the first, not created", test.name, format(again), err)
		}
		wantSame(t, test.name+": repeated AddFilesystem", *again.Resource.Filesystem, test.want)
		read, err := r.store.GetFilesystemByID(r.ctx(), first.Payload)
		if err != nil {
			t.Fatalf("GetFilesystemByID = %v", err)
		}
		wantSame(t, test.name+": GetFilesystemByID", read, test.want)
	}
}

// testFilesystemAddAfterAMove moves a Filesystem to another place
// (storage.StorageRepository.UpdateStorage) and adds one at the place it
// left: the judge is shown nothing recorded there, a new Filesystem is
// added, and the moved one is as the move left it: at its new place since
// the move, and otherwise as it was added. A later update that says the
// moved one requires its marker is written too (storage.StorageChange).
func testFilesystemAddAfterAMove(t *testing.T, s *suite) {
	r := newRecord(t, s)
	moved := r.addFilesystem("file:///mnt/a", new("disk"))
	want, err := r.store.GetFilesystemByID(r.ctx(), moved.Payload)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	want.DeclaredLocator, want.CurrentLocator, want.UpdatedAt = "file:///mnt/elsewhere", "file:///mnt/elsewhere", at(1)
	if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &moved}, at(1), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.DeclaredLocator, current.Filesystem.CurrentLocator = "file:///mnt/elsewhere", "file:///mnt/elsewhere"
		return current, nil
	}, storage.UpdateStorageOptions{}); err != nil {
		t.Fatalf("UpdateStorage = %v", err)
	}

	var judged []*storage.Resource
	addition := r.filesystemAddition("file:///mnt/a", nil)
	addition.Now = at(2)
	addition.Judge = func(recorded *storage.Resource, _ storage.FilesystemByID) (bool, error) {
		judged = append(judged, recorded)
		return true, nil
	}
	added, err := r.store.AddFilesystem(r.ctx(), addition)
	if err != nil || !added.Created || added.Resource.ID().Payload != addition.Record.ID {
		t.Fatalf("AddFilesystem at the place left = (%s, %v), want a new Filesystem", format(added), err)
	}
	if len(judged) != 1 || judged[0] != nil {
		t.Errorf("judge was shown %s, want nothing recorded", format(judged))
	}
	after, err := r.store.GetFilesystemByID(r.ctx(), moved.Payload)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	wantSame(t, "the moved Filesystem", after, want)

	want.MarkerExpected, want.UpdatedAt = true, at(3)
	if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &moved}, at(3), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Filesystem.MarkerExpected = true
		return current, nil
	}, storage.UpdateStorageOptions{}); err != nil {
		t.Fatalf("UpdateStorage of the marker = %v", err)
	}
	after, err = r.store.GetFilesystemByID(r.ctx(), moved.Payload)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	wantSame(t, "the moved Filesystem that requires its marker", after, want)
}
