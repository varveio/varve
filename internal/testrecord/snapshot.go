// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// snapshot is what a record holds, each value under a name that says where it
// is: that of a storage begins with the storage's ID, and one of the whole
// record with "record ".
type snapshot map[string]any

// everything reads all that the record holds, through the reads of Store. A
// write that must write nothing leaves it the same. TestEveryStoreMethodHasAClass
// says of each method of Store whether it is one of these reads.
//
// A refusal case states what the record holds, literally, and that the refusal
// changed nothing, by wantHeld. The second never replaces the first: a record
// that was wrong before the refusal is the same after it.
func (r *record) everything() snapshot {
	r.t.Helper()
	held := snapshot{}

	status, err := r.store.ReadStatus(r.ctx(), storage.StatusRequest{})
	r.keep(held, "record status", status, err)
	own, err := r.store.GetRecordMachine(r.ctx())
	r.keep(held, "record own machine", own, err)
	machines, err := r.store.ListMachines(r.ctx())
	r.keep(held, "record machines", machines, err)
	accounts, err := r.store.ListCloudAccounts(r.ctx())
	r.keep(held, "record cloud accounts", accounts, err)
	locators, err := r.store.ListFilesystemLocators(r.ctx())
	r.keep(held, "record locators", slices.Sorted(slices.Values(locators)), err)
	keys, err := r.store.ListTagKeyPage(r.ctx(), storage.TagListQuery{Limit: 100})
	r.keep(held, "record tag keys", keys, err)
	for _, key := range keys.Items {
		values, err := r.store.ListTagValuePage(r.ctx(), key.Key, storage.TagListQuery{Limit: 100})
		r.keep(held, "record tag values of "+key.Key, values, err)
	}

	resources, err := r.store.ListResources(r.ctx())
	if err != nil {
		r.t.Fatalf("ListResources = %v", err)
	}
	for _, resource := range resources {
		held[resource.ID().String()+" in the list"] = resource
		r.everythingOf(held, resource.ID())
	}
	filesystems, err := r.store.ListFilesystems(r.ctx())
	if err != nil {
		r.t.Fatalf("ListFilesystems = %v", err)
	}
	for _, filesystem := range filesystems {
		held[storageID(extid.Filesystem, filesystem.ID).String()+" in the Filesystems"] = filesystem
	}
	buckets, err := r.store.ListBuckets(r.ctx())
	if err != nil {
		r.t.Fatalf("ListBuckets = %v", err)
	}
	for _, bucket := range buckets {
		held[storageID(extid.Bucket, bucket.ID).String()+" in the Buckets"] = bucket
	}

	queried, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Limit: 1000})
	if err != nil || queried.HasMore {
		r.t.Fatalf("QueryPaths = (more %t, %v), want every path", queried.HasMore, err)
	}
	for _, path := range queried.Records {
		held[path.StorageID.String()+" queried path "+strconv.Quote(path.Path)] = path
	}
	for owner, set := range queried.Tags {
		held[owner+" queried tags"] = sortedTags(set)
	}

	inventories, total, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{}, nil, 100)
	if err != nil || total != int64(len(inventories)) {
		r.t.Fatalf("ListInventoryRecords = (%d of %d, %v), want every inventory", len(inventories), total, err)
	}
	for _, inventory := range inventories {
		read, err := r.store.GetInventoryRecord(r.ctx(), inventory.ID)
		if err != nil {
			r.t.Fatalf("GetInventoryRecord = %v", err)
		}
		wantSame(r.t, "the inventory in the list and by ID", inventory, read)
		held[inventoryName(read)] = read
		usable, err := r.store.UsableInventory(r.ctx(), inventory.ID)
		r.keep(held, inventoryName(read)+" pins", usable.Snapshot, err)
		if read.Attempt != nil {
			state, err := r.store.ListingAttemptState(r.ctx(), inventory.ID, *read.Attempt)
			r.keep(held, inventoryName(read)+" attempt", state, err)
		}
	}
	// A row listed twice is filed once under its ID, so each list's length is held too.
	held["record list lengths"] = []int{len(resources), len(filesystems), len(buckets), len(queried.Records), len(inventories)}
	return held
}

// inventoryName is the name of inventory's record in a snapshot.
func inventoryName(inventory storage.InventoryRecord) string {
	return inventory.StorageID.String() + " recorded inventory " + extid.NewInventoryID(inventory.ID).String()
}

// keep adds value, which a read answered with err, to held as name.
func (r *record) keep(held snapshot, name string, value any, err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatalf("read %s = %v", name, err)
	}
	held[name] = value
}

// everythingOf adds to held what the reads of the storage id, and of each of
// its registered paths, answer. A Filesystem has no stored figures to read.
func (r *record) everythingOf(held snapshot, id extid.StorageID) {
	r.t.Helper()
	of := id.String() + " "
	resource, err := r.store.GetResource(r.ctx(), id)
	r.keep(held, of+"resource", resource, err)
	inUse, found, err := r.store.InventoryInUse(r.ctx(), id)
	r.keep(held, of+"inventory in use", inUse, err)
	held[of+"has an inventory in use"] = found
	handle, found, err := r.store.GetInventoryHandle(r.ctx(), id)
	r.keep(held, of+"handle", handle, err)
	held[of+"has a handle"] = found
	active, found, err := r.store.ActiveInventory(r.ctx(), id)
	r.keep(held, of+"active inventory", active, err)
	held[of+"has an active inventory"] = found
	registered, err := r.store.RegisteredPathsUnder(r.ctx(), id, "")
	r.keep(held, of+"registered paths", registered, err)

	f := figuresRecord{record: r, lake: id}
	if id.Type == extid.Bucket {
		held[of+"figures counted for"], held[of+"rules"] = f.source(), f.ruleSets()
	}
	for _, path := range registered {
		at := of + "path " + strconv.Quote(path.Path) + " "
		row, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), path.Path)
		r.keep(held, at+"registration", row, err)
		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), id, path.Path, 0, true)
		r.keep(held, at+"generation", claim.Generation, err)
		state := r.state(id, path.Path)
		state.Tags = sortedTags(state.Tags)
		held[at+"metadata"] = state
		if id.Type == extid.Bucket {
			held[at+"figures"], held[at+"patterns"] = f.stored(path.Path, true), f.patterns(path.Path)
		}
	}
}

// sortedTags is set by path, key and value, as its order is not stated.
func sortedTags(set []storage.TagRecord) []storage.TagRecord {
	return slices.SortedFunc(slices.Values(set), func(left, right storage.TagRecord) int { return strings.Compare(tagKey(left), tagKey(right)) })
}

// others is what held has of every storage but id, and nothing of the whole
// record.
func (held snapshot) others(id extid.StorageID) snapshot {
	left := maps.Clone(held)
	maps.DeleteFunc(left, func(name string, _ any) bool {
		return strings.HasPrefix(name, "record ") || strings.HasPrefix(name, id.String()+" ")
	})
	return left
}

// wantHeld fails t for each value of got that is not as in want, or is in one
// of them alone.
func wantHeld(t *testing.T, when string, got, want snapshot) {
	t.Helper()
	names := maps.Clone(want)
	maps.Copy(names, got)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		left, inGot := got[name]
		right, inWant := want[name]
		if inGot != inWant {
			t.Errorf("%s: %s is held %t, want %t", when, name, inGot, inWant)
			continue
		}
		wantSame(t, when+": "+name, left, right)
	}
}
