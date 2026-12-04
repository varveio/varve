// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/testtemp"
)

// removalHolder is a Filesystem that holds the home at .varve.
func removalHolder(locator string) Resource {
	slug := "work"
	return Resource{Filesystem: &FilesystemRecord{ID: extid.Payload{1}, Slug: &slug, CurrentLocator: locator}}
}

func removalBucket() Resource {
	return Resource{Bucket: &BucketRecord{ID: extid.Payload{2}, Slug: "cold"}}
}

func wantRefusal(t *testing.T, err error, code apierr.Code, details map[string]any) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
	if !reflect.DeepEqual(failure.Details(), details) {
		t.Fatalf("details = %v, want %v", failure.Details(), details)
	}
}

func TestRemovalCountsWhatIsNotVarvesAlone(t *testing.T) {
	disk := testtemp.NewDisk(t)
	holder := removalHolder(disk.Address.String())
	bucket := removalBucket().ID().String()
	inventoryFolder := ".varve/inventories/" + bucket + "/" + extid.NewInventoryID(extid.Payload{3}).String()
	home := homeDescription
	person := "Mine"
	place := &OwnFolderPlace{Filesystem: holder.ID(), Home: ".varve"}

	for _, test := range []struct {
		name    string
		written WrittenPath
		counts  bool
	}{
		{"the home Varve registered", WrittenPath{Path: ".varve", Description: &home, VarveHome: true}, false},
		{"the home Varve registered without its description", WrittenPath{Path: ".varve", VarveHome: true}, false},
		{"the home with Varve's description a person copied", WrittenPath{Path: ".varve", Description: &home}, true},
		{"the home with Varve's description and a varve. key", WrittenPath{Path: ".varve", Description: &home, ReservedKeys: true}, true},
		{"the home Varve registered with a person's description", WrittenPath{Path: ".varve", Description: &person, VarveHome: true}, true},
		{"the home Varve registered with a person's key", WrittenPath{Path: ".varve", Description: &home, VarveHome: true, OtherKeys: true}, true},
		{"the home a person registered", WrittenPath{Path: ".varve"}, true},
		{"db", WrittenPath{Path: ".varve/db", ReservedKeys: true}, false},
		{"db with Varve's description", WrittenPath{Path: ".varve/db", Description: &home, ReservedKeys: true}, true},
		{"inventories with a person's key", WrittenPath{Path: ".varve/inventories", ReservedKeys: true, OtherKeys: true}, true},
		{"a storage's own folder", WrittenPath{Path: ".varve/inventories/" + bucket, ReservedKeys: true}, false},
		{"a storage's own folder a person registered", WrittenPath{Path: ".varve/inventories/" + bucket}, true},
		{"an inventory folder", WrittenPath{Path: inventoryFolder, ReservedKeys: true}, false},
		{"an inventory folder a person registered", WrittenPath{Path: inventoryFolder}, true},
		{"below an inventory folder", WrittenPath{Path: inventoryFolder + "/part", ReservedKeys: true}, true},
		{"a folder named like no storage", WrittenPath{Path: ".varve/inventories/scratch"}, true},
		{"another folder in the home", WrittenPath{Path: ".varve/notes"}, true},
		{"a folder beside the home", WrittenPath{Path: ".varve-old"}, true},
		{"a folder elsewhere", WrittenPath{Path: "lab"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := RemovalSnapshot{Resource: holder, Place: place, Paths: []WrittenPath{test.written}}
			_, err := judgeRemoval(snapshot, false)
			if !test.counts {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			wantRefusal(t, err, apierr.CodeStorageNotEmpty, map[string]any{"storage_id": holder.ID().String(), "path_count": int64(1), "inventory_count": int64(0)})
		})
	}
}

func TestRemovalOfAnotherFilesystemCountsEveryPath(t *testing.T) {
	disk := testtemp.NewDisk(t)
	removed := removalHolder(disk.Address.String())
	removed.Filesystem.ID = extid.Payload{9}
	snapshot := RemovalSnapshot{
		Resource: removed,
		Place:    &OwnFolderPlace{Filesystem: removalHolder(disk.Address.String()).ID(), Home: ".varve"},
		Paths:    []WrittenPath{{Path: ".varve"}, {Path: ".varve/db"}},
	}

	_, err := judgeRemoval(snapshot, false)
	wantRefusal(t, err, apierr.CodeStorageNotEmpty, map[string]any{"storage_id": removed.ID().String(), "path_count": int64(2), "inventory_count": int64(0)})
}

func TestRemovalWithHomeAtTheRoot(t *testing.T) {
	disk := testtemp.NewDisk(t)
	holder := removalHolder(disk.Address.String())
	snapshot := RemovalSnapshot{
		Resource: holder,
		Place:    &OwnFolderPlace{Filesystem: holder.ID()},
		Paths:    []WrittenPath{{Path: "db", ReservedKeys: true}, {Path: "inventories", ReservedKeys: true}, {Path: "lab"}},
	}

	_, err := judgeRemoval(snapshot, false)
	wantRefusal(t, err, apierr.CodeStorageNotEmpty, map[string]any{"storage_id": holder.ID().String(), "path_count": int64(1), "inventory_count": int64(0)})
}

func TestRemovalRefusesWhileListing(t *testing.T) {
	bucket := removalBucket()
	listing := RemovedInventory{ID: extid.Payload{4}, Status: InventoryCancelling, Ownership: InventoryManaged}
	snapshot := RemovalSnapshot{
		Resource:    bucket,
		Paths:       []WrittenPath{{Path: "atlas/"}},
		Inventories: []RemovedInventory{{ID: extid.Payload{3}, Status: InventoryCompleted, Ownership: InventoryManaged}, listing},
	}

	for _, force := range []bool{false, true} {
		_, err := judgeRemoval(snapshot, force)
		wantRefusal(t, err, apierr.CodeInventoryActive, map[string]any{"storage_id": bucket.ID().String(), "inventory_id": extid.NewInventoryID(listing.ID).String()})
	}
}

func TestRemovalWithForce(t *testing.T) {
	disk := testtemp.NewDisk(t)
	bucket := removalBucket()
	snapshot := RemovalSnapshot{
		Resource: bucket,
		Place:    &OwnFolderPlace{Filesystem: removalHolder(disk.Address.String()).ID(), Home: ".varve"},
		Paths:    []WrittenPath{{Path: "atlas/"}},
		Inventories: []RemovedInventory{
			{ID: extid.Payload{3}, Status: InventoryCompleted, Ownership: InventoryExternal, Location: "/listings/b"},
			{ID: extid.Payload{4}, Status: InventoryFailed, Ownership: InventoryManaged, Attempt: new(int64(2))},
			{ID: extid.Payload{5}, Status: InventoryCompleted, Ownership: InventoryExternal, Location: "/listings/a"},
		},
	}

	_, err := judgeRemoval(snapshot, false)
	wantRefusal(t, err, apierr.CodeStorageNotEmpty, map[string]any{"storage_id": bucket.ID().String(), "path_count": int64(1), "inventory_count": int64(3)})

	plan, err := judgeRemoval(snapshot, true)
	if err != nil {
		t.Fatal(err)
	}
	want := RemovalPlan{
		Removal: StorageRemoval{
			Resource:                   bucket,
			PathCount:                  1,
			InventoryCount:             3,
			ExternalInventoryLocations: []string{"/listings/b", "/listings/a"},
		},
		OwnFolder: ".varve/inventories/" + bucket.ID().String(),
		Listings:  []ListingFiles{{StorageID: bucket.ID(), InventoryID: extid.Payload{4}, Attempts: 2}},
	}
	if !reflect.DeepEqual(plan, want) {
		t.Fatalf("plan = %+v, want %+v", plan, want)
	}
}

func TestRemovalGivesTheMarkerItLeaves(t *testing.T) {
	disk := testtemp.NewDisk(t)

	for _, test := range []struct {
		expected bool
		want     *string
	}{
		{false, nil},
		{true, new(filepath.Join(disk.Path, MarkerFileName))},
	} {
		holder := removalHolder(disk.Address.String())
		holder.Filesystem.MarkerExpected = test.expected

		plan, err := judgeRemoval(RemovalSnapshot{Resource: holder}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(plan.Removal.MarkerPath, test.want) || plan.OwnFolder != "" {
			t.Fatalf("marker_required %v: plan = %+v", test.expected, plan)
		}
	}
}
