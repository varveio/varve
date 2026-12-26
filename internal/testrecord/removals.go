// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// removalRules are the rules of the removal of a storage from the record
// (storage.StorageRemovalRepository), as removeStorage in the HTTP contract
// states them. No rule gives a home, so no registration of Varve's own
// folders in another storage is asked for here.
var removalRules = []rule{
	{"Refused", testRemovalRefused, core},
	{"Removed", testRemovalTakesTheStorage, core},
	{"AccountAndMachineStay", testRemovalLeavesAccountAndMachine, core},
	{"Unknown", testRemovalOfNone, core},
}

// removalRecord is an inventoryUseRecord with something of everything a
// removal takes. lake has whole in use, counted, an automatic registration,
// q/, a received inventory, and a live observation of lab/. It is of a cloud
// account. Its root, a/ and kept/ have metadata, kept/ only a key of Varve's
// own. home has the slug home, an inventory in use too, seen, and metadata on
// its root.
type removalRecord struct {
	inventoryUseRecord
	received storage.InventoryRecord
	seen     storage.InventoryRecord
}

func newRemovalRecord(t *testing.T, s *suite) removalRecord {
	t.Helper()
	r := removalRecord{inventoryUseRecord: newInventoryUseRecord(t, s)}
	r.register(r.lake, "", storage.RegisterPathInput{Description: new("the lake"), Tags: tags("tier", "gold")}, at(1))
	r.register(r.lake, "a/", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"n": 1.5}}, at(1))
	r.register(r.lake, "kept/", storage.RegisterPathInput{Tags: tags("varve.x", "1")}, at(1))
	r.register(r.home, "", storage.RegisterPathInput{Description: new("the home"), Tags: tags("site", "lab")}, at(1))
	r.received, _ = r.receive(r.committed(r.lake, storage.OriginImported, 7, 2))

	account := r.cloudAccount(storage.CloudProviderGCP, "research")
	r.addCloudAccount(account)
	r.update(r.lake, func(lake *storage.Resource) error {
		lake.Bucket.CloudAccount = &account.ID
		return nil
	})

	r.use(r.lake, r.whole, 4)
	f := figuresRecord{record: r.record, lake: r.lake}
	source := f.source()
	publication := f.publication(source, append(slices.Clone(source.Paths), "q/"))
	publication.Register = map[string]storage.RegistrationMethod{"q/": storage.RegisteredByObjectCount}
	if _, err := r.store.PublishFigures(r.ctx(), publication); err != nil {
		t.Fatalf("PublishFigures = %v", err)
	}
	r.count(r.lake)
	r.observe(r.lake, "lab/", subtree(observation.KindPrefix, 7, 2, 20, nil, 1))

	r.seen, _ = r.external(r.home, "gs://inventories/home", 5, 1)
	r.use(r.home, r.seen, 4)
	r.update(r.home, func(home *storage.Resource) error { return setSlug(home, "home") })
	return r
}

// update applies change to the storage id.
func (r removalRecord) update(id extid.StorageID, change func(*storage.Resource) error) {
	r.t.Helper()
	if _, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &id}, at(5), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
		return current, change(&current)
	}, storage.UpdateStorageOptions{}); err != nil {
		r.t.Fatalf("UpdateStorage = %v", err)
	}
}

// allow is a judge that lets every removal go on.
func allow(storage.RemovalSnapshot) (storage.RemovalPlan, error) {
	return storage.RemovalPlan{}, nil
}

// testRemovalRefused refuses the removal of a Bucket and of a Filesystem,
// named by slug and by ID, in the judge. The judge's error is returned and
// nothing is written, although the judge planned the removal beside it.
//
// The judge is shown what storage.RemovalSnapshot states: the storage as
// read, every manual registration but the root, whose order is not stated,
// and every inventory in the order it was recorded. Without a home there is
// no place of Varve's own rows.
func testRemovalRefused(t *testing.T, s *suite) {
	r := newRemovalRecord(t, s)
	held := r.everything()
	external := func(inventory storage.InventoryRecord) storage.RemovedInventory {
		return storage.RemovedInventory{ID: inventory.ID, Status: storage.InventoryCompleted, Ownership: storage.InventoryExternal, Location: *inventory.Location}
	}
	for _, test := range []struct {
		slug        string
		id          extid.StorageID
		paths       []storage.WrittenPath
		inventories []storage.RemovedInventory
	}{
		{"lake", r.lake, []storage.WrittenPath{
			{Path: "a/", OtherKeys: true},
			{Path: "kept/", ReservedKeys: true},
			{Path: "lab/", Description: new("the lab"), OtherKeys: true},
		}, []storage.RemovedInventory{
			{ID: r.managed.ID, Status: storage.InventoryCompleted, Ownership: storage.InventoryManaged, Attempt: new(int64(1))},
			external(r.whole), external(r.other), external(r.prefix),
			{ID: r.received.ID, Status: storage.InventoryCompleted, Ownership: storage.InventoryReceived},
		}},
		{"home", r.home, []storage.WrittenPath{{Path: inventoryFolder, ReservedKeys: true}}, []storage.RemovedInventory{external(r.seen)}},
	} {
		resource, err := r.store.GetResource(r.ctx(), test.id)
		if err != nil {
			t.Fatalf("GetResource(%s) = %v", test.slug, err)
		}
		for name, ref := range map[string]storage.StorageRef{"slug": {Slug: test.slug}, "ID": {ID: &test.id}} {
			what := test.slug + " by " + name
			var shown storage.RemovalSnapshot
			_, _, err := r.store.RemoveStorage(r.ctx(), ref, "", func(snapshot storage.RemovalSnapshot) (storage.RemovalPlan, error) {
				shown = snapshot
				return storage.RemovalPlan{Removal: storage.StorageRemoval{Resource: snapshot.Resource}}, errRefused
			})
			wantIs(t, "RemoveStorage of "+what, err, errRefused)

			slices.SortFunc(shown.Paths, func(left, right storage.WrittenPath) int { return strings.Compare(left.Path, right.Path) })
			wantSame(t, "what the judge of "+what+" is shown", shown, storage.RemovalSnapshot{Resource: resource, Paths: test.paths, Inventories: test.inventories})
			wantHeld(t, "after the refusal of "+what, r.everything(), held)
		}
	}
}

// testRemovalTakesTheStorage removes a Bucket, and a Filesystem, which holds
// the folder of an inventory of the Bucket. The plan's removal and listings
// are answered. No read finds the storage, its paths and what is written on
// them, its inventories, its handle or its stored figures. Every row of the
// other storages is as it was. The slug is free, and a storage added with it
// holds nothing of the one removed.
func testRemovalTakesTheStorage(t *testing.T, s *suite) {
	for _, test := range []struct {
		name        string
		id          func(r removalRecord) extid.StorageID
		inventories func(r removalRecord) []storage.InventoryRecord
		commits     func(r removalRecord) map[string]extid.Payload
		// tag is a tag key set on the removed storage alone.
		tag string
		add func(r removalRecord) extid.StorageID
	}{
		{
			name: "Bucket", tag: "tier",
			id: func(r removalRecord) extid.StorageID { return r.lake },
			inventories: func(r removalRecord) []storage.InventoryRecord {
				return []storage.InventoryRecord{r.managed, r.whole, r.other, r.prefix, r.received}
			},
			commits: func(r removalRecord) map[string]extid.Payload {
				return map[string]extid.Payload{commitKey(7): r.received.ID}
			},
			add: func(r removalRecord) extid.StorageID { return r.addBucket(r.gcsBucket("lake", "lake")) },
		},
		{
			name: "Filesystem", tag: "site",
			id:          func(r removalRecord) extid.StorageID { return r.home },
			inventories: func(r removalRecord) []storage.InventoryRecord { return []storage.InventoryRecord{r.seen} },
			commits:     func(removalRecord) map[string]extid.Payload { return nil },
			add:         func(r removalRecord) extid.StorageID { return r.addFilesystem("file:///mnt/home", new("home")) },
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRemovalRecord(t, s)
			id := test.id(r)
			held := r.everything()
			had := r.addressed(id, test.inventories(r), test.commits(r))

			plan := storage.RemovalPlan{Listings: []storage.ListingFiles{{StorageID: id, InventoryID: r.managed.ID, Attempts: 1}}}
			removal, listings, err := r.store.RemoveStorage(r.ctx(), storage.StorageRef{ID: &id}, "", func(snapshot storage.RemovalSnapshot) (storage.RemovalPlan, error) {
				plan.Removal = storage.StorageRemoval{Resource: snapshot.Resource, PathCount: 3, InventoryCount: 4, ExternalInventoryLocations: []string{"gs://inventories/lake"}}
				return plan, nil
			})
			if err != nil {
				t.Fatalf("RemoveStorage = %v", err)
			}
			wantSame(t, "RemoveStorage", removal, plan.Removal)
			wantSame(t, "RemoveStorage listings", listings, plan.Listings)

			wantHeld(t, "after the removal", r.everything().others(id), held.others(id))
			keys, err := r.store.ListTagKeyPage(r.ctx(), storage.TagListQuery{Limit: 100})
			if err != nil {
				t.Fatalf("ListTagKeyPage = %v", err)
			}
			if slices.ContainsFunc(keys.Items, func(key storage.TagKeyCount) bool { return key.Key == test.tag }) {
				t.Errorf("ListTagKeyPage = %s, want no %s, which the removed storage alone had", format(keys.Items), test.tag)
			}
			r.wantGone(id, had)

			added := test.add(r)
			for _, path := range had.paths {
				state := r.register(added, path, storage.RegisterPathInput{}, at(9))
				if state.HasMetadata(path) || state.Registration.Observation != nil {
					t.Errorf("%q registered in the storage added with the slug = %s, want nothing on it", path, format(state))
				}
			}
			after := r.everything()
			wantHeld(t, "after another storage took the slug", after.others(added), held.others(id))
			for name := range after {
				if strings.HasPrefix(name, added.String()+" recorded inventory ") {
					t.Errorf("the storage added with the slug holds %s, want no inventory", name)
				}
			}
			r.wantNoInventory(added)
		})
	}
}

// addressed is how the reads of a storage name what it holds: its slug, a
// Filesystem's locator, its registered paths with their keys, its
// inventories and the commit keys of its received inventories.
type addressed struct {
	slug, locator string
	paths         []string
	keys          []storage.RegistrationKey
	inventories   []storage.InventoryRecord
	commits       map[string]extid.Payload
}

// addressed is that of the storage id, which has inventories and commits.
func (r removalRecord) addressed(id extid.StorageID, inventories []storage.InventoryRecord, commits map[string]extid.Payload) addressed {
	r.t.Helper()
	resource, err := r.store.GetResource(r.ctx(), id)
	if err != nil {
		r.t.Fatalf("GetResource = %v", err)
	}
	registered, err := r.store.RegisteredPathsUnder(r.ctx(), id, "")
	if err != nil {
		r.t.Fatalf("RegisteredPathsUnder = %v", err)
	}
	for key, wantID := range commits {
		found, ok, err := r.store.FindCommittedInventory(r.ctx(), id, key)
		if err != nil || !ok || found.ID != wantID {
			r.t.Fatalf("FindCommittedInventory(%s) before removal = (%s, %t, %v), want %s", key, format(found), ok, err, format(wantID))
		}
	}
	had := addressed{inventories: inventories, commits: commits}
	had.slug, _ = resource.Slug()
	if resource.Filesystem != nil {
		had.locator = resource.Filesystem.CurrentLocator
	}
	for _, path := range registered {
		had.paths = append(had.paths, path.Path)
		had.keys = append(had.keys, r.state(id, path.Path).RegistrationKey)
	}
	return had
}

// gone fails the test unless a read of a removed storage found nothing:
// empty, or an error that says what it names is not there. Which of them each
// read answers is not stated.
func (r removalRecord) gone(what string, empty bool, err error) {
	r.t.Helper()
	missing := notFound(err) || errors.Is(err, storage.ErrPathRecordNotFound) || errors.Is(err, storage.ErrRegistrationGone) || errors.Is(err, storage.ErrInventoryNotFound)
	if err == nil && !empty || err != nil && !missing {
		r.t.Errorf("%s of the removed storage found something %t, error %v; want nothing found", what, !empty, err)
	}
}

// wantGone fails the test unless every read of Store that names the removed
// storage id, or a slug, locator, path, key or inventory it had, finds nothing.
func (r removalRecord) wantGone(id extid.StorageID, had addressed) {
	r.t.Helper()
	ctx, named := r.ctx(), storage.NamedStorage{ID: id}
	_, err := r.store.GetResource(ctx, id)
	r.gone("GetResource", false, err)
	if id.Type == extid.Bucket {
		_, err = r.store.GetBucketByID(ctx, id.Payload)
		r.gone("GetBucketByID", false, err)
		_, err = r.store.GetBucketBySlug(ctx, had.slug)
		r.gone("GetBucketBySlug", false, err)
	} else {
		_, err = r.store.GetFilesystemByID(ctx, id.Payload)
		r.gone("GetFilesystemByID", false, err)
		_, err = r.store.GetFilesystemBySlug(ctx, had.slug)
		r.gone("GetFilesystemBySlug", false, err)
		_, err = r.store.GetFilesystemByLocator(ctx, had.locator)
		r.gone("GetFilesystemByLocator", false, err)
	}
	_, err = r.store.InventoryListingBinding(ctx, id)
	r.gone("InventoryListingBinding", false, err)
	_, err = r.store.InventoryAttachmentBinding(ctx, id)
	r.gone("InventoryAttachmentBinding", false, err)

	r.wantNoInventory(id)
	_, active, err := r.store.ActiveInventory(ctx, id)
	r.gone("ActiveInventory", !active, err)
	listed, _, err := r.store.ListInventoryRecords(ctx, storage.InventoryFilter{Storage: &id}, nil, 10)
	r.gone("ListInventoryRecords", len(listed) == 0, err)
	for _, inventory := range had.inventories {
		_, err := r.store.GetInventoryRecord(ctx, inventory.ID)
		wantIs(r.t, "GetInventoryRecord of the removed storage's "+format(inventory.ID), err, storage.ErrInventoryNotFound)
		_, err = r.store.UsableInventory(ctx, inventory.ID)
		r.gone("UsableInventory", false, err)
		_, err = r.store.ListingAttemptState(ctx, inventory.ID, 1)
		r.gone("ListingAttemptState", false, err)
		if inventory.Location != nil {
			_, found, err := r.store.FindExternalInventory(ctx, id, *inventory.Location, inventory.Result.ManifestSHA256)
			r.gone("FindExternalInventory", !found, err)
		}
	}
	for key := range had.commits {
		_, found, err := r.store.FindCommittedInventory(ctx, id, key)
		r.gone("FindCommittedInventory", !found, err)
	}

	registered, err := r.store.RegisteredPathsUnder(ctx, id, "")
	r.gone("RegisteredPathsUnder", len(registered) == 0, err)
	reported, err := r.store.ListUsageRegistrations(ctx, id, "")
	r.gone("ListUsageRegistrations", len(reported) == 0, err)
	set, err := r.store.ListTagsForPaths(ctx, id.Owner(), had.paths)
	r.gone("ListTagsForPaths", len(set) == 0, err)
	rows, err := r.store.ListRegistrationsForPaths(ctx, id, had.paths)
	r.gone("ListRegistrationsForPaths", len(rows) == 0, err)
	page, err := r.store.ListPaths(ctx, storage.PathList{Storage: id, IncludeAutomatic: true, Sort: storage.PathSortPath, Limit: 10})
	r.gone("ListPaths", len(page.Records)+len(page.Tags) == 0 && page.Total == 0, err)
	queried, err := r.store.QueryPaths(ctx, storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}}, Summary: true, Limit: 10})
	r.gone("QueryPaths", len(queried.Records)+len(queried.Tags)+len(queried.GroupMembers)+len(queried.InventoryInUse) == 0, err)
	rules, err := r.store.PatternRules(ctx, id)
	r.gone("PatternRules", len(rules) == 0, err)
	source, err := r.store.FiguresSource(ctx, id)
	r.gone("FiguresSource", len(source.Paths) == 0 && !source.Complete, err)

	for index, path := range had.paths {
		read := func(name string) string { return name + "(" + strconv.Quote(path) + ")" }
		_, err := r.store.GetRegisteredPath(ctx, id.Owner(), path)
		r.gone(read("GetRegisteredPath"), false, err)
		state, err := r.store.GetMetadataState(ctx, id.Owner(), path)
		r.gone(read("GetMetadataState"), state.Registration == nil && len(state.Tags) == 0, err)
		_, _, err = r.store.RegistrationPath(ctx, id, had.keys[index])
		r.gone(read("RegistrationPath"), false, err)
		above, err := r.store.NearestRegisteredAncestor(ctx, id.Owner(), path+"/below")
		r.gone(read("NearestRegisteredAncestor"), above == "", err)
		sources, err := r.store.RelinkSources(ctx, named, path)
		r.gone(read("RelinkSources"), len(sources) == 0, err)
		_, err = r.store.ClaimRegistrationObservation(ctx, id, path, 0, true)
		r.gone(read("ClaimRegistrationObservation"), false, err)
		status, err := r.store.ReadStatus(ctx, storage.StatusRequest{Place: &storage.StatusPlace{StorageID: id, Path: path}})
		r.gone(read("ReadStatus"), status.Nearest == nil && len(status.NearestTags) == 0 && status.StorageSlug == nil, err)

		stored, err := r.store.StoredFigures(ctx, id, path, true)
		r.gone(read("StoredFigures"), len(stored.Registrations)+len(stored.Own)+len(stored.Profiles) == 0, err)
		level, err := r.store.LevelFigures(ctx, id, path, had.paths)
		r.gone(read("LevelFigures"), len(level.Registrations) == 0 && level.Profile == nil, err)
		patterns, err := r.store.StoredPatterns(ctx, id, path)
		r.gone(read("StoredPatterns"), patterns.Summary == nil, err)
		_, _, _, held, err := r.store.HolderFigures(ctx, id, path+"below/")
		r.gone(read("HolderFigures"), !held, err)
	}
}

// wantNoInventory fails the test unless id has no inventory in use, by its
// handle or its record.
func (r removalRecord) wantNoInventory(id extid.StorageID) {
	r.t.Helper()
	_, handled, err := r.store.GetInventoryHandle(r.ctx(), id)
	r.gone("GetInventoryHandle", !handled, err)
	_, used, err := r.store.InventoryInUse(r.ctx(), id)
	r.gone("InventoryInUse", !used, err)
}

// testRemovalLeavesAccountAndMachine removes the only Bucket of a cloud
// account and the only Filesystem of a machine. Both stay as they were, but
// for the count of what belongs to them.
func testRemovalLeavesAccountAndMachine(t *testing.T, s *suite) {
	r := newRecord(t, s)
	account := r.cloudAccount(storage.CloudProviderGCP, "research")
	account.Description, account.Tags = new("the lab's"), tags("team", "ops")
	r.addCloudAccount(account)
	bucket := r.gcsBucket("lake", "lake")
	bucket.CloudAccount = &account.ID
	lake, home := r.addBucket(bucket), r.addFilesystem("file:///mnt/home", nil)
	accountBefore, err := r.store.GetCloudAccountByID(r.ctx(), account.ID)
	if err != nil || accountBefore.BucketCount != 1 {
		t.Fatalf("GetCloudAccountByID = (%s, %v), want 1 Bucket", format(accountBefore), err)
	}
	machineBefore, err := r.store.GetMachineByID(r.ctx(), host.ID)
	if err != nil || machineBefore.FilesystemCount != 1 {
		t.Fatalf("GetMachineByID = (%s, %v), want 1 Filesystem", format(machineBefore), err)
	}

	for _, id := range []extid.StorageID{lake, home} {
		if _, _, err := r.store.RemoveStorage(r.ctx(), storage.StorageRef{ID: &id}, "", allow); err != nil {
			t.Fatalf("RemoveStorage(%s) = %v", id, err)
		}
	}

	accountBefore.BucketCount, machineBefore.FilesystemCount = 0, 0
	accounts, err := r.store.ListCloudAccounts(r.ctx())
	if err != nil {
		t.Fatalf("ListCloudAccounts = %v", err)
	}
	wantSame(t, "ListCloudAccounts after the removals", accounts, []storage.CloudAccountRecord{accountBefore})
	machines, err := r.store.ListMachines(r.ctx())
	if err != nil {
		t.Fatalf("ListMachines = %v", err)
	}
	wantSame(t, "ListMachines after the removals", machines, []storage.MachineRecord{machineBefore})
}

// testRemovalOfNone removes storages the record does not hold, a Bucket, a
// Filesystem and a slug, and a Bucket removed before. Each is refused as not
// found, and the storage beside them stays.
func testRemovalOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	pool, lake := r.addBucket(r.gcsBucket("pool", "pool")), r.addBucket(r.gcsBucket("lake", "lake"))
	if _, _, err := r.store.RemoveStorage(r.ctx(), storage.StorageRef{ID: &lake}, "", allow); err != nil {
		t.Fatalf("RemoveStorage = %v", err)
	}
	held := r.everything()
	bucket, filesystem := storageID(extid.Bucket, extid.Payload{'b', 99}), storageID(extid.Filesystem, extid.Payload{'f', 99})
	for name, ref := range map[string]storage.StorageRef{
		"a Bucket": {ID: &bucket}, "a Filesystem": {ID: &filesystem}, "a slug": {Slug: "nowhere"},
		"the removed Bucket": {ID: &lake}, "the removed Bucket's slug": {Slug: "lake"},
	} {
		if _, _, err := r.store.RemoveStorage(r.ctx(), ref, "", allow); !notFound(err) {
			t.Errorf("RemoveStorage of %s the record does not hold = %v, want not found", name, err)
		}
	}
	if _, err := r.store.GetResource(r.ctx(), pool); err != nil {
		t.Errorf("GetResource of the storage beside them = %v", err)
	}
	wantHeld(t, "after the refusals", r.everything(), held)
}
