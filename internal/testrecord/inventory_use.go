// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"strconv"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// inventoryUseRules are the rules of which inventory a storage has in use.
// A patch selects one (storage.InventorySelection). An import puts one in
// use automatically, or records why not (storage.InventoryImportStore).
var inventoryUseRules = []rule{
	{"Selection", testInventorySelection, core},
	{"RefusalRecorded", testInventoryUseRefusal, core},
	{"AutomaticPrefix", testAutomaticPrefixUse, core},
	{"PreparedAtAnOlderManifest", testUsePreparedAtAnOlderManifest, core},
	{"ObservationWindowSettlement", testInventoryUseObservationWindow, core},
}

// inventoryUseRecord is a Bucket, lake, with a/ and lab/ registered and
// four completed inventories, none in use. whole and other are imported and
// of the whole Bucket, as is managed, and prefix is of lab/. Another
// Bucket, pool, has the same paths and its own inventory, another, in use
// and counted. home is a Filesystem that holds managed's folder.
type inventoryUseRecord struct {
	*record
	lake, pool, home                       extid.StorageID
	whole, other, managed, prefix, another storage.InventoryRecord
}

// inventoryFolder is the path of managed's folder in home.
const inventoryFolder = "inventories/managed"

func newInventoryUseRecord(t *testing.T, s *suite) inventoryUseRecord {
	t.Helper()
	r := newRecord(t, s)
	u := inventoryUseRecord{
		record: r, lake: r.addBucket(r.gcsBucket("lake", "lake")), pool: r.addBucket(r.gcsBucket("pool", "pool")),
		home: r.addFilesystem("file:///mnt/home", nil),
	}
	for _, id := range []extid.StorageID{u.lake, u.pool} {
		r.register(id, "a/", storage.RegisterPathInput{}, at(1))
		r.register(id, "lab/", storage.RegisterPathInput{Tags: tags("team", "ops"), Description: new("the lab")}, at(1))
	}

	listed := r.pending(u.lake, 1)
	settled, managed, err := r.settle(storage.ListingSettlement{ID: listed.ID, StorageID: u.lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(1), Result: listingResult(6, 1)})
	if err != nil || !settled {
		t.Fatalf("SettleListing = (%t, %v)", settled, err)
	}
	u.managed = managed
	u.whole, _ = r.external(u.lake, "gs://inventories/lake", 1, 1)
	u.other, _ = r.external(u.lake, "gs://inventories/lake", 2, 1)
	u.prefix, _ = r.externalUnder(u.lake, "lab/", "gs://inventories/lab", 3, 1)
	u.another, _ = r.external(u.pool, "gs://inventories/pool", 4, 1)
	r.register(u.home, inventoryFolder, storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{"varve.inventory_id": extid.NewInventoryID(u.managed.ID).String()},
	}, at(1))
	u.use(u.pool, u.another, 4)
	u.count(u.pool)
	return u
}

// useWhole puts whole in use at minute 4 and counts it.
func (u inventoryUseRecord) useWhole() {
	u.t.Helper()
	u.use(u.lake, u.whole, 4)
	u.count(u.lake)
}

// count publishes the figures of id's paths, with patterns and rules, for
// its inventory in use. It then tags managed's folder as in use, which it
// is not, so that a later write of the tag is seen.
func (u inventoryUseRecord) count(id extid.StorageID) {
	u.t.Helper()
	f := figuresRecord{record: u.record, lake: id}
	source := f.source()
	publication := f.publication(source, source.Paths)
	summary := map[string][]byte{"": []byte(`{"n":1}`), "lab/": []byte(`{"n":2}`)}
	publication.Patterns, publication.Rules, publication.RulesFormat = summary, summary, 1
	if _, err := u.store.PublishFigures(u.ctx(), publication); err != nil {
		u.t.Fatalf("PublishFigures = %v", err)
	}
	if !f.source().Complete {
		u.t.Fatal("FiguresSource after a count is not complete")
	}
	u.register(u.home, inventoryFolder, storage.RegisterPathInput{Tags: tags("varve.in_use", "true")}, at(5))
}

// inventory reads the record of the inventory id, nil for none.
func (u inventoryUseRecord) inventory(id extid.Payload) *storage.InventoryRecord {
	u.t.Helper()
	records, _, err := u.store.ListInventoryRecords(u.ctx(), storage.InventoryFilter{}, nil, 10)
	if err != nil {
		u.t.Fatalf("ListInventoryRecords = %v", err)
	}
	for _, record := range records {
		if record.ID == id {
			read, err := u.store.GetInventoryRecord(u.ctx(), id)
			if err != nil {
				u.t.Fatalf("GetInventoryRecord = %v", err)
			}
			wantSame(u.t, "the inventory in the list and by ID", record, read)
			return &read
		}
	}
	return nil
}

// wantInUse fails the test unless want, nil for none, is lake's inventory
// in use, by every read that says which one is.
func (u inventoryUseRecord) wantInUse(want *storage.InventoryRecord) {
	u.t.Helper()
	inUse, found, err := u.store.InventoryInUse(u.ctx(), u.lake)
	handle, handled, handleErr := u.store.GetInventoryHandle(u.ctx(), u.lake)
	if err != nil || handleErr != nil {
		u.t.Fatalf("InventoryInUse = %v, GetInventoryHandle = %v", err, handleErr)
	}
	if found != (want != nil) || handled != found {
		u.t.Fatalf("InventoryInUse found %t, GetInventoryHandle found %t, want %t", found, handled, want != nil)
	}
	if want != nil {
		listed := useOf(u.lake, *want, 5).Handle
		if inUse.ID != want.ID || !same(handle.InventoryID, &want.ID) || handle.ManifestSHA256 != listed.ManifestSHA256 || handle.ScopePrefix != listed.ScopePrefix {
			u.t.Errorf("InventoryInUse = %s, GetInventoryHandle = %s, want inventory %s with its manifest and prefix", format(inUse), format(handle), format(want.ID))
		}
	}
	for _, each := range []storage.InventoryRecord{u.whole, u.other, u.prefix} {
		if read := u.inventory(each.ID); read != nil && read.InUse != (want != nil && each.ID == want.ID) {
			u.t.Errorf("inventory %s reads in use %t, with %s in use", format(each.ID), read.InUse, format(want))
		}
	}
}

// wantWholeUsed fails the test unless lake is as useWhole left it: whole is
// in use, lake has no description, the root is read from whole's listing,
// a/ from its count, and lab/ is unobserved. another stays in use in pool.
func (u inventoryUseRecord) wantWholeUsed() {
	u.t.Helper()
	u.wantInUse(&u.whole)
	if another := u.inventory(u.another.ID); another == nil || !another.InUse {
		u.t.Errorf("the inventory of pool = %s, want it in use", format(another))
	}
	lake, err := u.store.GetResource(u.ctx(), u.lake)
	if err != nil {
		u.t.Fatalf("GetResource = %v", err)
	}
	wantSame(u.t, "description", lake.Description, (*string)(nil))
	version := storage.InventoryVersion{InventoryID: u.whole.ID, ManifestSHA256: manifest(1)}
	root := fromInventory(subtree(observation.KindPrefix, 4, 1, 10, nil, 0), version)
	a := fromInventory(subtree(observation.KindPrefix, 4, 2, 30, nil, 1), version)
	for path, want := range map[string]*storage.ObservationRecord{"": &root, "a/": &a, "lab/": nil} {
		wantSame(u.t, "observation of "+strconv.Quote(path), u.observation(u.lake, path), want)
	}
}

// remove deletes inventory, which is not in use.
func (u inventoryUseRecord) remove(inventory storage.InventoryRecord) {
	u.t.Helper()
	if _, _, err := u.store.DeleteInventory(u.ctx(), inventory.ID, ""); err != nil {
		u.t.Fatalf("DeleteInventory = %v", err)
	}
}

// selecting updates lake with selection and description, nil for none.
func (u inventoryUseRecord) selecting(selection *storage.InventorySelection, description *string) (storage.Resource, error) {
	return u.store.UpdateStorage(u.ctx(), storage.StorageRef{ID: &u.lake}, at(6), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		current.Description = description
		return current, nil
	}, storage.UpdateStorageOptions{Selection: selection})
}

// testInventorySelection updates a storage with a selection of its
// inventory in use (storage.UpdateStorageOptions.Selection), while a
// listing of the whole storage is in use. Use puts its inventory in use,
// one of a prefix too, with the observations its read gives. A selection
// of nothing takes the one in use out of use, and every observation stays.
// Kept, no selection, and Use of the one in use change no inventory.
//
// The storage's own change is written in the same transaction, so a
// refusal leaves it out too. As Kept, an inventory out of use since is
// storage.ErrSelectionChanged, and one that is gone is
// storage.ErrInventoryNotFound. Another storage's inventory is not usable,
// as Kept and as Use.
func testInventorySelection(t *testing.T, s *suite) {
	use := func(u inventoryUseRecord, inventory storage.InventoryRecord) *storage.InventorySelection {
		return &storage.InventorySelection{Use: new(useOf(u.lake, inventory, 5))}
	}
	otherStorage := func(t *testing.T, err error) {
		wantCode(t, "UpdateStorage", err, "INVENTORY_NOT_USABLE")
		var refusal *apierr.Error
		if errors.As(err, &refusal) && refusal.Details()["reason"] != storage.UseRefusedOtherStorage {
			t.Errorf("UpdateStorage refused for %v, want %s", refusal.Details()["reason"], storage.UseRefusedOtherStorage)
		}
	}
	for _, test := range []struct {
		name string
		// selection selects, after any change of the record it makes.
		selection func(u inventoryUseRecord) *storage.InventorySelection
		// inUse is the inventory then in use, nil for none, and read the
		// path its listing gives an observation, nil for no change of one.
		// unchanged is a selection that writes nothing by itself.
		inUse     func(u inventoryUseRecord) *storage.InventoryRecord
		read      *string
		unchanged bool
		// refused checks the refusal, nil where the update is written.
		refused func(t *testing.T, err error)
	}{
		{name: "Use", selection: func(u inventoryUseRecord) *storage.InventorySelection { return use(u, u.other) },
			inUse: func(u inventoryUseRecord) *storage.InventoryRecord { return &u.other }, read: new("")},
		{name: "UseOfPrefix", selection: func(u inventoryUseRecord) *storage.InventorySelection { return use(u, u.prefix) },
			inUse: func(u inventoryUseRecord) *storage.InventoryRecord { return &u.prefix }, read: new("lab/")},
		{name: "UseOfTheOneInUse", unchanged: true, selection: func(u inventoryUseRecord) *storage.InventorySelection { return use(u, u.whole) },
			inUse: func(u inventoryUseRecord) *storage.InventoryRecord { return &u.whole }},
		{name: "None", selection: func(inventoryUseRecord) *storage.InventorySelection { return &storage.InventorySelection{} },
			inUse: func(inventoryUseRecord) *storage.InventoryRecord { return nil }},
		{name: "NoneOfNone", unchanged: true, selection: func(u inventoryUseRecord) *storage.InventorySelection {
			if _, err := u.selecting(&storage.InventorySelection{}, nil); err != nil {
				u.t.Fatalf("UpdateStorage = %v", err)
			}
			return &storage.InventorySelection{}
		}, inUse: func(inventoryUseRecord) *storage.InventoryRecord { return nil }},
		{name: "Kept", unchanged: true, selection: func(u inventoryUseRecord) *storage.InventorySelection {
			return &storage.InventorySelection{Kept: &u.whole.ID}
		}, inUse: func(u inventoryUseRecord) *storage.InventoryRecord { return &u.whole }},
		{name: "NoSelection", unchanged: true, selection: func(inventoryUseRecord) *storage.InventorySelection { return nil },
			inUse: func(u inventoryUseRecord) *storage.InventoryRecord { return &u.whole }},

		{name: "UseGone", selection: func(u inventoryUseRecord) *storage.InventorySelection {
			u.remove(u.other)
			return use(u, u.other)
		}, refused: func(t *testing.T, err error) { wantIs(t, "UpdateStorage", err, storage.ErrInventoryNotFound) }},
		{name: "UseOfAnotherStorages", selection: func(u inventoryUseRecord) *storage.InventorySelection { return use(u, u.another) }, refused: otherStorage},
		{name: "UsePreparedForAnotherStorage", selection: func(u inventoryUseRecord) *storage.InventorySelection {
			return &storage.InventorySelection{Use: new(useOf(u.pool, u.another, 5))}
		}, refused: otherStorage},
		{name: "KeptOutOfUse", selection: func(u inventoryUseRecord) *storage.InventorySelection {
			return &storage.InventorySelection{Kept: &u.other.ID}
		}, refused: func(t *testing.T, err error) { wantIs(t, "UpdateStorage", err, storage.ErrSelectionChanged) }},
		{name: "KeptGone", selection: func(u inventoryUseRecord) *storage.InventorySelection {
			u.remove(u.other)
			return &storage.InventorySelection{Kept: &u.other.ID}
		}, refused: func(t *testing.T, err error) { wantIs(t, "UpdateStorage", err, storage.ErrInventoryNotFound) }},
		{name: "KeptOfAnotherStorage", selection: func(u inventoryUseRecord) *storage.InventorySelection {
			return &storage.InventorySelection{Kept: &u.another.ID}
		}, refused: otherStorage},
	} {
		t.Run(test.name, func(t *testing.T) {
			u := newInventoryUseRecord(t, s)
			u.useWhole()
			selection := test.selection(u)
			held := u.everything()
			observations := map[string]*storage.ObservationRecord{"": u.observation(u.lake, ""), "a/": u.observation(u.lake, "a/"), "lab/": u.observation(u.lake, "lab/")}

			if test.unchanged {
				if _, err := u.selecting(selection, nil); err != nil {
					t.Fatalf("UpdateStorage = %v", err)
				}
				wantHeld(t, "after the selection alone", u.everything(), held)
			}

			answered, err := u.selecting(selection, new("selected"))
			if test.refused != nil {
				if err == nil {
					t.Error("UpdateStorage = nil, want a refusal")
				}
				test.refused(t, err)
				u.wantWholeUsed()
				wantHeld(t, "after the refusal", u.everything(), held)
				return
			}
			if err != nil {
				t.Fatalf("UpdateStorage = %v", err)
			}
			after, err := u.store.GetResource(u.ctx(), u.lake)
			if err != nil {
				t.Fatalf("GetResource = %v", err)
			}
			wantSame(t, "UpdateStorage", answered, after)
			wantSame(t, "description", after.Description, new("selected"))
			want := test.inUse(u)
			u.wantInUse(want)
			if test.read != nil {
				read := useOf(u.lake, *want, 5).Read.Found[*test.read]
				read = fromInventory(read, storage.InventoryVersion{InventoryID: want.ID, ManifestSHA256: want.Result.ManifestSHA256})
				observations[*test.read] = &read
			}
			for path, want := range observations {
				wantSame(t, "observation of "+strconv.Quote(path), u.observation(u.lake, path), want)
			}
		})
	}
}

// refuse records that inventory was refused for reason before the
// transaction of its use, and returns the refusal.
func (u inventoryUseRecord) refuse(inventory storage.InventoryRecord, reason string) *storage.InventoryError {
	u.t.Helper()
	refusal := storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": reason}}
	if err := u.store.RecordInventoryUseRefusal(u.ctx(), inventory.ID, refusal); err != nil {
		u.t.Fatalf("RecordInventoryUseRefusal = %v", err)
	}
	return &refusal
}

// testInventoryUseRefusal records why an inventory was not put in use
// (RecordInventoryUseRefusal) while a listing of the whole storage is in
// use. The inventory reads the refusal as its use error, by ID and in the
// list; it stays completed, and the one in use stays. Put in use since,
// automatically or by a patch, it has no use error, and none is recorded
// on it then. A listing of a prefix keeps the use error it had, or none,
// but for that of a listing that is incomplete, which is recorded.
// Recording the refusal of an inventory that is gone writes nothing and is
// no error.
func testInventoryUseRefusal(t *testing.T, s *suite) {
	t.Run("Recorded", func(t *testing.T) {
		u := newInventoryUseRecord(t, s)
		u.useWhole()
		want := u.everything()
		u.other.UseError = u.refuse(u.other, storage.UseRefusedUnreadable)
		want[inventoryName(u.other)] = u.other
		wantHeld(t, "after the refusal", u.everything(), want)
	})
	t.Run("Gone", func(t *testing.T) {
		u := newInventoryUseRecord(t, s)
		u.useWhole()
		u.remove(u.other)
		held := u.everything()
		u.refuse(u.other, storage.UseRefusedUnreadable)
		wantHeld(t, "after the refusal", u.everything(), held)
	})
	for _, test := range []struct {
		name string
		put  func(u inventoryUseRecord)
	}{
		{"UsedAutomatically", func(u inventoryUseRecord) { u.use(u.lake, u.other, 5) }},
		{"UsedByPatch", func(u inventoryUseRecord) {
			if _, err := u.selecting(&storage.InventorySelection{Use: new(useOf(u.lake, u.other, 5))}, nil); err != nil {
				u.t.Fatalf("UpdateStorage = %v", err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			u := newInventoryUseRecord(t, s)
			u.useWhole()
			u.refuse(u.other, storage.UseRefusedUnreadable)
			test.put(u)
			u.count(u.lake)
			held := u.everything()
			if used := u.inventory(u.other.ID); !used.InUse || used.UseError != nil {
				t.Errorf("the inventory put in use = %s, want it in use with no use error", format(used))
			}
			u.refuse(u.other, storage.UseRefusedVolumeChanged)
			wantHeld(t, "after a refusal of the one in use", u.everything(), held)
		})
	}
	for _, test := range []struct {
		name  string
		tried bool
	}{{"PrefixNeverTried", false}, {"PrefixRefusedBefore", true}} {
		t.Run(test.name, func(t *testing.T) {
			u := newInventoryUseRecord(t, s)
			if test.tried {
				u.prefix.UseError = u.refuse(u.prefix, storage.UseRefusedUnreadable)
			}
			wantSame(t, "the prefix's inventory", u.inventory(u.prefix.ID), &u.prefix)
			u.useWhole()
			held := u.everything()
			u.refuse(u.prefix, storage.UseRefusedVolumeChanged)
			wantHeld(t, "after the refusal", u.everything(), held)
		})
	}
	t.Run("PrefixIncomplete", func(t *testing.T) {
		u := newInventoryUseRecord(t, s)
		u.useWhole()
		want := u.everything()
		refusal := storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable, "cause": storage.UseCauseIncomplete}}
		if err := u.store.RecordInventoryUseRefusal(u.ctx(), u.prefix.ID, refusal); err != nil {
			t.Fatalf("RecordInventoryUseRefusal = %v", err)
		}
		u.prefix.UseError = &refusal
		want[inventoryName(u.prefix)] = u.prefix
		wantHeld(t, "after the refusal", u.everything(), want)
	})
}

// testAutomaticPrefixUse puts a listing of a prefix in use automatically
// (PutInventoryInUse), as an import does. A listing of the whole storage
// stays in use, and nothing is written: the prefix keeps its use error, or
// none. The answer is then neither a change nor a refusal. With no
// inventory in use, or one of a prefix, it is put in use.
func testAutomaticPrefixUse(t *testing.T, s *suite) {
	for _, test := range []struct {
		name string
		// inUse puts an inventory in use before, or none.
		inUse func(u inventoryUseRecord)
		whole bool
	}{
		{"BesideWhole", func(u inventoryUseRecord) { u.useWhole() }, true},
		{"BesideWholeOnceRefused", func(u inventoryUseRecord) {
			u.refuse(u.prefix, storage.UseRefusedUnreadable)
			u.useWhole()
		}, true},
		{"BesideNone", func(inventoryUseRecord) {}, false},
		{"BesidePrefix", func(u inventoryUseRecord) {
			first, _ := u.externalUnder(u.lake, "lab/", "gs://inventories/lab", 5, 1)
			u.use(u.lake, first, 4)
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			u := newInventoryUseRecord(t, s)
			test.inUse(u)
			held := u.everything()
			result, err := u.store.PutInventoryInUse(u.ctx(), useOf(u.lake, u.prefix, 5), at(5))
			if err != nil || result.Changed == test.whole || result.Refusal != nil {
				t.Fatalf("PutInventoryInUse = (%s, %v), want changed %t and no refusal", format(result), err, !test.whole)
			}
			if test.whole {
				u.wantInUse(&u.whole)
				wantHeld(t, "after the use", u.everything(), held)
				return
			}
			u.wantInUse(&u.prefix)
		})
	}
}

// testUsePreparedAtAnOlderManifest puts an inventory in use by a use prepared
// before a new version of it was published: one kept in place, and a client's.
//
// While the inventory is in use, the answer is neither a change nor a refusal
// (StoragePatch.inventory_id, Putting an inventory in use). Once another is, it
// is storage.ErrSelectionChanged (storage.InventoryImportStore.PutInventoryInUse).
// Nothing is written in either case. A use prepared at the new manifest is
// taken.
func testUsePreparedAtAnOlderManifest(t *testing.T, s *suite) {
	for _, test := range []struct {
		name     string
		received bool
	}{{"InPlace", false}, {"InRecord", true}} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			// Retention would delete unused, had the use of a client's applied it.
			lake := r.clientBucket("lake", storage.RetentionLatest)
			put := func(use storage.InventoryUse, minutes int) (storage.InventoryUseResult, error) {
				t.Helper()
				if !test.received {
					return r.store.PutInventoryInUse(r.ctx(), use, at(minutes))
				}
				result, dropped, err := r.store.PutReceivedInventoryInUse(r.ctx(), use, at(minutes), "")
				wantNone(t, "the files deleted", dropped, nil)
				return result, err
			}
			var listed storage.InventoryRecord
			if test.received {
				listed, _ = r.receive(r.committed(lake, storage.OriginClient, 1, 1))
			} else {
				listed, _ = r.external(lake, "gs://inventories/lake", 1, 1)
			}
			r.use(lake, listed, 2)
			unused, _ := r.receive(r.committed(lake, storage.OriginClient, 2, 2))
			stale := useOf(lake, listed, 3)
			v := versionRecord{record: r, lake: lake, first: storage.InventoryVersion{InventoryID: listed.ID, ManifestSHA256: manifest(1)}}
			if _, err := r.store.PublishInventoryVersion(r.ctx(), lake, v.belowUnregistered(v.first, manifest(3), 2, 4)); err != nil {
				t.Fatalf("PublishInventoryVersion = %v", err)
			}
			current := r.readInventory(listed.ID)
			if !current.InUse || current.Result.ManifestSHA256 != manifest(3) {
				t.Fatalf("the inventory after its new version reads %s, want it in use at manifest 3", format(current))
			}

			held := r.everything()
			result, err := put(stale, 5)
			if err != nil {
				t.Errorf("the older use of the inventory in use = %v, want no error", err)
			}
			wantSame(t, "the older use of the inventory in use", result, storage.InventoryUseResult{})
			wantSame(t, "the inventory in use", r.readInventory(listed.ID), current)
			if stored := (figuresRecord{record: r, lake: lake}).stored("", false); !same(stored.InventoryID, &listed.ID) || stored.ManifestSHA256 != manifest(3) {
				t.Errorf("StoredFigures after the use of the one in use = %s, want its handle at manifest 3", format(stored))
			}
			r.wantInventories("after the use of the one in use", lake, listed.ID, unused.ID)
			wantHeld(t, "after the use of the one in use", r.everything(), held)

			other, _ := r.external(lake, "gs://inventories/lake", 4, 1)
			r.use(lake, other, 6)
			held = r.everything()
			result, err = put(stale, 7)
			wantIs(t, "the older use once another is in use", err, storage.ErrSelectionChanged)
			wantSame(t, "the older use once another is in use", result, storage.InventoryUseResult{})
			if read := r.readInventory(other.ID); !read.InUse {
				t.Errorf("the other inventory reads %s, want it still in use", format(read))
			}
			r.wantInventories("after the refusal", lake, listed.ID, unused.ID, other.ID)
			wantHeld(t, "after the refusal", r.everything(), held)

			r.use(lake, r.readInventory(listed.ID), 8)
		})
	}
}

// testInventoryUseObservationWindow puts an older inventory and then a newer
// inventory in use through both PutInventoryInUse and UpdateStorage: a path
// holding a newer live observation (ObservedFrom = T2) keeps it when an older
// inventory (ObservedFrom = T1 < T2, even with a later ObservedAt) is put in
// use, while an older observation (ObservedFrom = T0 < T1) is replaced; then
// putting a newer inventory (ObservedFrom = T3 > T2) in use replaces both.
func testInventoryUseObservationWindow(t *testing.T, s *suite) {
	for _, method := range []struct {
		name string
		put  func(r *record, lake extid.StorageID, use storage.InventoryUse, minutes int)
	}{
		{"PutInventoryInUse", func(r *record, _ extid.StorageID, use storage.InventoryUse, minutes int) {
			r.t.Helper()
			res, err := r.store.PutInventoryInUse(r.ctx(), use, at(minutes))
			if err != nil || !res.Changed || res.Refusal != nil {
				r.t.Fatalf("PutInventoryInUse = (%s, %v), want changed", format(res), err)
			}
		}},
		{"UpdateStorage", func(r *record, lake extid.StorageID, use storage.InventoryUse, minutes int) {
			r.t.Helper()
			if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &lake}, at(minutes), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
				return current, nil
			}, storage.UpdateStorageOptions{Selection: &storage.InventorySelection{Use: &use}}); err != nil {
				r.t.Fatalf("UpdateStorage = %v", err)
			}
		}},
	} {
		t.Run(method.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake := r.addBucket(r.gcsBucket("lake", "lake"))
			r.register(lake, "fresh/", storage.RegisterPathInput{}, at(1))
			r.register(lake, "stale/", storage.RegisterPathInput{}, at(1))

			freshLive := inWindow(subtree(observation.KindPrefix, 21, 5, 50, nil, 1), 20, 21) // ObservedFrom = T2 = 20
			staleLive := inWindow(subtree(observation.KindPrefix, 5, 1, 10, nil, 1), 5, 5)    // ObservedFrom = T0 = 5
			r.observe(lake, "fresh/", freshLive)
			r.observe(lake, "stale/", staleLive)

			// Put an older inventory (ObservedFrom = T1 = 10, ObservedAt = 25 > 21) in use.
			older, _ := r.external(lake, "gs://inventories/lake", 1, 10)
			useOlder := useOf(lake, older, 10)
			useOlder.Read.BeganAt, useOlder.Read.EndedAt = at(10), at(25)
			useOlder.Read.Captured["fresh/"], useOlder.Read.Captured["stale/"] = true, true
			olderRoot := unstamped(subtree(observation.KindPrefix, 0, 6, 60, nil, 1))
			olderFresh := unstamped(subtree(observation.KindPrefix, 0, 3, 30, nil, 1))
			olderStale := unstamped(subtree(observation.KindPrefix, 0, 2, 20, nil, 1))
			useOlder.Read.Found = map[string]storage.ObservationRecord{"": olderRoot, "fresh/": olderFresh, "stale/": olderStale}
			method.put(r, lake, useOlder, 25)

			olderVer := storage.InventoryVersion{InventoryID: older.ID, ManifestSHA256: manifest(1)}
			wantOlderRoot := fromInventory(inWindow(olderRoot, 10, 25), olderVer)
			wantOlderStale := fromInventory(inWindow(olderStale, 10, 25), olderVer)
			wantSame(t, "root after older inventory", r.observation(lake, ""), &wantOlderRoot)
			wantSame(t, "fresh/ preserved against older inventory", r.observation(lake, "fresh/"), &freshLive)
			wantSame(t, "stale/ replaced by older inventory", r.observation(lake, "stale/"), &wantOlderStale)

			// Put a newer inventory (ObservedFrom = T3 = 30 > T2 = 20) in use.
			newer, _ := r.external(lake, "gs://inventories/lake", 2, 30)
			useNewer := useOf(lake, newer, 30)
			useNewer.Read.Captured["fresh/"], useNewer.Read.Captured["stale/"] = true, true
			newerRoot := unstamped(subtree(observation.KindPrefix, 0, 12, 120, nil, 2))
			newerFresh := unstamped(subtree(observation.KindPrefix, 0, 7, 70, nil, 2))
			newerStale := unstamped(subtree(observation.KindPrefix, 0, 5, 50, nil, 2))
			useNewer.Read.Found = map[string]storage.ObservationRecord{"": newerRoot, "fresh/": newerFresh, "stale/": newerStale}
			method.put(r, lake, useNewer, 30)

			newerVer := storage.InventoryVersion{InventoryID: newer.ID, ManifestSHA256: manifest(2)}
			wantNewerRoot := fromInventory(inWindow(newerRoot, 30, 30), newerVer)
			wantNewerFresh := fromInventory(inWindow(newerFresh, 30, 30), newerVer)
			wantNewerStale := fromInventory(inWindow(newerStale, 30, 30), newerVer)
			wantSame(t, "root after newer inventory", r.observation(lake, ""), &wantNewerRoot)
			wantSame(t, "fresh/ replaced by newer inventory", r.observation(lake, "fresh/"), &wantNewerFresh)
			wantSame(t, "stale/ replaced by newer inventory", r.observation(lake, "stale/"), &wantNewerStale)
		})
	}
}
