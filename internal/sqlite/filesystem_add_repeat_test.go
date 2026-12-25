// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// TestARepeatedAddOnAnotherMachineIsRecorded repeats, with no group, the add
// of another machine's Filesystem. Its marker is required once found
// (storage.FilesystemRepository), and nothing else changes, on it or on the own
// machine's Filesystem at the same path.
func TestARepeatedAddOnAnotherMachineIsRecorded(t *testing.T) {
	const locator = "file:///System/Volumes/Data"
	added := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	repeated := added.Add(time.Minute)
	users := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}}}
	slug := "fs-1"

	for _, test := range []struct {
		name  string
		group *storage.BootVolumeGroup
		// required is whether an earlier repeat found the marker.
		required, ownMarker bool
		wantMarker          bool
		wantUpdated         time.Time
	}{
		{name: "its own marker", ownMarker: true, wantMarker: true, wantUpdated: repeated},
		{name: "its own marker, required already", required: true, ownMarker: true, wantMarker: true, wantUpdated: added},
		{name: "no marker, one required", required: true, wantMarker: true, wantUpdated: added},
		{name: "its own marker, a group recorded", group: users, ownMarker: true, wantMarker: true, wantUpdated: repeated},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := testStore(t)
			result, err := store.AddFilesystem(t.Context(), bootAddition(9, locator, users, false, added))
			if err != nil {
				t.Fatal(err)
			}
			own := *result.Resource.Filesystem
			lab := extid.Payload{0xfe, 0x02}
			if _, _, err := store.AddMachine(t.Context(), storage.MachineRecord{ID: lab, Name: "lab", CreatedAt: added, UpdatedAt: added}, func(storage.MachineRecord) error { return nil }); err != nil {
				t.Fatal(err)
			}
			add := func(id byte, group *storage.BootVolumeGroup, ownMarker bool, now time.Time) storage.FilesystemAddition {
				addition := bootAddition(id, locator, group, ownMarker, now)
				addition.Machine = &lab
				return addition
			}
			if _, err := store.AddFilesystem(t.Context(), add(1, test.group, false, added)); err != nil {
				t.Fatal(err)
			}
			if test.required {
				if _, err := store.AddFilesystem(t.Context(), add(1, test.group, true, added)); err != nil {
					t.Fatal(err)
				}
			}

			repeat := add(2, nil, test.ownMarker, repeated)
			repeat.Check = func(others []storage.FilesystemPlace) error {
				return fmt.Errorf("the placement check ran over %+v", others)
			}
			result, err = store.AddFilesystem(t.Context(), repeat)
			if err != nil {
				t.Fatalf("repeated AddFilesystem = %v", err)
			}

			want := storage.FilesystemRecord{
				ID:                 extid.Payload{1},
				Slug:               &slug,
				DeclaredLocator:    locator,
				CurrentLocator:     locator,
				Machine:            storage.MachineRef{ID: lab, Name: "lab"},
				InventoryRetention: storage.RetentionTwo,
				MarkerExpected:     test.wantMarker,
				BootVolumeGroup:    test.group,
				CreatedAt:          added,
				UpdatedAt:          test.wantUpdated,
			}
			if result.Created || !reflect.DeepEqual(*result.Resource.Filesystem, want) {
				t.Errorf("repeated AddFilesystem = created %t, %+v, want %+v", result.Created, *result.Resource.Filesystem, want)
			}
			if read, err := store.GetFilesystemByID(t.Context(), want.ID); err != nil || !reflect.DeepEqual(read, want) {
				t.Errorf("GetFilesystemByID = (%+v, %v), want %+v", read, err, want)
			}
			if read, err := store.GetFilesystemByID(t.Context(), own.ID); err != nil || !reflect.DeepEqual(read, own) {
				t.Errorf("the own machine's Filesystem = (%+v, %v), want it unchanged: %+v", read, err, own)
			}
		})
	}
}
