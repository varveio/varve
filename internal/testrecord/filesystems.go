// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/teststorage"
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
	{"RepeatOnAnotherMachine", testFilesystemRepeatOnAnotherMachine, core},
	{"WindowsMachine", testFilesystemsOfAWindowsMachine, core},
	{"BootVolumeGroupElsewhere", testFilesystemBootVolumeGroupElsewhere, core},
	{"PlacementCheckElsewhere", testFilesystemPlacementCheckElsewhere, core},
	{"OnePathFormOfAMachine", testFilesystemOnePathFormOfAMachine, core},
	{"DriveNamedPlaceOfTheHost", testFilesystemDriveNamedPlaceOfTheHost, core},
	{"RepeatRecordsAVolume", testFilesystemRepeatRecordsAVolume, core},
	{"OneRemoteAddress", testFilesystemOneRemoteAddress, core},
}

// testFilesystemRepeatRecordsAVolume repeats an add with a volume ID that is
// not the recorded one: it is recorded when the marker found is the
// Filesystem's own, and a repeat that sees no ID or finds no marker leaves the
// recorded one, with its update time.
func testFilesystemRepeatRecordsAVolume(t *testing.T, s *suite) {
	r := newRecord(t, s)
	first := storage.VolumeID{Kind: "fs_uuid", Value: "11111111-1111-4111-8111-111111111111"}
	second := storage.VolumeID{Kind: "fs_uuid", Value: "22222222-2222-4222-8222-222222222222"}
	addition := r.filesystemAddition("file:///mnt/a", new("disk"))
	addition.Record.VolumeID = &first
	if _, err := r.store.AddFilesystem(r.ctx(), addition); err != nil {
		t.Fatalf("AddFilesystem = %v", err)
	}

	for minute, test := range []struct {
		name      string
		volume    *storage.VolumeID
		ownMarker bool
		want      storage.VolumeID
		updated   int
	}{
		{"NoMarker", &second, false, first, 0},
		{"OwnMarker", &second, true, second, 2},
		{"OwnMarkerAgain", &second, true, second, 2},
		{"OwnMarkerNoVolumeID", nil, true, second, 2},
	} {
		repeat := r.filesystemAddition("file:///mnt/a", nil)
		repeat.Record.VolumeID = test.volume
		repeat.Now = at(minute + 1)
		repeat.Judge = func(*storage.Resource, storage.FilesystemByID) (bool, error) { return test.ownMarker, nil }
		added, err := r.store.AddFilesystem(r.ctx(), repeat)
		if err != nil {
			t.Fatalf("%s: repeated AddFilesystem = %v", test.name, err)
		}
		got := *added.Resource.Filesystem
		if got.VolumeID == nil || *got.VolumeID != test.want || !got.UpdatedAt.Equal(at(test.updated)) {
			t.Errorf("%s: repeated AddFilesystem = %s, want volume %v updated at minute %d", test.name, format(got), test.want, test.updated)
		}
	}
}

// testFilesystemOneRemoteAddress adds an import-only Filesystem at the
// address of one read over a protocol, and the other way round: the one
// recorded there is found and given to Repeat, whose refusal writes nothing.
func testFilesystemOneRemoteAddress(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addRemoteFilesystem("hdfs://analytics", "analytics")
	add := func(protocol, uri string, repeat func(storage.Resource) error) (storage.Resource, bool, error) {
		return r.store.AddRemoteFilesystem(r.ctx(), storage.RemoteFilesystemAddition{
			Record: storage.FilesystemRecord{
				ID:                 r.payload('f'),
				Slug:               new("copied"),
				InventoryRetention: storage.RetentionTwo,
				Remote:             &storage.RemoteFilesystemBinding{Protocol: protocol, URI: uri, Reader: storage.ReaderServer},
				CreatedAt:          base,
				UpdatedAt:          base,
			},
			Repeat: repeat,
		})
	}

	refusal := errors.New("another protocol")
	var found []string
	refuse := func(recorded storage.Resource) error {
		found = append(found, recorded.Filesystem.Remote.Protocol)
		return refusal
	}
	if _, _, err := add(storage.ExternalFilesystemProtocolName, "hdfs://analytics", refuse); !errors.Is(err, refusal) {
		t.Errorf("import-only add of an HDFS address = %v, want what Repeat answered", err)
	}
	if _, created, err := add(storage.ExternalFilesystemProtocolName, "hdfs://archive", nil); err != nil || !created {
		t.Fatalf("import-only add of a free address = (%t, %v), want it created", created, err)
	}
	if _, _, err := add("hdfs", "hdfs://archive", refuse); !errors.Is(err, refusal) {
		t.Errorf("HDFS add of an import-only address = %v, want what Repeat answered", err)
	}
	if want := []string{"hdfs", storage.ExternalFilesystemProtocolName}; !slices.Equal(found, want) {
		t.Errorf("Repeat was given %v, want %v", found, want)
	}
	if filesystems, err := r.store.ListFilesystems(r.ctx()); err != nil || len(filesystems) != 2 {
		t.Errorf("ListFilesystems = %d, %v, want 2", len(filesystems), err)
	}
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

// testFilesystemReadsAgree adds a Filesystem and reads it back by every read:
// as written, on host, its instants to the microsecond, with the addition's
// description and tags on its root. A listing of it is bound to its current
// locator. In a store with NoOwnMachine it is not on the record's own machine,
// and a listing of it is a *storage.OtherMachineError.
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
	want.Machine = storage.MachineRef{ID: host.ID, Name: host.Name}
	want.OnRecordMachine = !s.lacking(NoOwnMachine)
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
	listed, err := r.store.ListFilesystems(r.ctx())
	if err != nil {
		t.Fatalf("ListFilesystems = %v", err)
	}
	wantSame(t, "ListFilesystems", listed, []storage.FilesystemRecord{want})

	if !s.skipPart(t, "Locators", NoOwnMachine) {
		byLocator, err := r.store.GetFilesystemByLocator(r.ctx(), "file:///mnt/a")
		if err != nil {
			t.Fatalf("GetFilesystemByLocator = %v", err)
		}
		wantSame(t, "GetFilesystemByLocator", byLocator, want)
		locators, err := r.store.ListFilesystemLocators(r.ctx())
		if err != nil || !same(locators, []string{"file:///mnt/a"}) {
			t.Errorf("ListFilesystemLocators = (%q, %v), want the current locator", locators, err)
		}
	}
	binding, err := r.store.InventoryListingBinding(r.ctx(), added.Resource.ID())
	if s.lacking(NoOwnMachine) {
		var other *storage.OtherMachineError
		if !errors.As(err, &other) || other.FilesystemID != want.ID || other.MachineID != host.ID {
			t.Errorf("InventoryListingBinding = (%s, %v), want the Filesystem on another machine, %s", format(binding), err, extid.NewMachineID(host.ID))
		}
		return
	}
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
// mount or a slug another storage holds (*storage.SlugConflictError). Nothing
// is written: no Filesystem, and no machine of the record's own.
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

	if s.skipPart(t, "Locators", NoOwnMachine) {
		return
	}
	locators, err := r.store.ListFilesystemLocators(r.ctx())
	if err != nil {
		t.Fatalf("ListFilesystemLocators = %v", err)
	}
	wantSameSet(t, "ListFilesystemLocators", locators, all, identity)
}

// testFilesystemBootVolumeGroup adds a Filesystem with a boot volume group
// (storage.BootVolumeGroup) and reads the group back as it was written.
// The placement check of a second Filesystem is shown the first, its place
// and its group (storage.PlacementCheck), and its refusal writes nothing. A
// repeat at the first's place with the same group writes nothing. One with a
// different group replaces the recorded group and moves the update time. One
// with no group, whose judge reports the marker its own, expects the marker
// and clears the group, which a store with NoOwnMachine keeps
// (storage.FilesystemAddition).
func testFilesystemBootVolumeGroup(t *testing.T, s *suite) {
	r := newRecord(t, s)
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{
		{MachinePath: "/Users", FilesystemPath: "Users"},
		{MachinePath: "/usr/local", FilesystemPath: "usr/local"},
	}}
	otherGroup := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{
		{MachinePath: "/Library", FilesystemPath: "Library"},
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
	places := []storage.FilesystemPlace{{ID: first.Payload, Locator: "file:///System/Volumes/Data", BootVolumeGroup: group}}
	wantSame(t, "placement check shown", seen, places)
	_, err = r.store.GetFilesystemByID(r.ctx(), other.Record.ID)
	wantIs(t, "GetFilesystemByID of the refused Filesystem", err, storage.ErrFilesystemNotFound)

	for _, test := range []struct {
		name      string
		group     *storage.BootVolumeGroup
		ownMarker bool
		minutes   int
		want      storage.FilesystemRecord
	}{
		{"SameGroup", group, false, 1, read},
		{"DifferentGroup", otherGroup, false, 1, func() storage.FilesystemRecord {
			repeated := read
			repeated.BootVolumeGroup, repeated.UpdatedAt = otherGroup, at(1)
			return repeated
		}()},
		{"NoGroupAndItsMarker", nil, true, 2, func() storage.FilesystemRecord {
			repeated := read
			repeated.MarkerExpected, repeated.UpdatedAt = true, at(2)
			if s.lacking(NoOwnMachine) {
				repeated.BootVolumeGroup = otherGroup
			} else {
				repeated.BootVolumeGroup = nil
			}
			return repeated
		}()},
	} {
		repeat := r.filesystemAddition("file:///System/Volumes/Data", new("data"))
		repeat.Record.BootVolumeGroup, repeat.Now = test.group, at(test.minutes)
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

// testFilesystemRepeatOnAnotherMachine adds a Filesystem on lab, another
// machine, at the path of one on host: it is a new one. A repeat that names no
// slug, description or tags answers lab's and leaves both as they were
// (addStorage in the HTTP contract). A repeat with no group records the marker
// once found, never clears it or a recorded group, runs no placement check,
// and leaves host's Filesystem at the same path unchanged.
func testFilesystemRepeatOnAnotherMachine(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))
	lab := storage.MachineRecord{ID: r.payload('m'), Name: "lab", CreatedAt: base, UpdatedAt: base}
	if _, _, err := r.store.AddMachine(r.ctx(), lab, func(storage.MachineRecord) error { return nil }); err != nil {
		t.Fatalf("AddMachine(lab) = %v", err)
	}
	addition := func(slug *string, minutes int) storage.FilesystemAddition {
		addition := r.filesystemAddition("file:///mnt/a", slug)
		addition.Machine, addition.Own, addition.Now = &lab.ID, storage.OwnMachine{}, at(minutes)
		return addition
	}
	filesystems := func() []storage.FilesystemRecord {
		t.Helper()
		listed, err := r.store.ListFilesystems(r.ctx())
		if err != nil {
			t.Fatalf("ListFilesystems = %v", err)
		}
		return listed
	}

	first := addition(new("lab-disk"), 0)
	first.Description, first.Tags = new("scratch disk"), tags("team", "ops")
	added, err := r.store.AddFilesystem(r.ctx(), first)
	if err != nil || !added.Created || added.Resource.ID().Payload != first.Record.ID {
		t.Fatalf("AddFilesystem on lab = (%s, %v), want a new Filesystem", format(added), err)
	}
	recorded := filesystems()
	if len(recorded) != 2 {
		t.Fatalf("ListFilesystems = %s, want host's and lab's", format(recorded))
	}

	again, err := r.store.AddFilesystem(r.ctx(), addition(nil, 1))
	if err != nil || again.Created {
		t.Fatalf("repeated AddFilesystem = (%s, %v), want lab's Filesystem, not created", format(again), err)
	}
	wantSame(t, "repeated AddFilesystem", again.Resource, added.Resource)
	wantSame(t, "ListFilesystems after the repeat", filesystems(), recorded)

	const locator = "file:///System/Volumes/Data"
	users := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	for _, test := range []struct {
		name  string
		group *storage.BootVolumeGroup
		// required is whether an earlier repeat found the marker.
		required, ownMarker bool
		wantMarker          bool
		wantUpdated         int
	}{
		{name: "OwnMarker", ownMarker: true, wantMarker: true, wantUpdated: 1},
		{name: "OwnMarkerAlreadyRequired", required: true, ownMarker: true, wantMarker: true, wantUpdated: 0},
		{name: "NoMarkerWhenRequired", required: true, ownMarker: false, wantMarker: true, wantUpdated: 0},
		{name: "OwnMarkerWithGroup", group: users, ownMarker: true, wantMarker: true, wantUpdated: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			hostAdd := r.filesystemAddition(locator, new("host-data"))
			hostAdd.Record.BootVolumeGroup = users
			if _, err := r.store.AddFilesystem(r.ctx(), hostAdd); err != nil {
				t.Fatalf("AddFilesystem on host = %v", err)
			}
			own := hostAdd.Record
			own.Machine = storage.MachineRef{ID: host.ID, Name: host.Name}
			own.OnRecordMachine = !s.lacking(NoOwnMachine)

			lab := storage.MachineRecord{ID: r.payload('m'), Name: "lab", CreatedAt: base, UpdatedAt: base}
			if _, _, err := r.store.AddMachine(r.ctx(), lab, func(storage.MachineRecord) error { return nil }); err != nil {
				t.Fatalf("AddMachine(lab) = %v", err)
			}
			labAdd := func(group *storage.BootVolumeGroup, ownMarker bool, minutes int) storage.FilesystemAddition {
				addition := r.filesystemAddition(locator, new("fs-1"))
				addition.Machine, addition.Own, addition.Now = &lab.ID, storage.OwnMachine{}, at(minutes)
				addition.Record.BootVolumeGroup = group
				addition.Judge = func(*storage.Resource, storage.FilesystemByID) (bool, error) { return ownMarker, nil }
				return addition
			}
			firstAdd := labAdd(test.group, false, 0)
			created, err := r.store.AddFilesystem(r.ctx(), firstAdd)
			if err != nil || !created.Created || created.Resource.Filesystem == nil {
				t.Fatalf("AddFilesystem on lab = (%s, %v), want a new Filesystem", format(created), err)
			}
			if test.required {
				if _, err := r.store.AddFilesystem(r.ctx(), labAdd(test.group, true, 0)); err != nil {
					t.Fatalf("first repeat on lab = %v", err)
				}
			}

			repeat := labAdd(nil, test.ownMarker, 1)
			repeat.Check = func([]storage.FilesystemPlace) error { return errRefused }
			result, err := r.store.AddFilesystem(r.ctx(), repeat)
			if err != nil || result.Created || result.Resource.Filesystem == nil {
				t.Fatalf("repeated AddFilesystem = (%s, %v), want lab's Filesystem, not created", format(result), err)
			}

			want := firstAdd.Record
			want.Machine = storage.MachineRef{ID: lab.ID, Name: lab.Name}
			want.MarkerExpected = test.wantMarker
			want.BootVolumeGroup = test.group
			want.UpdatedAt = at(test.wantUpdated)
			wantSame(t, "repeated AddFilesystem", *result.Resource.Filesystem, want)
			read, err := r.store.GetFilesystemByID(r.ctx(), want.ID)
			if err != nil {
				t.Fatalf("GetFilesystemByID = %v", err)
			}
			wantSame(t, "GetFilesystemByID", read, want)
			hostRead, err := r.store.GetFilesystemByID(r.ctx(), own.ID)
			if err != nil {
				t.Fatalf("GetFilesystemByID(host) = %v", err)
			}
			wantSame(t, "host's Filesystem", hostRead, own)
		})
	}
}

// testFilesystemsOfAWindowsMachine adds folders of two drives and a network
// share on lab, another machine, on any system the store runs on. A repeat in
// another case finds each, which keeps the locator it was declared by
// (addStorage in the HTTP contract, The path on another machine). The status
// read and a path query place a path of lab on each.
func testFilesystemsOfAWindowsMachine(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))
	lab := storage.MachineRecord{ID: r.payload('m'), Name: "lab", CreatedAt: base, UpdatedAt: base}
	if _, _, err := r.store.AddMachine(r.ctx(), lab, func(storage.MachineRecord) error { return nil }); err != nil {
		t.Fatalf("AddMachine(lab) = %v", err)
	}
	add := func(declared, current string) storage.FilesystemAdded {
		t.Helper()
		addition := r.filesystemAddition(current, nil)
		addition.Machine, addition.Own, addition.Record.DeclaredLocator = &lab.ID, storage.OwnMachine{}, declared
		added, err := r.store.AddFilesystem(r.ctx(), addition)
		if err != nil {
			t.Fatalf("AddFilesystem(%s) = %v", current, err)
		}
		return added
	}

	drive := add("file:///D:/data", "file:///D:/data")
	share := add("file://NAS/Lab/data", "file://nas/lab/data")
	typed := add("file:///e:/data", "file:///e:/data")
	if again := add("file:///E:/data", "file:///E:/data"); again.Created || again.Resource.ID() != typed.Resource.ID() {
		t.Errorf("AddFilesystem of a drive recorded in lower case = %s, want the one recorded", format(again))
	}
	if again := add("file://nas/LAB/data", "file://nas/lab/data"); again.Created || again.Resource.ID() != share.Resource.ID() {
		t.Errorf("AddFilesystem of the share again = %s, want the one recorded", format(again))
	}
	for _, test := range []struct {
		added storage.FilesystemAdded
		want  string
	}{
		{drive, `D:\data`},
		{share, `\\NAS\Lab\data`},
		{typed, `E:\data`},
	} {
		record, err := r.store.GetFilesystemByID(r.ctx(), test.added.Resource.ID().Payload)
		if err != nil {
			t.Fatalf("GetFilesystemByID = %v", err)
		}
		if path, ok := record.MachinePath(); !test.added.Created || !ok || path != test.want {
			t.Errorf("the Filesystem added at %s is at (%q, %v), created %v, want a new one", test.want, path, ok, test.added.Created)
		}
	}

	for _, test := range []struct {
		scope, address string
		id             extid.StorageID
	}{
		{"/D:/data/runs", `lab:D:\data\runs`, drive.Resource.ID()},
		{"/e:/data/runs", `lab:E:\data\runs`, typed.Resource.ID()},
		{"/nas/lab/data/runs", `lab:\\NAS\Lab\data\runs`, share.Resource.ID()},
	} {
		r.register(test.id, "runs", storage.RegisterPathInput{}, at(1))
		scope := &storage.MachineScope{ID: extid.NewMachineID(lab.ID), Path: test.scope}
		status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{Machine: scope})
		if err != nil {
			t.Fatalf("ReadStatus(%s) = %v", test.scope, err)
		}
		wantSame(t, "ReadStatus place", status.Place, &storage.StatusPlace{StorageID: test.id, Path: "runs"})
		wantSame(t, "ReadStatus place address", status.PlaceAddress, &test.address)
		result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: storage.PathFilter{Machine: scope}, Limit: 10})
		if err != nil {
			t.Fatalf("QueryPaths(%s) = %v", test.scope, err)
		}
		if len(result.Records) != 1 || storageID(result.Records[0].StorageID.Type, result.Records[0].StorageID.Payload) != test.id || result.Records[0].Path != "runs" {
			t.Errorf("QueryPaths(%s) = %s, want runs alone", test.scope, format(result.Records))
		}
	}
}

// testFilesystemBootVolumeGroupElsewhere repeats the add of a Mac's boot disk
// on lab, another machine. One that gives another group records it, places
// lab's paths by it and moves the update time. One that gives none, or the
// same, changes nothing (addStorage in the HTTP contract, The marker at the
// mount top).
func testFilesystemBootVolumeGroupElsewhere(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))
	lab := storage.MachineRecord{ID: r.payload('m'), Name: "lab", CreatedAt: base, UpdatedAt: base}
	if _, _, err := r.store.AddMachine(r.ctx(), lab, func(storage.MachineRecord) error { return nil }); err != nil {
		t.Fatalf("AddMachine(lab) = %v", err)
	}
	group := func(names ...string) *storage.BootVolumeGroup {
		group := &storage.BootVolumeGroup{}
		for _, name := range names {
			group.Firmlinks = append(group.Firmlinks, storagepath.Firmlink{MachinePath: "/" + name, FilesystemPath: name})
		}
		return group
	}

	for _, test := range []struct {
		name        string
		given, want *storage.BootVolumeGroup
		minutes     int
		updated     int
		placed      bool
	}{
		{"the first add, with none", nil, nil, 0, 0, false},
		{"a group", group("Users"), group("Users"), 1, 1, true},
		{"the same group", group("Users"), group("Users"), 2, 1, true},
		{"none", nil, group("Users"), 3, 1, true},
		{"another group", group("Library"), group("Library"), 4, 4, false},
	} {
		addition := r.filesystemAddition("file:///System/Volumes/Data", nil)
		addition.Machine, addition.Own, addition.Now = &lab.ID, storage.OwnMachine{}, at(test.minutes)
		addition.Record.BootVolumeGroup = test.given
		added, err := r.store.AddFilesystem(r.ctx(), addition)
		if err != nil || added.Created != (test.minutes == 0) {
			t.Fatalf("%s: AddFilesystem = (%s, %v), want one Filesystem", test.name, format(added), err)
		}
		id := added.Resource.ID()
		record, err := r.store.GetFilesystemByID(r.ctx(), id.Payload)
		if err != nil {
			t.Fatalf("%s: GetFilesystemByID = %v", test.name, err)
		}
		wantSame(t, test.name+": boot volume group", record.BootVolumeGroup, test.want)
		wantSame(t, test.name+": update time", record.UpdatedAt, at(test.updated))

		var want *storage.StatusPlace
		if test.placed {
			want = &storage.StatusPlace{StorageID: id, Path: "Users/dana"}
		}
		status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{Machine: &storage.MachineScope{ID: extid.NewMachineID(lab.ID), Path: "/Users/dana"}})
		if err != nil {
			t.Fatalf("%s: ReadStatus = %v", test.name, err)
		}
		wantSame(t, test.name+": the place of /Users/dana", status.Place, want)
	}
}

// testFilesystemPlacementCheckElsewhere runs the placement check of an add on
// lab, another machine: it is shown lab's other Filesystems with their groups,
// and none of host's. Its refusal writes nothing. A repeat that gives no group
// runs no check (storage.FilesystemAddition).
func testFilesystemPlacementCheckElsewhere(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))
	lab := storage.MachineRecord{ID: r.payload('m'), Name: "lab", CreatedAt: base, UpdatedAt: base}
	if _, _, err := r.store.AddMachine(r.ctx(), lab, func(storage.MachineRecord) error { return nil }); err != nil {
		t.Fatalf("AddMachine(lab) = %v", err)
	}
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	addition := func(locator string, group *storage.BootVolumeGroup, check storage.PlacementCheck) storage.FilesystemAddition {
		addition := r.filesystemAddition(locator, nil)
		addition.Machine, addition.Own, addition.Now = &lab.ID, storage.OwnMachine{}, at(1)
		addition.Record.BootVolumeGroup, addition.Check = group, check
		return addition
	}
	filesystems := func() []storage.FilesystemRecord {
		t.Helper()
		listed, err := r.store.ListFilesystems(r.ctx())
		if err != nil {
			t.Fatalf("ListFilesystems = %v", err)
		}
		return listed
	}

	first, err := r.store.AddFilesystem(r.ctx(), addition("file:///mnt/b", group, nil))
	if err != nil {
		t.Fatalf("AddFilesystem on lab = %v", err)
	}
	second, err := r.store.AddFilesystem(r.ctx(), addition("file:///mnt/c", nil, nil))
	if err != nil {
		t.Fatalf("AddFilesystem on lab = %v", err)
	}
	places := []storage.FilesystemPlace{
		{ID: first.Resource.ID().Payload, Locator: "file:///mnt/b", BootVolumeGroup: group},
		{ID: second.Resource.ID().Payload, Locator: "file:///mnt/c"},
	}
	before := filesystems()
	for _, test := range []struct {
		name    string
		locator string
		group   *storage.BootVolumeGroup
		shown   []storage.FilesystemPlace
	}{
		{"a new Filesystem", "file:///mnt/d", nil, places},
		{"a repeat that gives a group", "file:///mnt/c", group, places[:1]},
	} {
		var shown []storage.FilesystemPlace
		held := r.everything()
		_, err := r.store.AddFilesystem(r.ctx(), addition(test.locator, test.group, func(others []storage.FilesystemPlace) error {
			shown = others
			return errRefused
		}))
		wantIs(t, test.name+": AddFilesystem", err, errRefused)
		wantSameSet(t, test.name+": the check was shown", shown, test.shown, func(place storage.FilesystemPlace) string { return place.Locator })
		wantSame(t, test.name+": ListFilesystems", filesystems(), before)
		wantHeld(t, test.name+": after the refusal", r.everything(), held)
	}

	repeat, err := r.store.AddFilesystem(r.ctx(), addition("file:///mnt/c", nil, func([]storage.FilesystemPlace) error { return errRefused }))
	if err != nil || repeat.Created {
		t.Errorf("a repeat that gives no group = (%s, %v), want it to run no check", format(repeat), err)
	}
}

// testFilesystemDriveNamedPlaceOfTheHost records a Filesystem of host at a
// locator named as a drive. It is a folder of that name where host is the
// record's own machine and runs a POSIX system, and otherwise a Windows drive.
// Only a drive is read in either case.
func testFilesystemDriveNamedPlaceOfTheHost(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///C:/x", nil)
	windows := storagepath.NativeWindows || s.lacking(NoOwnMachine)

	path, address := "/C:/x", "host:/C:/x/run"
	var lower *storage.StatusPlace
	if windows {
		path, address = `C:\x`, `host:C:\x\run`
		lower = &storage.StatusPlace{StorageID: id, Path: "run"}
	}
	record, err := r.store.GetFilesystemByID(r.ctx(), id.Payload)
	if err != nil {
		t.Fatalf("GetFilesystemByID = %v", err)
	}
	if got, ok := record.MachinePath(); !ok || got != path {
		t.Errorf("the path recorded = (%q, %v), want %q", got, ok, path)
	}
	r.register(id, "run", storage.RegisterPathInput{}, at(1))
	for _, test := range []struct {
		scope string
		want  *storage.StatusPlace
	}{
		{"/C:/x/run", &storage.StatusPlace{StorageID: id, Path: "run"}},
		{"/c:/x/run", lower},
	} {
		scope := &storage.MachineScope{ID: extid.NewMachineID(host.ID), Path: test.scope}
		status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{Machine: scope})
		if err != nil {
			t.Fatalf("ReadStatus(%s) = %v", test.scope, err)
		}
		wantSame(t, "ReadStatus place of "+test.scope, status.Place, test.want)
		if test.want != nil {
			wantSame(t, "ReadStatus address of "+test.scope, status.PlaceAddress, &address)
		}
		result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: storage.PathFilter{Machine: scope}, Limit: 10})
		if err != nil {
			t.Fatalf("QueryPaths(%s) = %v", test.scope, err)
		}
		if found := len(result.Records) == 1; found != (test.want != nil) {
			t.Errorf("QueryPaths(%s) = %s, want run found %v", test.scope, format(result.Records), test.want != nil)
		}
	}
}

// addingRepository is a Store as storage.Service adds a Filesystem of
// another machine with it, which calls nothing else.
type addingRepository struct {
	storage.Repository
	store Store
}

func (r addingRepository) AddFilesystem(ctx context.Context, addition storage.FilesystemAddition) (storage.FilesystemAdded, error) {
	return r.store.AddFilesystem(ctx, addition)
}

// testFilesystemOnePathFormOfAMachine adds Filesystems of two other machines
// through storage.Service, whose placement check the store runs in the add's
// transaction. A machine's first Filesystem says whether its paths are Windows
// paths, for that machine alone. One of the other form is refused, naming the
// first (addStorage in the HTTP contract, The path on another machine).
func testFilesystemOnePathFormOfAMachine(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", new("disk"))
	service := teststorage.New(addingRepository{store: r.store}, storage.Machine{}, storage.Readers{}, nil, nil)
	machines := map[string]extid.Payload{}
	for _, name := range []string{"pc", "box"} {
		machine := storage.MachineRecord{ID: r.payload('m'), Name: name, CreatedAt: base, UpdatedAt: base}
		if _, _, err := r.store.AddMachine(r.ctx(), machine, func(storage.MachineRecord) error { return nil }); err != nil {
			t.Fatalf("AddMachine(%s) = %v", name, err)
		}
		machines[name] = machine.ID
	}

	first := map[string]string{}
	for _, test := range []struct {
		machine, path string
		taken         bool
	}{
		{"pc", `C:\x`, true},
		{"pc", "/C:/x", false},
		{"pc", "/mnt/work", false},
		{"pc", `\\nas\lab`, true},
		{"box", "/C:/x", true},
		{"box", `C:\x`, false},
		{"box", `\\nas\lab`, false},
		{"box", "/nas/lab", true},
	} {
		before, err := r.store.ListFilesystems(r.ctx())
		if err != nil {
			t.Fatalf("ListFilesystems = %v", err)
		}
		held := r.everything()
		added, err := service.AddOtherMachineFilesystem(r.ctx(), storage.OtherMachineFilesystem{Machine: machines[test.machine], Path: test.path})
		if test.taken {
			if err != nil || !added.Created {
				t.Fatalf("add %s on %s = (%s, %v), want a new Filesystem", test.path, test.machine, format(added), err)
			}
			if first[test.machine] == "" {
				first[test.machine] = added.Resource.ID().String()
			}
			continue
		}
		var refused *apierr.Error
		if !errors.As(err, &refused) || refused.Code() != apierr.CodeFilesystemConflict {
			t.Errorf("add %s on %s = (%s, %v), want FILESYSTEM_CONFLICT", test.path, test.machine, format(added), err)
			continue
		}
		wantSame(t, "the refusal of "+test.path, refused.Details(), map[string]any{"storage_id": first[test.machine], "reason": "other_path_form"})
		after, err := r.store.ListFilesystems(r.ctx())
		if err != nil {
			t.Fatalf("ListFilesystems = %v", err)
		}
		wantSame(t, "ListFilesystems after the refusal", after, before)
		wantHeld(t, "after the refusal of "+test.path, r.everything(), held)
	}
}
