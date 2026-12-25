// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// inventoryVersionRules are the rules of publishing a new version of the
// inventory in use (storage.RefreshRepository.PublishInventoryVersion).
var inventoryVersionRules = []rule{
	{"Published", testVersionPublished, core},
	{"AncestorBetween", testVersionAncestorBetween, core},
	{"Carry", testVersionCarry, core},
	{"ReplacedHolder", testVersionReplacedHolder, core},
	{"AllocatedUnknown", testVersionAllocatedUnknown, core},
	{"Stale", testVersionStale, core},
	{"RegisteredSince", testVersionRegisteredSince, core},
	{"Arguments", testVersionArguments, core},
	{"ManifestDigest", testVersionManifestDigest, core},
}

// versionRecord is a storage, lake, with an external inventory in use at
// first: a Bucket with runs/ and runs/a/ registered (newVersionRecord), or
// one a test gives with its paths (versionRecordOf).
type versionRecord struct {
	*record
	lake  extid.StorageID
	first storage.InventoryVersion
}

func newVersionRecord(t *testing.T, s *suite) versionRecord {
	t.Helper()
	r := newRecord(t, s)
	return versionRecordOf(r, r.addBucket(r.gcsBucket("lake", "lake")), "runs/", "runs/a/")
}

// versionRecordOf is the versionRecord of lake, a storage of r, with paths
// registered.
func versionRecordOf(r *record, lake extid.StorageID, paths ...string) versionRecord {
	r.t.Helper()
	v := versionRecord{record: r, lake: lake}
	for _, path := range paths {
		r.register(v.lake, path, storage.RegisterPathInput{}, at(1))
	}
	listed, _ := r.external(v.lake, "gs://inventories/lake", 1, 2)
	r.use(v.lake, listed, 3)
	v.first = storage.InventoryVersion{InventoryID: listed.ID, ManifestSHA256: manifest(1)}
	return v
}

// update publishes digest over expected: a refresh of runs/, ended at
// minutes, that found files objects of 10 bytes each, one of them in
// runs/a/. The new version lists 5 objects more, beside runs/.
func (v versionRecord) update(expected storage.InventoryVersion, digest string, files int64, minutes int) storage.InventoryVersionUpdate {
	return storage.InventoryVersionUpdate{
		Expected:       expected,
		ManifestSHA256: digest,
		PublishedAt:    at(minutes + 1),
		Totals:         storage.InventoryTotals{ObjectCount: new(files + 5), TotalBytes: new(10 * (files + 5))},
		Coverage:       storage.InventoryCoverageTruncated,
		Read: storage.PathRead{
			StorageID: v.lake,
			Path:      "runs/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(minutes),
			EndedAt:   at(minutes),
			Captured:  map[string]bool{"runs/": true, "runs/a/": true},
			Found: map[string]storage.ObservationRecord{
				"runs/":   subtree(observation.KindPrefix, minutes, files, 10*files, nil, 1),
				"runs/a/": subtree(observation.KindPrefix, minutes, 1, 10, nil, 1),
			},
		},
		Ancestors: []storage.AncestorObservation{{Path: "", Record: subtree(observation.KindPrefix, minutes, files+5, 10*(files+5), nil, 1)}},
	}
}

// below is update of path, a folder in runs/, in place of runs/. The read
// found one object there. runs/, now above the path read, is prepared as
// holding files objects.
func (v versionRecord) below(path string, expected storage.InventoryVersion, digest string, files int64, minutes int) storage.InventoryVersionUpdate {
	update := v.update(expected, digest, files, minutes)
	update.Ancestors = append(update.Ancestors, storage.AncestorObservation{Path: "runs/", Record: update.Read.Found["runs/"]})
	update.Read.Path = path
	update.Read.Captured = map[string]bool{path: true}
	update.Read.Found = map[string]storage.ObservationRecord{path: subtree(observation.KindPrefix, minutes, 1, 10, nil, 1)}
	return update
}

// belowUnregistered is below of runs/b/, which is not registered.
func (v versionRecord) belowUnregistered(expected storage.InventoryVersion, digest string, files int64, minutes int) storage.InventoryVersionUpdate {
	update := v.below("runs/b/", expected, digest, files, minutes)
	update.Read.UnregisteredTarget, update.Read.KeepUncaptured = true, true
	update.Read.Captured = map[string]bool{}
	return update
}

// fromInventory is record as read from the inventory at version: what a
// version publishes for a path above the path read.
func fromInventory(record storage.ObservationRecord, version storage.InventoryVersion) storage.ObservationRecord {
	record.Source, record.InventoryID, record.Run = storage.ObservationSourceInventory, &version.InventoryID, version.ManifestSHA256
	return record
}

// inUse reads lake's inventory in use.
func (v versionRecord) inUse() storage.InventoryInUse {
	v.t.Helper()
	inUse, found, err := v.store.InventoryInUse(v.ctx(), v.lake)
	if err != nil || !found {
		v.t.Fatalf("InventoryInUse = (%t, %v), want one", found, err)
	}
	return inUse
}

// wantInventory fails the test unless version's inventory reads its
// manifest, coverage and files objects of 10 bytes each, in use or not.
func (v versionRecord) wantInventory(version storage.InventoryVersion, inUse bool, coverage storage.InventoryCoverage, files int64) {
	v.t.Helper()
	inventory := v.readInventory(version.InventoryID)
	if result := inventory.Result; result == nil || inventory.InUse != inUse || result.ManifestSHA256 != version.ManifestSHA256 || result.Coverage != coverage ||
		!same(result.FileCount, new(files)) || !same(result.SizeBytes, new(10*files)) {
		v.t.Errorf("GetInventoryRecord = %s, want it in use %t at manifest digest %s, %s, of %d objects of 10 bytes", format(inventory), inUse, version.ManifestSHA256, coverage, files)
	}
}

// wantVersion fails the test unless lake has version in use, published at
// minutes, as its handle reads it, and as its inventory does (wantInventory).
func (v versionRecord) wantVersion(version storage.InventoryVersion, coverage storage.InventoryCoverage, files int64, minutes int) {
	v.t.Helper()
	if inUse := v.inUse(); inUse.ID != version.InventoryID {
		v.t.Errorf("InventoryInUse = %s, want inventory %s", format(inUse), format(version.InventoryID))
	}
	handle, found, err := v.store.GetInventoryHandle(v.ctx(), v.lake)
	if err != nil || !found || !same(handle.InventoryID, &version.InventoryID) || handle.ManifestSHA256 != version.ManifestSHA256 ||
		!handle.PublishedAt.Equal(at(minutes)) || handle.Coverage != coverage {
		v.t.Errorf("GetInventoryHandle = (%s, %t, %v), want the inventory at manifest digest %s, %s, published at %v", format(handle), found, err, version.ManifestSHA256, coverage, at(minutes))
	}
	v.wantInventory(version, true, coverage, files)
}

// wantUsed fails the test unless lake has version in use as use put it there
// at minutes: the root is read from it, and runs/ and runs/a/ are unobserved.
func (v versionRecord) wantUsed(version storage.InventoryVersion, minutes int) {
	v.t.Helper()
	v.wantVersion(version, storage.InventoryCoverageFull, 3, minutes)
	root := fromInventory(subtree(observation.KindPrefix, minutes, 1, 10, nil, 0), version)
	v.wantObservations(map[string]*storage.ObservationRecord{"": &root, "runs/": nil, "runs/a/": nil})
}

// wantObservations fails the test unless each path of want has its
// observation in lake, nil for none.
func (v versionRecord) wantObservations(want map[string]*storage.ObservationRecord) {
	v.t.Helper()
	for path, seen := range want {
		wantSame(v.t, "observation of "+strconv.Quote(path), v.observation(v.lake, path), seen)
	}
}

// wantRefused publishes update, whose Expected is first, and fails the test
// unless it is refused, as no change of version. The record then holds first
// in use as newVersionRecord put it, and nothing is written. It returns the
// refusal.
func (v versionRecord) wantRefused(update storage.InventoryVersionUpdate) error {
	v.t.Helper()
	held := v.everything()
	_, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update)
	if err == nil || errors.Is(err, storage.ErrInventoryVersionChanged) {
		v.t.Errorf("PublishInventoryVersion = %v, want a refusal other than a changed version; the inventory reads manifest digest %s",
			err, storage.ManifestDigest(v.readInventory(v.first.InventoryID).Result.ManifestSHA256))
	}
	v.wantUsed(v.first, 3)
	wantHeld(v.t, "after the refusal", v.everything(), held)
	return err
}

// testVersionPublished publishes a version over the one in use, then
// another over that. Each reads back as the current version: its manifest,
// coverage and totals on the inventory, and its manifest and publication
// time on the handle. The paths read are live observations written into
// the version, and the root's is read from the inventory at it.
func testVersionPublished(t *testing.T, s *suite) {
	v := newVersionRecord(t, s)
	expected := v.first
	for _, version := range []struct {
		n       int
		files   int64
		minutes int
	}{{2, 3, 10}, {3, 7, 20}} {
		update := v.update(expected, manifest(version.n), version.files, version.minutes)
		result, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update)
		if err != nil {
			t.Fatalf("PublishInventoryVersion of manifest %d = %v", version.n, err)
		}
		if result.Source != storage.EntrySourceLive || result.UpdatedCount != 2 || result.UnchangedCount != 0 || !result.ObservedAt.Equal(at(version.minutes)) {
			t.Errorf("PublishInventoryVersion of manifest %d = %s, want runs/ and runs/a/ updated by a live read at %v", version.n, format(result), at(version.minutes))
		}

		published := storage.InventoryVersion{InventoryID: v.first.InventoryID, ManifestSHA256: manifest(version.n)}
		v.wantVersion(published, storage.InventoryCoverageTruncated, version.files+5, version.minutes+1)

		for path, seen := range update.Read.Found {
			seen.WrittenInto = &published
			wantSame(t, path+" after the version", v.observation(v.lake, path), &seen)
		}
		root := fromInventory(update.Ancestors[0].Record, published)
		wantSame(t, "the root after the version", v.observation(v.lake, ""), &root)
		expected = published
	}

	// Rule 2: a new version of the inventory replaces observations naming that
	// same inventory even when dated later (under and above the refreshed path),
	// whereas a later plain live observation (inventory_id nil) stays superseded.
	r := v.record
	r.observe(v.lake, "runs/a/", subtree(observation.KindPrefix, 25, 9, 90, nil, 1)) // plain live at 25
	update := v.update(expected, manifest(4), 11, 15)                                // dated 15 < 20 (root/runs/) and < 25 (runs/a/)
	result, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update)
	if err != nil {
		t.Fatalf("PublishInventoryVersion rule 2 = %v", err)
	}
	if result.UpdatedCount != 1 || result.UnchangedCount != 1 || len(result.Unchanged) != 1 || result.Unchanged[0] != (storage.UnchangedPath{Path: "runs/a/", Reason: storage.UnchangedSuperseded}) {
		t.Errorf("rule 2 result = %s, want runs/ updated and runs/a/ superseded", format(result))
	}
	published := storage.InventoryVersion{InventoryID: v.first.InventoryID, ManifestSHA256: manifest(4)}
	wantRuns := update.Read.Found["runs/"]
	wantRuns.WrittenInto = &published
	wantSame(t, "runs/ replaced by rule 2", v.observation(v.lake, "runs/"), &wantRuns)
	wantRoot := fromInventory(update.Ancestors[0].Record, published)
	wantSame(t, "root replaced by rule 2", v.observation(v.lake, ""), &wantRoot)
}

// testVersionAncestorBetween publishes a read of a folder in runs/,
// registered or not. runs/, between that folder and the root, is then read
// from the inventory at the new manifest, observed when the read ended, as
// the root is.
func testVersionAncestorBetween(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		update func(v versionRecord) storage.InventoryVersionUpdate
	}{
		{"Registered", func(v versionRecord) storage.InventoryVersionUpdate {
			return v.below("runs/a/", v.first, manifest(2), 3, 10)
		}},
		{"NotRegistered", func(v versionRecord) storage.InventoryVersionUpdate {
			return v.belowUnregistered(v.first, manifest(2), 3, 10)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := newVersionRecord(t, s)
			update := test.update(v)
			if _, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update); err != nil {
				t.Fatalf("PublishInventoryVersion = %v", err)
			}
			published := storage.InventoryVersion{InventoryID: v.first.InventoryID, ManifestSHA256: manifest(2)}
			for _, ancestor := range update.Ancestors {
				want := fromInventory(ancestor.Record, published)
				wantSame(t, "observation of "+strconv.Quote(ancestor.Path), v.observation(v.lake, ancestor.Path), &want)
			}
		})
	}
}

// testVersionCarry publishes a read of runs/ while other/, registered
// outside it, holds a figure of the version replaced: one read from the
// inventory (Listed), or a live one written into it (Live). Both are
// figures of that version (storage.ObservationRecord.FromVersion).
//
// Where the version keeps the others (KeepsOthers), the figure is carried:
// it names the new version as it named the old, and is otherwise unchanged.
// Its time is when the read that produced it ended
// (Observation.observed_at in the HTTP contract), which a carry is not.
// Where the version does not (NotKept), the figure keeps naming the old.
func testVersionCarry(t *testing.T, s *suite) {
	writtenInto := func(record storage.ObservationRecord, version storage.InventoryVersion) storage.ObservationRecord {
		record.WrittenInto = &version
		return record
	}
	for _, test := range []struct {
		name  string
		named func(storage.ObservationRecord, storage.InventoryVersion) storage.ObservationRecord
		keeps bool
	}{
		{"Listed", fromInventory, true},
		{"Live", writtenInto, true},
		{"NotKeptListed", fromInventory, false},
		{"NotKeptLive", writtenInto, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := newVersionRecord(t, s)
			v.register(v.lake, "other/", storage.RegisterPathInput{}, at(1))
			figure := subtree(observation.KindPrefix, 5, 5, 50, nil, 1)
			v.observe(v.lake, "other/", test.named(figure, v.first))

			update := v.update(v.first, manifest(2), 3, 10)
			update.KeepsOthers = test.keeps
			if _, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update); err != nil {
				t.Fatalf("PublishInventoryVersion = %v", err)
			}

			version := v.first
			if test.keeps {
				version.ManifestSHA256 = manifest(2)
			}
			want := test.named(figure, version)
			wantSame(t, "observation of other/", v.observation(v.lake, "other/"), &want)
		})
	}
}

// testVersionReplacedHolder publishes a read of runs/a, a folder that is
// now a file, in a version that replaced the keys of runs, the folder
// holding it (storage.InventoryVersionUpdate.ReplacedHolder). The version
// reads other paths as before (KeepsOthers).
//
// runs/a takes the live read, and runs and the root are read from the
// inventory at the new manifest. other, outside runs, is carried: its
// observation names the new version and is otherwise unchanged. A carried
// observation keeps its time (Observation.observed_at in the HTTP contract).
// What runs/b, beside the path read in runs, then holds is not decided, and
// only that it is not in the answer is held.
func testVersionReplacedHolder(t *testing.T, s *suite) {
	r := newRecord(t, s)
	v := versionRecordOf(r, r.addFilesystem("file:///mnt/a", nil), "runs", "runs/a", "runs/b", "other")
	folder := func(minutes int, files int64) storage.ObservationRecord {
		return subtree(observation.KindDirectory, minutes, files, 10*files, nil, 1)
	}
	beside := fromInventory(folder(3, 2), v.first)
	outside := fromInventory(folder(3, 5), v.first)
	v.observe(v.lake, "runs/b", beside)
	v.observe(v.lake, "other", outside)

	file := entry(observation.KindFile, 10, 10, nil, 1)
	update := v.update(v.first, manifest(2), 3, 10)
	update.ReplacedHolder, update.KeepsOthers = true, true
	update.Read.Path = "runs/a"
	update.Read.Captured = map[string]bool{"runs/a": true}
	update.Read.Found = map[string]storage.ObservationRecord{"runs/a": file}
	update.Ancestors = []storage.AncestorObservation{{Path: "", Record: folder(10, 8)}, {Path: "runs", Record: folder(10, 3)}}
	result, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, update)
	if err != nil {
		t.Fatalf("PublishInventoryVersion = %v", err)
	}
	if result.UpdatedCount != 1 || result.UnchangedCount != 0 || len(result.Unchanged) != 0 {
		t.Errorf("PublishInventoryVersion = %s, want runs/a updated and no other path counted", format(result))
	}

	published := storage.InventoryVersion{InventoryID: v.first.InventoryID, ManifestSHA256: manifest(2)}
	file.WrittenInto = &published
	for _, want := range []struct {
		path string
		seen storage.ObservationRecord
	}{
		{"", fromInventory(folder(10, 8), published)},
		{"runs", fromInventory(folder(10, 3), published)},
		{"runs/a", file},
		{"other", fromInventory(outside, published)},
	} {
		wantSame(t, "observation of "+strconv.Quote(want.path), v.observation(v.lake, want.path), &want.seen)
	}
}

// testVersionAllocatedUnknown publishes a version of a Filesystem's
// inventory that knows the space on disk, then one that does not: the
// inventory reads the first's, then none (storage.InventoryTotals).
func testVersionAllocatedUnknown(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", nil)
	r.register(disk, "runs", storage.RegisterPathInput{}, at(1))
	listed, _ := r.external(disk, "gs://inventories/disk", 1, 2)
	r.use(disk, listed, 3)

	for _, version := range []struct {
		n          int
		allocated  *int64
		unmeasured int64
	}{{2, new(int64(4096)), 0}, {3, nil, 1}} {
		minutes := 10 * version.n
		folder := subtree(observation.KindDirectory, minutes, 1, 10, version.allocated, 1)
		folder.Stats.UnmeasuredEntries = version.unmeasured
		_, err := r.store.PublishInventoryVersion(r.ctx(), disk, storage.InventoryVersionUpdate{
			Expected:       storage.InventoryVersion{InventoryID: listed.ID, ManifestSHA256: manifest(version.n - 1)},
			ManifestSHA256: manifest(version.n),
			PublishedAt:    at(minutes + 1),
			Totals: storage.InventoryTotals{
				ObjectCount: new(int64(1)), TotalBytes: new(int64(10)), AllocatedBytes: version.allocated,
				LeftOut: storage.LeftOut{UnmeasuredEntries: version.unmeasured},
			},
			Coverage: storage.InventoryCoverageFull,
			Read: storage.PathRead{
				StorageID: disk,
				Path:      "runs",
				Source:    storage.ObservationSourceLive,
				BeganAt:   at(minutes),
				EndedAt:   at(minutes),
				Captured:  map[string]bool{"runs": true},
				Found:     map[string]storage.ObservationRecord{"runs": folder},
			},
			Ancestors: []storage.AncestorObservation{{Path: "", Record: folder}},
		})
		if err != nil {
			t.Fatalf("PublishInventoryVersion of manifest %d = %v", version.n, err)
		}
		inventory, err := r.store.GetInventoryRecord(r.ctx(), listed.ID)
		if err != nil || inventory.Result == nil {
			t.Fatalf("GetInventoryRecord = (%s, %v), want a completed inventory", format(inventory), err)
		}
		wantSame(t, "allocated bytes at manifest "+strconv.Itoa(version.n), inventory.Result.AllocatedBytes, version.allocated)
	}
}

// testVersionStale publishes against a version no longer in use: another
// manifest of the inventory is, or another inventory. The read is of a
// registered folder, or of one that is not. Each is
// storage.ErrInventoryVersionChanged and writes nothing: the version in use
// stays, with its manifest, totals and observations.
func testVersionStale(t *testing.T, s *suite) {
	// second publishes manifest 2, of 3 objects in runs/ and 5 beside it.
	second := func(v versionRecord) func() {
		if _, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, v.update(v.first, manifest(2), 3, 10)); err != nil {
			v.t.Fatalf("PublishInventoryVersion of manifest 2 = %v", err)
		}
		return func() {
			v.t.Helper()
			current := storage.InventoryVersion{InventoryID: v.first.InventoryID, ManifestSHA256: manifest(2)}
			v.wantVersion(current, storage.InventoryCoverageTruncated, 8, 11)
			root := fromInventory(subtree(observation.KindPrefix, 10, 8, 80, nil, 1), current)
			runs, a := subtree(observation.KindPrefix, 10, 3, 30, nil, 1), subtree(observation.KindPrefix, 10, 1, 10, nil, 1)
			runs.WrittenInto, a.WrittenInto = &current, &current
			v.wantObservations(map[string]*storage.ObservationRecord{"": &root, "runs/": &runs, "runs/a/": &a})
		}
	}
	folder := func(v versionRecord) storage.InventoryVersionUpdate {
		return v.update(v.first, manifest(3), 7, 20)
	}
	for _, test := range []struct {
		name string
		// change changes the version in use, and returns a check that the
		// record holds what the change left.
		change func(v versionRecord) (wantCurrent func())
		update func(v versionRecord) storage.InventoryVersionUpdate
	}{
		{"OtherManifest", second, folder},
		{"FolderNotRegistered", second, func(v versionRecord) storage.InventoryVersionUpdate {
			return v.belowUnregistered(v.first, manifest(3), 7, 20)
		}},
		{"OtherInventory", func(v versionRecord) func() {
			other, _ := v.external(v.lake, "gs://inventories/lake", 2, 4)
			v.use(v.lake, other, 5)
			return func() {
				v.t.Helper()
				v.wantUsed(storage.InventoryVersion{InventoryID: other.ID, ManifestSHA256: manifest(2)}, 5)
				v.wantInventory(v.first, false, storage.InventoryCoverageFull, 3)
			}
		}, folder},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := newVersionRecord(t, s)
			wantCurrent := test.change(v)
			held := v.everything()
			_, err := v.store.PublishInventoryVersion(v.ctx(), v.lake, test.update(v))
			wantIs(t, "PublishInventoryVersion against the first version", err, storage.ErrInventoryVersionChanged)
			wantCurrent()
			wantHeld(t, "after the refusal", v.everything(), held)
		})
	}
}

// testVersionRegisteredSince publishes a read of runs/b/, registered by hand
// since the read. It is refused as storage.PathRead.Settle refuses it, whatever
// its KeepUncaptured says, and writes nothing.
func testVersionRegisteredSince(t *testing.T, s *suite) {
	v := newVersionRecord(t, s)
	update := v.belowUnregistered(v.first, manifest(2), 3, 10)
	v.register(v.lake, "runs/b/", storage.RegisterPathInput{}, at(11))

	// The refusal has no exported name, so Settle gives it.
	_, refusal := update.VersionRead().Settle([]storage.RegisteredPathState{{Path: "runs/b/", RegisteredAt: at(11)}})
	if refusal == nil {
		t.Fatal("PathRead.Settle of a folder registered since = nil, want a refusal")
	}
	wantIs(t, "PublishInventoryVersion of a folder registered since", v.wantRefused(update), refusal)
}

// testVersionArguments publishes updates that do not state a version of
// the storage, which storage.InventoryVersionUpdate.Check refuses: each
// is refused and writes nothing. NoCoverage does not show that a store
// calls Check: a store's own schema may refuse it.
func testVersionArguments(t *testing.T, s *suite) {
	for _, test := range []struct {
		name  string
		spoil func(v versionRecord, update *storage.InventoryVersionUpdate)
	}{
		{"ReadOfOtherStorage", func(v versionRecord, update *storage.InventoryVersionUpdate) {
			update.Read.StorageID = v.addBucket(v.gcsBucket("pool", "pool"))
		}},
		{"NoPublicationTime", func(_ versionRecord, update *storage.InventoryVersionUpdate) { update.PublishedAt = time.Time{} }},
		{"NoCoverage", func(_ versionRecord, update *storage.InventoryVersionUpdate) { update.Coverage = "" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := newVersionRecord(t, s)
			update := v.update(v.first, manifest(2), 3, 10)
			test.spoil(v, &update)
			v.wantRefused(update)
		})
	}
}

// testVersionManifestDigest publishes versions whose manifest is 64 characters
// and not lowercase hexadecimal. Each is refused and writes nothing.
func testVersionManifestDigest(t *testing.T, s *suite) {
	for _, test := range []struct{ name, digest string }{
		{"Uppercase", strings.Repeat("AB", 32)},
		{"NotHexadecimal", strings.Repeat("xy", 32)},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := newVersionRecord(t, s)
			v.wantRefused(v.update(v.first, test.digest, 3, 10))
		})
	}
}
