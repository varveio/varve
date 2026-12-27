// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"fmt"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// observationRules are the rules of a registered path's observation:
// claiming and publishing one by its registration, settling a refresh
// against the registered paths it serves, and the fences of both
// (storage.RefreshRepository).
var observationRules = []rule{
	{"Claim", testObservationClaim, core},
	{"RoundTrip", testObservationRoundTrip, core},
	{"ObservedFromRoundTrip", testObservationObservedFromRoundTrip, core},
	{"PublishFences", testObservationPublishFences, core},
	{"HandleFence", testObservationHandleFence, core},
	{"PassedOver", testObservationPassedOver, core},
	{"RegistrationWindowSettlement", testRegistrationWindowSettlement, core},
	{"RegisteredPathsUnder", testRegisteredPathsUnder, core},
	{"PathRefresh", testPathRefresh, core},
	{"OverlappingRefreshes", testOverlappingPathRefreshes, core},
	{"PathRefreshRefused", testPathRefreshRefused, core},
	{"KindRefused", testObservationKindRefused, core},
	{"TimeOutOfRange", testObservationTimeOutOfRange, core},
}

// testObservationClaim claims registrations
// (ClaimRegistrationObservation): a nonzero key is checked first, and a
// path registered under another key since, or under none, is
// storage.ErrRegistrationGone, whether the other one is unobserved or has
// an observation and replace is set; then an observed path is
// storage.ErrAlreadyObserved unless replace is set, and with a zero key a
// path not registered is storage.ErrPathRecordNotFound. A claim answers
// the key of the registration it found, and no inventory attached where
// none is.
func testObservationClaim(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	fresh := r.register(id, "fresh", storage.RegisterPathInput{}, at(1)).RegistrationKey
	seen := r.register(id, "seen", storage.RegisterPathInput{}, at(1)).RegistrationKey
	r.observe(id, "seen", observed(observation.KindSymlink, 2))
	gone := r.register(id, "gone", storage.RegisterPathInput{}, at(1)).RegistrationKey
	r.unregister(id, "gone")
	replaced := r.register(id, "again", storage.RegisterPathInput{}, at(1)).RegistrationKey
	r.unregister(id, "again")
	again := r.register(id, "again", storage.RegisterPathInput{}, at(1)).RegistrationKey
	r.observe(id, "again", observed(observation.KindSymlink, 2))
	redone := r.register(id, "redo", storage.RegisterPathInput{}, at(1)).RegistrationKey
	r.unregister(id, "redo")
	r.register(id, "redo", storage.RegisterPathInput{}, at(1))

	for _, test := range []struct {
		path    string
		key     storage.RegistrationKey
		replace bool
		want    error
		// wantKey is the key of the registration the claim finds.
		wantKey storage.RegistrationKey
	}{
		{"fresh", 0, false, nil, fresh},
		{"fresh", fresh, false, nil, fresh},
		{"absent", 0, false, storage.ErrPathRecordNotFound, 0},
		{"gone", gone, false, storage.ErrRegistrationGone, 0},
		{"again", replaced, false, storage.ErrRegistrationGone, 0},
		{"again", replaced, true, storage.ErrRegistrationGone, 0},
		{"redo", redone, false, storage.ErrRegistrationGone, 0},
		{"again", again, true, nil, again},
		{"seen", 0, false, storage.ErrAlreadyObserved, 0},
		{"seen", seen, false, storage.ErrAlreadyObserved, 0},
		{"seen", 0, true, nil, seen},
	} {
		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), id, test.path, test.key, test.replace)
		what := fmt.Sprintf("ClaimRegistrationObservation(%q, key %d, replace %t)", test.path, test.key, test.replace)
		if test.want != nil {
			wantIs(t, what, err, test.want)
			continue
		}
		if err != nil || claim.RegistrationKey != test.wantKey || claim.Attached {
			t.Errorf("%s = (%s, %v), want key %d and no inventory attached", what, format(claim), err, test.wantKey)
		}
	}
}

// testObservationRoundTrip publishes an observation of each kind a
// Filesystem's or a Bucket's path can have, every member set somewhere and
// a figure past 2^53, and reads each back as it was published through
// GetRegisteredPath, and once through QueryPaths and once through
// ListPaths. The path's update time stays where it was: a refresh does
// not move it (Path.updated_at in the HTTP contract).
func testObservationRoundTrip(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", nil)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	inventory, _ := r.external(lake, "gs://inventories/lake", 1, 0)

	truncated := subtree(observation.KindDirectory, 2, 3, 300, new(int64(8192)), 1)
	truncated.Coverage = observation.CoverageTruncated
	truncated.UnreadEntriesOnly = new(int64(7))
	truncated.PermissionDeniedCount, truncated.NestedMountCount, truncated.SymlinkCount, truncated.BudgetCount, truncated.IOErrorCount = 1, 2, 3, 4, 5
	truncated.Stats.LeftOut = storage.LeftOut{UnsizedFiles: 1, UnmeasuredEntries: 2}
	unmodified := entry(observation.KindFile, 3, 70, new(int64(4096)), 0)
	unmodified.Exact.ModifiedAt = nil
	both := subtree(observation.KindObjectAndPrefix, 4, 2, 50, nil, 7)
	both.Exact = entry(observation.KindObject, 4, 5, nil, 1).Exact
	listed := subtree(observation.KindPrefix, 5, 6, 1<<53+1, nil, 3)
	listed.Source, listed.InventoryID, listed.Run = storage.ObservationSourceInventory, &inventory.ID, manifest(1)
	written := entry(observation.KindObject, 6, 900, nil, 4)
	written.WrittenInto = &storage.InventoryVersion{InventoryID: inventory.ID, ManifestSHA256: manifest(1)}

	want := map[string]storage.ObservationRecord{}
	for _, test := range []struct {
		id   extid.StorageID
		path string
		seen storage.ObservationRecord
	}{
		{disk, "dir", truncated},
		{disk, "file", unmodified},
		{disk, "link", observed(observation.KindSymlink, 2)},
		{disk, "other", observed(observation.KindOther, 2)},
		{disk, "gone", observed(observation.KindAbsent, 2)},
		{lake, "both/", both},
		{lake, "listed/", listed},
		{lake, "object", written},
		{lake, "gone/", observed(observation.KindAbsent, 2)},
	} {
		r.register(test.id, test.path, storage.RegisterPathInput{}, at(1))
		r.observe(test.id, test.path, test.seen)
		want[test.id.String()+" "+test.path] = test.seen
		got, err := r.store.GetRegisteredPath(r.ctx(), test.id.Owner(), test.path)
		if err != nil || !got.UpdatedAt.Equal(at(1)) {
			t.Errorf("GetRegisteredPath(%q) = (%s, %v), want updated at %v", test.path, format(got), err, at(1))
		}
		wantSame(t, "GetRegisteredPath("+test.path+") observation", got.Observation, &test.seen)
	}

	result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Limit: 100})
	if err != nil {
		t.Fatalf("QueryPaths = %v", err)
	}
	var pages []storage.PathRecord
	for _, id := range []extid.StorageID{disk, lake} {
		page, err := r.store.ListPaths(r.ctx(), storage.PathList{Storage: id, Limit: 100})
		if err != nil {
			t.Fatalf("ListPaths = %v", err)
		}
		pages = append(pages, page.Records...)
	}
	for what, records := range map[string][]storage.PathRecord{"QueryPaths": result.Records, "ListPaths": pages} {
		got := map[string]storage.ObservationRecord{}
		for _, record := range records {
			id, _ := record.StorageID.Storage()
			if record.Observation != nil {
				got[id.String()+" "+record.Path] = *record.Observation
			}
		}
		wantSame(t, what+" observations", got, want)
	}
}

// testObservationPublishFences publishes against claims the record has
// moved past (PublishRegistrationObservation): a first observation needs
// the row still unobserved, so the later of two claims of it writes
// nothing; a replacing one needs the claim's generation, which a refresh
// and a replacement each move, so a claim from before either writes
// nothing; and a registration unregistered since its claim, or
// unregistered and registered again in the same microsecond, is
// storage.ErrRegistrationGone and reports that it wrote nothing, its
// replacement left unobserved. A replacement that ended before the
// observation it would replace writes nothing and reports so: the path
// keeps the later one (Storage in the HTTP contract, outcome skipped).
//
// That a refresh (PublishPathRefresh) moves the generation is current
// behavior, not stated in the contract; a caller relies on it, so that a
// registration's read claimed before a refresh never overwrites it.
func testObservationPublishFences(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "runs", storage.RegisterPathInput{}, at(1))
	claim := func(path string, replace bool) storage.FirstObservationClaim {
		t.Helper()
		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), id, path, 0, replace)
		if err != nil {
			t.Fatalf("ClaimRegistrationObservation(%q) = %v", path, err)
		}
		return claim
	}
	publish := func(what, path string, claim storage.FirstObservationClaim, seen storage.ObservationRecord, replace, want bool) {
		t.Helper()
		if published, err := r.store.PublishRegistrationObservation(r.ctx(), id, path, claim, seen, replace); err != nil || published != want {
			t.Errorf("%s: PublishRegistrationObservation = (%t, %v), want %t", what, published, err, want)
		}
	}
	first, second := observed(observation.KindSymlink, 2), observed(observation.KindOther, 3)

	early, late := claim("runs", false), claim("runs", false)
	publish("the first of two claims", "runs", early, first, false, true)
	publish("the second of two claims", "runs", late, second, false, false)
	wantSame(t, "observation after two first claims", r.observation(id, "runs"), &first)

	stale := claim("runs", true)
	refreshed, err := r.store.PublishPathRefresh(r.ctx(), id, storage.PathRead{
		StorageID: id,
		Path:      "runs",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(4),
		EndedAt:   at(5),
		Captured:  map[string]bool{"runs": true},
		Found:     map[string]storage.ObservationRecord{"runs": unstamped(observed(observation.KindOther, 0))},
	})
	if err != nil || refreshed.UpdatedCount != 1 {
		t.Fatalf("PublishPathRefresh = (%s, %v), want runs updated", format(refreshed), err)
	}
	newer := observed(observation.KindSymlink, 6)
	publish("a claim from before a refresh", "runs", stale, newer, true, false)
	wantSame(t, "observation after the refresh", r.observation(id, "runs"), new(inWindow(observed(observation.KindOther, 5), 4, 5)))
	current := claim("runs", true)
	publish("a replacement older than the observation", "runs", current, observed(observation.KindSymlink, 4), true, false)
	publish("a claim after the refresh", "runs", current, newer, true, true)
	publish("the same claim again", "runs", current, observed(observation.KindOther, 7), true, false)
	wantSame(t, "observation after the replacements", r.observation(id, "runs"), &newer)

	r.register(id, "gone", storage.RegisterPathInput{}, at(1))
	gone := claim("gone", false)
	r.unregister(id, "gone")
	held := r.everything()
	published, err := r.store.PublishRegistrationObservation(r.ctx(), id, "gone", gone, first, false)
	wantIs(t, "PublishRegistrationObservation of an unregistered path", err, storage.ErrRegistrationGone)
	if published {
		t.Errorf("PublishRegistrationObservation of an unregistered path reports that it wrote")
	}
	wantHeld(t, "after the refusal", r.everything(), held)

	r.register(id, "again", storage.RegisterPathInput{}, at(1))
	replaced := claim("again", false)
	r.unregister(id, "again")
	r.register(id, "again", storage.RegisterPathInput{}, at(1))
	held = r.everything()
	published, err = r.store.PublishRegistrationObservation(r.ctx(), id, "again", replaced, first, false)
	wantIs(t, "PublishRegistrationObservation of a replaced registration", err, storage.ErrRegistrationGone)
	if published {
		t.Errorf("PublishRegistrationObservation of a replaced registration reports that it wrote")
	}
	if seen := r.observation(id, "again"); seen != nil {
		t.Errorf("the replacement's observation = %s, want none", format(seen))
	}
	wantHeld(t, "after the refusal", r.everything(), held)
}

// testObservationHandleFence claims a Bucket's path before and after
// inventories are put in use: a claim answers the inventory attached when
// it was made, as GetInventoryHandle and InventoryInUse read it, and a
// publication against a claim made with none attached, or with another
// inventory attached, is storage.ErrInventoryHandleChanged and writes
// nothing; one against the inventory attached now writes.
func testObservationHandleFence(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(lake, "runs/", storage.RegisterPathInput{}, at(1))
	claim := func() storage.FirstObservationClaim {
		t.Helper()
		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), lake, "runs/", 0, false)
		if err != nil {
			t.Fatalf("ClaimRegistrationObservation = %v", err)
		}
		return claim
	}
	seen := subtree(observation.KindPrefix, 5, 1, 10, nil, 1)

	none := claim()
	first, _ := r.external(lake, "gs://inventories/lake", 1, 0)
	r.use(lake, first, 2)
	held := r.everything()
	_, err := r.store.PublishRegistrationObservation(r.ctx(), lake, "runs/", none, seen, false)
	wantIs(t, "a publication claimed with no inventory attached", err, storage.ErrInventoryHandleChanged)
	wantHeld(t, "after the refusal", r.everything(), held)

	attached := claim()
	if !attached.Attached || !same(attached.Handle.InventoryID, &first.ID) || attached.Handle.ManifestSHA256 != manifest(1) {
		t.Errorf("claim = %s, want the first inventory attached at manifest 1", format(attached))
	}
	second, _ := r.external(lake, "gs://inventories/lake", 2, 3)
	r.use(lake, second, 4)
	held = r.everything()
	_, err = r.store.PublishRegistrationObservation(r.ctx(), lake, "runs/", attached, seen, false)
	wantIs(t, "a publication claimed with another inventory attached", err, storage.ErrInventoryHandleChanged)
	if got := r.observation(lake, "runs/"); got != nil {
		t.Errorf("observation after the refusals = %s, want none", format(got))
	}
	wantHeld(t, "after the refusal", r.everything(), held)

	current := claim()
	handle, found, err := r.store.GetInventoryHandle(r.ctx(), lake)
	if err != nil || !found || !same(current.Handle.InventoryID, &second.ID) || !same(handle, current.Handle) {
		t.Errorf("GetInventoryHandle = (%s, %t, %v), want the claim's handle %s, of the second inventory", format(handle), found, err, format(current.Handle))
	}
	inUse, found, err := r.store.InventoryInUse(r.ctx(), lake)
	if err != nil || !found || inUse.ID != second.ID || !inUse.Completed || inUse.Truncated || !same(inUse.Handle, &current.Handle) {
		t.Errorf("InventoryInUse = (%s, %t, %v), want the second inventory, completed, with the claim's handle", format(inUse), found, err)
	}
	if published, err := r.store.PublishRegistrationObservation(r.ctx(), lake, "runs/", current, seen, false); err != nil || !published {
		t.Errorf("a publication claimed with the inventory attached now = (%t, %v), want written", published, err)
	}
	wantSame(t, "observation after the publication", r.observation(lake, "runs/"), &seen)
}

// testObservationPassedOver publishes a first observation that passed
// the inventory in use over (PublishPassedOverObservation) against a
// claim made with no inventory attached, after one was put in use: it
// writes, whatever is attached. It keeps every other fence of
// PublishRegistrationObservation: a second first observation of the row
// writes nothing, a replacing one needs the claim's generation, which a
// replacement moves, and a registration unregistered since its claim is
// storage.ErrRegistrationGone and writes nothing.
func testObservationPassedOver(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(lake, "runs/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "gone/", storage.RegisterPathInput{}, at(1))
	claim := func(path string, replace bool) storage.FirstObservationClaim {
		t.Helper()
		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), lake, path, 0, replace)
		if err != nil {
			t.Fatalf("ClaimRegistrationObservation(%q) = %v", path, err)
		}
		return claim
	}
	publish := func(what, path string, claim storage.FirstObservationClaim, seen storage.ObservationRecord, replace, want bool) {
		t.Helper()
		if published, err := r.store.PublishPassedOverObservation(r.ctx(), lake, path, claim, seen, replace); err != nil || published != want {
			t.Errorf("%s: PublishPassedOverObservation = (%t, %v), want %t", what, published, err, want)
		}
	}
	first, second := subtree(observation.KindPrefix, 5, 1, 10, nil, 1), subtree(observation.KindPrefix, 6, 2, 20, nil, 1)

	none, gone := claim("runs/", false), claim("gone/", false)
	inventory, _ := r.external(lake, "gs://inventories/lake", 1, 0)
	r.use(lake, inventory, 2)
	publish("a claim made with no inventory attached", "runs/", none, first, false, true)
	publish("the same first claim again", "runs/", none, second, false, false)
	wantSame(t, "observation after the first observation", r.observation(lake, "runs/"), &first)

	stale := claim("runs/", true)
	publish("a replacement", "runs/", stale, second, true, true)
	publish("a replacement at a generation moved past", "runs/", stale, subtree(observation.KindPrefix, 7, 3, 30, nil, 1), true, false)
	wantSame(t, "observation after the replacements", r.observation(lake, "runs/"), &second)

	r.unregister(lake, "gone/")
	held := r.everything()
	published, err := r.store.PublishPassedOverObservation(r.ctx(), lake, "gone/", gone, first, false)
	wantIs(t, "PublishPassedOverObservation of an unregistered path", err, storage.ErrRegistrationGone)
	if published {
		t.Errorf("PublishPassedOverObservation of an unregistered path reports that it wrote")
	}
	wantHeld(t, "after the refusal", r.everything(), held)
}

// testRegisteredPathsUnder reads the registered paths a refresh of a path
// serves (RegisteredPathsUnder): the path and every registered path it is
// above, by whole components in a Filesystem and, in a Bucket, every path
// that begins with a path ending in "/" and a path not ending in it alone,
// in byte order, each with when its observation began and ended, its kind,
// coverage and source, none for none, and when it was registered.
func testRegisteredPathsUnder(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", nil)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	truncated := subtree(observation.KindPrefix, 6, 1, 10, nil, 1)
	truncated.Coverage = observation.CoverageTruncated
	for _, write := range []struct {
		id      extid.StorageID
		path    string
		minutes int
		seen    *storage.ObservationRecord
	}{
		{disk, "a", 1, new(subtree(observation.KindDirectory, 5, 1, 10, new(int64(10)), 1))},
		{disk, "a/b", 3, nil},
		{disk, "a/B", 2, new(observed(observation.KindAbsent, 7))},
		{disk, "a/b/c", 4, nil},
		{disk, "a-x", 1, nil},
		{disk, "ab", 1, nil},
		{lake, "a/", 1, nil},
		{lake, "a/b/", 3, &truncated},
		{lake, "a/B", 2, nil},
		{lake, "a/bc", 4, nil},
		{lake, "a", 1, nil},
		{lake, "ab/", 1, nil},
	} {
		r.register(write.id, write.path, storage.RegisterPathInput{}, at(write.minutes))
		if write.seen != nil {
			r.observe(write.id, write.path, *write.seen)
		}
	}

	row := func(path string, minutes int) storage.RegisteredPathState {
		return storage.RegisteredPathState{Path: path, RegisteredAt: at(minutes)}
	}
	a := row("a", 1)
	a.ObservedFrom, a.ObservedAt, a.CurrentThrough, a.Kind, a.Coverage, a.Source = new(at(5)), new(at(5)), new(storage.ComputeCurrentThrough(at(5), false)), observation.KindDirectory, observation.CoverageFull, storage.ObservationSourceLive
	aB := row("a/B", 2)
	aB.ObservedFrom, aB.ObservedAt, aB.CurrentThrough, aB.Kind, aB.Coverage, aB.Source = new(at(7)), new(at(7)), new(storage.ComputeCurrentThrough(at(7), false)), observation.KindAbsent, observation.CoverageFull, storage.ObservationSourceLive
	prefixB := row("a/b/", 3)
	prefixB.ObservedFrom, prefixB.ObservedAt, prefixB.CurrentThrough, prefixB.Kind, prefixB.Coverage, prefixB.Source = new(at(6)), new(at(6)), new(storage.ComputeCurrentThrough(at(6), false)), observation.KindPrefix, observation.CoverageTruncated, storage.ObservationSourceLive
	for _, test := range []struct {
		id   extid.StorageID
		path string
		want []storage.RegisteredPathState
	}{
		{disk, "a", []storage.RegisteredPathState{a, aB, row("a/b", 3), row("a/b/c", 4)}},
		{disk, "a/b", []storage.RegisteredPathState{row("a/b", 3), row("a/b/c", 4)}},
		{disk, "", []storage.RegisteredPathState{row("", 0), a, row("a-x", 1), aB, row("a/b", 3), row("a/b/c", 4), row("ab", 1)}},
		{disk, "absent", nil},
		{lake, "a/", []storage.RegisteredPathState{row("a/", 1), row("a/B", 2), prefixB, row("a/bc", 4)}},
		{lake, "a", []storage.RegisteredPathState{row("a", 1)}},
		{lake, "", []storage.RegisteredPathState{row("", 0), row("a", 1), row("a/", 1), row("a/B", 2), prefixB, row("a/bc", 4), row("ab/", 1)}},
	} {
		got, err := r.store.RegisteredPathsUnder(r.ctx(), test.id, test.path)
		if err != nil {
			t.Fatalf("RegisteredPathsUnder(%q) = %v", test.path, err)
		}
		wantSame(t, fmt.Sprintf("RegisteredPathsUnder(%s, %q)", test.id.Type, test.path), got, test.want)
	}

	// RegisteredPathsUnder also carries the inventory ID of observations read
	// from an inventory or written into a version of one, and nil for plain live
	// observations.
	inv, _ := r.external(lake, "gs://inventories/lake", 1, 2)
	r.register(lake, "inv/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "inv/from/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "inv/written/", storage.RegisterPathInput{}, at(1))
	r.register(lake, "inv/live/", storage.RegisterPathInput{}, at(1))
	fromInv := subtree(observation.KindPrefix, 5, 1, 10, nil, 1)
	fromInv.Source, fromInv.InventoryID, fromInv.Run = storage.ObservationSourceInventory, &inv.ID, manifest(1)
	writtenInv := subtree(observation.KindPrefix, 6, 2, 20, nil, 1)
	writtenInv.WrittenInto = &storage.InventoryVersion{InventoryID: inv.ID, ManifestSHA256: manifest(1)}
	r.observe(lake, "inv/from/", fromInv)
	r.observe(lake, "inv/written/", writtenInv)
	r.observe(lake, "inv/live/", subtree(observation.KindPrefix, 7, 3, 30, nil, 1))
	gotInv, err := r.store.RegisteredPathsUnder(r.ctx(), lake, "inv/")
	if err != nil {
		t.Fatalf("RegisteredPathsUnder(inv/) = %v", err)
	}
	wantFrom := row("inv/from/", 1)
	wantFrom.ObservedFrom, wantFrom.ObservedAt, wantFrom.CurrentThrough, wantFrom.Kind, wantFrom.Coverage, wantFrom.Source, wantFrom.InventoryID = new(at(5)), new(at(5)), new(storage.ComputeCurrentThrough(at(5), false)), observation.KindPrefix, observation.CoverageFull, storage.ObservationSourceInventory, &inv.ID
	wantLive := row("inv/live/", 1)
	wantLive.ObservedFrom, wantLive.ObservedAt, wantLive.CurrentThrough, wantLive.Kind, wantLive.Coverage, wantLive.Source = new(at(7)), new(at(7)), new(storage.ComputeCurrentThrough(at(7), false)), observation.KindPrefix, observation.CoverageFull, storage.ObservationSourceLive
	wantWritten := row("inv/written/", 1)
	wantWritten.ObservedFrom, wantWritten.ObservedAt, wantWritten.CurrentThrough, wantWritten.Kind, wantWritten.Coverage, wantWritten.Source, wantWritten.InventoryID = new(at(6)), new(at(6)), new(storage.ComputeCurrentThrough(at(6), false)), observation.KindPrefix, observation.CoverageFull, storage.ObservationSourceLive, &inv.ID
	wantSame(t, "RegisteredPathsUnder(inv/)", gotInv, []storage.RegisteredPathState{row("inv/", 1), wantFrom, wantLive, wantWritten})
}

// testPathRefresh publishes live reads of a Filesystem's folder
// (PublishPathRefresh), settled against the rows the store holds as it
// writes. A read that left nothing out: a path whose observation ended
// after the read keeps it (superseded), even where the read found
// something, a path the read found gets what it found, ended when the
// read ended, a path registered before the read began and not found is
// absent, one registered after it began keeps what it had
// (registered_later), and a path beside the folder is not served. A later
// read that left something out, finding the folder truncated, keeps every
// path it did not find (not_reached). Each answer counts the paths and
// names those it kept in byte order, and the second says when the
// folder's full observation, which it replaced with a truncated one,
// ended.
func testPathRefresh(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	later, earlier := observed(observation.KindSymlink, 30), observed(observation.KindOther, 8)
	for _, write := range []struct {
		path    string
		minutes int
		seen    *storage.ObservationRecord
	}{
		{"a", 1, new(subtree(observation.KindDirectory, 5, 1, 10, new(int64(10)), 1))},
		{"a/e", 12, &earlier},
		{"a/d", 1, nil},
		{"a/c", 1, nil},
		{"a/b", 1, &later},
		{"ab", 1, nil},
	} {
		r.register(id, write.path, storage.RegisterPathInput{}, at(write.minutes))
		if write.seen != nil {
			r.observe(id, write.path, *write.seen)
		}
	}

	captured := map[string]bool{"a": true, "a/b": true, "a/c": true, "a/d": true, "a/e": true}
	folder := unstamped(subtree(observation.KindDirectory, 0, 3, 300, new(int64(400)), 9))
	file := unstamped(entry(observation.KindFile, 0, 70, new(int64(4096)), 8))
	result, err := r.store.PublishPathRefresh(r.ctx(), id, storage.PathRead{
		StorageID: id,
		Path:      "a",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(10),
		EndedAt:   at(20),
		Captured:  captured,
		Found:     map[string]storage.ObservationRecord{"a": folder, "a/b": file, "a/d": file},
	})
	if err != nil {
		t.Fatalf("PublishPathRefresh = %v", err)
	}
	wantSame(t, "PublishPathRefresh", result, storage.PathRefreshResult{
		ObservedAt:     at(20),
		UpdatedCount:   3,
		UnchangedCount: 2,
		Unchanged:      []storage.UnchangedPath{{Path: "a/b", Reason: storage.UnchangedSuperseded}, {Path: "a/e", Reason: storage.UnchangedRegisteredLater}},
	})

	folder, file = inWindow(folder, 10, 20), inWindow(file, 10, 20)
	absent := inWindow(observed(observation.KindAbsent, 20), 10, 20)
	want := map[string]*storage.ObservationRecord{"a": &folder, "a/b": &later, "a/c": &absent, "a/d": &file, "a/e": &earlier, "ab": nil}
	for path, seen := range want {
		wantSame(t, path+" after the refresh", r.observation(id, path), seen)
	}

	truncated := unstamped(subtree(observation.KindDirectory, 0, 2, 200, new(int64(300)), 9))
	truncated.Coverage = observation.CoverageTruncated
	result, err = r.store.PublishPathRefresh(r.ctx(), id, storage.PathRead{
		StorageID: id,
		Path:      "a",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(21),
		EndedAt:   at(22),
		LeftOut:   true,
		Captured:  captured,
		Found:     map[string]storage.ObservationRecord{"a": truncated},
	})
	if err != nil {
		t.Fatalf("PublishPathRefresh that left something out = %v", err)
	}
	wantSame(t, "PublishPathRefresh that left something out", result, storage.PathRefreshResult{
		ObservedAt:     at(22),
		UpdatedCount:   1,
		UnchangedCount: 4,
		Unchanged: []storage.UnchangedPath{
			{Path: "a/b", Reason: storage.UnchangedSuperseded},
			{Path: "a/c", Reason: storage.UnchangedNotReached},
			{Path: "a/d", Reason: storage.UnchangedNotReached},
			{Path: "a/e", Reason: storage.UnchangedNotReached},
		},
		ReplacedFullObservedAt: new(at(20)),
	})

	truncated = inWindow(truncated, 21, 22)
	want["a"] = &truncated
	for path, seen := range want {
		wantSame(t, path+" after the refresh that left something out", r.observation(id, path), seen)
	}
}

// testPathRefreshRefused publishes reads of a Bucket the record refuses,
// each writing nothing: of a path no longer registered
// (storage.ErrPathRecordNotFound), one that require_full refuses
// (INCOMPLETE_COVERAGE), and one from an inventory at a version that is
// not the one in use (storage.ErrInventoryVersionChanged). A read from the
// version in use writes.
//
// storage.ErrInventoryVersionChanged states the refusal of a read from
// another manifest of the inventory in use. That a read from an inventory
// is refused so when the storage has none in use is current behavior, not
// stated in the contract; a caller relies on it, reading the version in
// use again.
func testPathRefreshRefused(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	for _, path := range []string{"runs/", "runs/a/", "gone/x/"} {
		r.register(lake, path, storage.RegisterPathInput{}, at(1))
	}
	inventory, _ := r.external(lake, "gs://inventories/lake", 1, 0)
	seen := unstamped(subtree(observation.KindPrefix, 0, 1, 10, nil, 1))
	read := func(path string, version *storage.InventoryVersion) storage.PathRead {
		read := storage.PathRead{
			StorageID: lake,
			Path:      path,
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(10),
			EndedAt:   at(11),
			Captured:  map[string]bool{path: true, "runs/a/": true, "gone/x/": true},
			Found:     map[string]storage.ObservationRecord{path: seen, "runs/a/": seen, "gone/x/": seen},
		}
		if version != nil {
			read.Source, read.InventoryID, read.Run = storage.ObservationSourceInventory, &version.InventoryID, version.ManifestSHA256
		}
		return read
	}
	unobserved := func(what string) {
		t.Helper()
		for _, path := range []string{"runs/", "runs/a/", "gone/x/"} {
			if seen := r.observation(lake, path); seen != nil {
				t.Errorf("%s: %s = %s, want unobserved", what, path, format(seen))
			}
		}
	}
	held := r.everything()

	_, err := r.store.PublishPathRefresh(r.ctx(), lake, read("gone/", nil))
	wantIs(t, "PublishPathRefresh of a path not registered", err, storage.ErrPathRecordNotFound)
	unobserved("not registered")
	wantHeld(t, "after a read of a path not registered", r.everything(), held)

	full := read("runs/", nil)
	full.RequireFull, full.LeftOut = true, true
	delete(full.Found, "runs/a/")
	_, err = r.store.PublishPathRefresh(r.ctx(), lake, full)
	wantCode(t, "PublishPathRefresh of a read require_full refuses", err, apierr.CodeIncompleteCoverage)
	unobserved("require_full")
	wantHeld(t, "after a read require_full refuses", r.everything(), held)

	version := storage.InventoryVersion{InventoryID: inventory.ID, ManifestSHA256: manifest(1)}
	_, err = r.store.PublishPathRefresh(r.ctx(), lake, read("runs/", &version))
	wantIs(t, "PublishPathRefresh from an inventory with none in use", err, storage.ErrInventoryVersionChanged)
	wantHeld(t, "after a read from an inventory with none in use", r.everything(), held)
	r.use(lake, inventory, 2)
	held = r.everything()
	_, err = r.store.PublishPathRefresh(r.ctx(), lake, read("runs/", &storage.InventoryVersion{InventoryID: inventory.ID, ManifestSHA256: manifest(2)}))
	wantIs(t, "PublishPathRefresh from another manifest of the inventory in use", err, storage.ErrInventoryVersionChanged)
	unobserved("another version")
	wantHeld(t, "after a read from another manifest", r.everything(), held)

	result, err := r.store.PublishPathRefresh(r.ctx(), lake, read("runs/", &version))
	if err != nil || result.UpdatedCount != 2 || !same(result.InventoryID, &inventory.ID) {
		t.Fatalf("PublishPathRefresh from the version in use = (%s, %v), want runs/ and runs/a/ updated from it", format(result), err)
	}
	written := inWindow(seen, 10, 11)
	written.Source, written.InventoryID, written.Run = storage.ObservationSourceInventory, &inventory.ID, manifest(1)
	wantSame(t, "runs/ from the inventory", r.observation(lake, "runs/"), &written)
	wantSame(t, "runs/a/ from the inventory", r.observation(lake, "runs/a/"), &written)
	if seen := r.observation(lake, "gone/x/"); seen != nil {
		t.Errorf("gone/x/, beside the path read, = %s, want unobserved", format(seen))
	}
}

// testObservationKindRefused publishes observations of a kind the storage
// cannot hold (observation.KindValidFor): an object in a Filesystem and a
// file in a Bucket. A refresh (PublishPathRefresh) with one such
// observation among ones the storage can hold is refused and writes
// nothing, each path it serves keeping what it had, and so is a
// registration's observation (PublishRegistrationObservation). The record
// still answers every read of the storage.
func testObservationKindRefused(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", nil)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	earlier := map[extid.StorageID]storage.ObservationRecord{
		disk: entry(observation.KindFile, 2, 70, new(int64(4096)), 1),
		lake: entry(observation.KindObject, 2, 70, nil, 1),
	}
	for _, test := range []struct {
		id extid.StorageID
		// paths are the path read, the path of the observation the
		// storage cannot hold, and a path observed before the read,
		// which the read finds again.
		paths     [3]string
		good, bad storage.ObservationRecord
	}{
		{
			id:    disk,
			paths: [3]string{"a", "a/bad", "a/kept"},
			good:  subtree(observation.KindDirectory, 0, 1, 10, new(int64(10)), 1),
			bad:   entry(observation.KindObject, 0, 5, nil, 1),
		},
		{
			id:    lake,
			paths: [3]string{"runs/", "runs/bad", "runs/kept"},
			good:  subtree(observation.KindPrefix, 0, 1, 10, nil, 1),
			bad:   entry(observation.KindFile, 0, 5, new(int64(8)), 1),
		},
	} {
		root, bad, kept := test.paths[0], test.paths[1], test.paths[2]
		for _, path := range test.paths {
			r.register(test.id, path, storage.RegisterPathInput{}, at(1))
		}
		r.observe(test.id, kept, earlier[test.id])
		held := r.everything()

		_, err := r.store.PublishPathRefresh(r.ctx(), test.id, storage.PathRead{
			StorageID: test.id,
			Path:      root,
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(10),
			EndedAt:   at(20),
			Captured:  map[string]bool{root: true, bad: true, kept: true},
			Found:     map[string]storage.ObservationRecord{root: test.good, bad: test.bad, kept: earlier[test.id]},
		})
		if err == nil {
			t.Errorf("PublishPathRefresh of %s with a %s at %q = nil, want refused", test.id.Type, test.bad.Kind, bad)
		}

		claim, err := r.store.ClaimRegistrationObservation(r.ctx(), test.id, bad, 0, true)
		if err != nil {
			t.Fatalf("ClaimRegistrationObservation(%q) = %v", bad, err)
		}
		if published, err := r.store.PublishRegistrationObservation(r.ctx(), test.id, bad, claim, test.bad, true); err == nil || published {
			t.Errorf("PublishRegistrationObservation of %s with a %s at %q = (%t, %v), want refused", test.id.Type, test.bad.Kind, bad, published, err)
		}

		wantHeld(t, "after the refusals", r.everything(), held)
		page, err := r.store.ListPaths(r.ctx(), storage.PathList{Storage: test.id, Limit: 100})
		if err != nil {
			t.Fatalf("ListPaths(%s) after the refusals = %v", test.id.Type, err)
		}
		got := map[string]*storage.ObservationRecord{}
		for _, record := range page.Records {
			got[record.Path] = record.Observation
		}
		was := earlier[test.id]
		wantSame(t, fmt.Sprintf("%s observations after the refusals", test.id.Type), got, map[string]*storage.ObservationRecord{"": nil, root: nil, bad: nil, kept: &was})
	}

	if _, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Limit: 100}); err != nil {
		t.Errorf("QueryPaths after the refusals = %v", err)
	}
}

// testObservationTimeOutOfRange observes a folder whose newest file was
// modified in the year 10000, which the record's text times cannot carry
// (years 1 to 9999), once by a claim of its registration and once by a
// refresh (PublishPathRefresh): each observation is kept, with that time
// unknown.
//
// That such a time is kept as unknown, not refused, is current behavior,
// not stated in the contract.
func testObservationTimeOutOfRange(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	seen := subtree(observation.KindDirectory, 1, 2, 8, nil, 0)
	seen.Stats.ModifiedAt = new(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))
	r.observe(id, "", seen)
	r.register(id, "a", storage.RegisterPathInput{}, at(1))
	if _, err := r.store.PublishPathRefresh(r.ctx(), id, storage.PathRead{
		StorageID: id,
		Path:      "a",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(2),
		EndedAt:   at(3),
		Captured:  map[string]bool{"a": true},
		Found:     map[string]storage.ObservationRecord{"a": seen},
	}); err != nil {
		t.Fatalf("PublishPathRefresh = %v", err)
	}

	for _, path := range []string{"", "a"} {
		got := r.observation(id, path)
		if got == nil || got.Stats == nil || got.Stats.Count != 2 || got.Stats.ModifiedAt != nil {
			t.Errorf("observation of %q, of a time in the year 10000, = %s, want it kept with the time unknown", path, format(got))
		}
	}
}

// testObservationObservedFromRoundTrip verifies ObservedFrom persistence across
// every path read, undated vs dated window ordering, and promotion of an
// automatic registration to manual:
//   - a live PublishPathRefresh persists ObservedFrom == BeganAt and
//     ObservedAt == EndedAt across GetRegisteredPath, ListPaths, QueryPaths,
//     and RegisteredPathsUnder;
//   - an undated inventory observation (BeganAt zero / ObservedFrom nil)
//     persists ObservedFrom == nil with non-nil ObservedAt, and sorts strictly
//     before any dated ObservedFrom regardless of ObservedAt;
//   - promoting an automatic registration to manual (ApplyRegistrations)
//     clears ObservedFrom alongside every other observation field.
func testObservationObservedFromRoundTrip(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", nil)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	r.register(disk, "live", storage.RegisterPathInput{}, at(1))
	r.register(lake, "undated/", storage.RegisterPathInput{}, at(1))
	inv, _ := r.external(lake, "gs://inventories/lake", 1, 2)
	r.use(lake, inv, 3)

	liveFound := unstamped(entry(observation.KindFile, 0, 42, new(int64(4096)), 2))
	if res, err := r.store.PublishPathRefresh(r.ctx(), disk, storage.PathRead{
		StorageID: disk,
		Path:      "live",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(10),
		EndedAt:   at(15),
		Captured:  map[string]bool{"live": true},
		Found:     map[string]storage.ObservationRecord{"live": liveFound},
	}); err != nil || res.UpdatedCount != 1 {
		t.Fatalf("PublishPathRefresh(live) = (%s, %v), want updated", format(res), err)
	}
	wantLive := inWindow(liveFound, 10, 15)

	undatedFound := unstamped(subtree(observation.KindPrefix, 0, 3, 30, nil, 1))
	if res, err := r.store.PublishPathRefresh(r.ctx(), lake, storage.PathRead{
		StorageID:   lake,
		Path:        "undated/",
		Source:      storage.ObservationSourceInventory,
		InventoryID: &inv.ID,
		Run:         manifest(1),
		EndedAt:     at(20),
		Captured:    map[string]bool{"undated/": true},
		Found:       map[string]storage.ObservationRecord{"undated/": undatedFound},
	}); err != nil || res.UpdatedCount != 1 {
		t.Fatalf("PublishPathRefresh(undated) = (%s, %v), want updated", format(res), err)
	}
	wantUndated := inWindow(undatedFound, -1, 20)
	wantUndated.Source, wantUndated.InventoryID, wantUndated.Run = storage.ObservationSourceInventory, &inv.ID, manifest(1)

	wantSame(t, "GetRegisteredPath(live) observation", r.observation(disk, "live"), &wantLive)
	wantSame(t, "GetRegisteredPath(undated/) observation", r.observation(lake, "undated/"), &wantUndated)

	queried, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Limit: 100})
	if err != nil {
		t.Fatalf("QueryPaths = %v", err)
	}
	var listed []storage.PathRecord
	for _, id := range []extid.StorageID{disk, lake} {
		page, err := r.store.ListPaths(r.ctx(), storage.PathList{Storage: id, Limit: 100})
		if err != nil {
			t.Fatalf("ListPaths = %v", err)
		}
		listed = append(listed, page.Records...)
	}
	for what, records := range map[string][]storage.PathRecord{"QueryPaths": queried.Records, "ListPaths": listed} {
		byKey := map[string]*storage.ObservationRecord{}
		for _, rec := range records {
			id, _ := rec.StorageID.Storage()
			byKey[id.String()+" "+rec.Path] = rec.Observation
		}
		wantSame(t, what+" live observation", byKey[disk.String()+" live"], &wantLive)
		wantSame(t, what+" undated observation", byKey[lake.String()+" undated/"], &wantUndated)
	}

	underDisk, err := r.store.RegisteredPathsUnder(r.ctx(), disk, "live")
	if err != nil {
		t.Fatalf("RegisteredPathsUnder(live) = %v", err)
	}
	wantSame(t, "RegisteredPathsUnder(live)", underDisk, []storage.RegisteredPathState{{
		Path:           "live",
		ObservedFrom:   new(at(10)),
		ObservedAt:     new(at(15)),
		CurrentThrough: new(storage.ComputeCurrentThrough(at(15), false)),
		Kind:           observation.KindFile,
		Coverage:       observation.CoverageFull,
		Source:         storage.ObservationSourceLive,
		RegisteredAt:   at(1),
	}})
	underLake, err := r.store.RegisteredPathsUnder(r.ctx(), lake, "undated/")
	if err != nil {
		t.Fatalf("RegisteredPathsUnder(undated/) = %v", err)
	}
	wantSame(t, "RegisteredPathsUnder(undated/)", underLake, []storage.RegisteredPathState{{
		Path:           "undated/",
		ObservedFrom:   nil,
		ObservedAt:     new(at(20)),
		CurrentThrough: new(storage.ComputeCurrentThrough(at(20), false)),
		Kind:           observation.KindPrefix,
		Coverage:       observation.CoverageFull,
		Source:         storage.ObservationSourceInventory,
		InventoryID:    &inv.ID,
		RegisteredAt:   at(1),
	}})

	// Dated ObservedFrom strictly beats undated even when its ObservedAt is earlier.
	datedFound := unstamped(subtree(observation.KindPrefix, 0, 4, 40, nil, 1))
	res, err := r.store.PublishPathRefresh(r.ctx(), lake, storage.PathRead{
		StorageID: lake,
		Path:      "undated/",
		Source:    storage.ObservationSourceLive,
		BeganAt:   at(5),
		EndedAt:   at(6),
		Captured:  map[string]bool{"undated/": true},
		Found:     map[string]storage.ObservationRecord{"undated/": datedFound},
	})
	if err != nil || res.UpdatedCount != 1 || res.UnchangedCount != 0 {
		t.Fatalf("PublishPathRefresh dated over undated = (%s, %v), want updated", format(res), err)
	}
	wantDated := inWindow(datedFound, 5, 6)
	wantSame(t, "undated/ replaced by dated live observation", r.observation(lake, "undated/"), &wantDated)

	// Undated never replaces a dated observation even with a much later ObservedAt.
	res, err = r.store.PublishPathRefresh(r.ctx(), lake, storage.PathRead{
		StorageID:   lake,
		Path:        "undated/",
		Source:      storage.ObservationSourceInventory,
		InventoryID: &inv.ID,
		Run:         manifest(1),
		EndedAt:     at(30),
		Captured:    map[string]bool{"undated/": true},
		Found:       map[string]storage.ObservationRecord{"undated/": undatedFound},
	})
	if err != nil || res.UpdatedCount != 0 || !same(res.Unchanged, []storage.UnchangedPath{{Path: "undated/", Reason: storage.UnchangedSuperseded}}) {
		t.Fatalf("PublishPathRefresh undated over dated = (%s, %v), want superseded", format(res), err)
	}
	wantSame(t, "undated/ keeps dated observation", r.observation(lake, "undated/"), &wantDated)

	// Promoting an automatic registration to manual (ApplyRegistrations) clears
	// ObservedFrom alongside every other observation field.
	t.Run("PromoteAutomaticClearsObservedFrom", func(t *testing.T) {
		f := newFiguresRecord(t, s)
		if _, err := f.store.PublishFigures(f.ctx(), f.automatically(f.source(), []string{"y/"}, nil)); err != nil {
			t.Fatalf("PublishFigures registering y/ = %v", err)
		}
		rootSeen := unstamped(subtree(observation.KindPrefix, 0, 5, 50, nil, 1))
		autoSeen := unstamped(subtree(observation.KindPrefix, 0, 2, 20, nil, 1))
		if _, err := f.store.PublishPathRefresh(f.ctx(), f.lake, storage.PathRead{
			StorageID:      f.lake,
			Path:           "",
			Source:         storage.ObservationSourceLive,
			BeganAt:        at(10),
			EndedAt:        at(12),
			Captured:       map[string]bool{"": true, "y/": true},
			Found:          map[string]storage.ObservationRecord{"": rootSeen, "y/": autoSeen},
			KeepUncaptured: true,
		}); err != nil {
			t.Fatalf("PublishPathRefresh observing automatic y/ = %v", err)
		}
		wantAuto := inWindow(autoSeen, 10, 12)
		wantSame(t, "automatic y/ before promotion", f.observation(f.lake, "y/"), &wantAuto)

		results, err := f.store.ApplyRegistrations(f.ctx(), f.lake, []storage.RegistrationWrite{{Path: "y/"}}, at(14))
		if err != nil || len(results) != 1 || results[0].Err != nil || !results[0].Created {
			t.Fatalf("ApplyRegistrations(y/) = (%s, %v), want promoted", format(results), err)
		}
		if results[0].State.Registration == nil || results[0].State.Registration.Observation != nil {
			t.Errorf("ApplyRegistrations(y/) state = %s, want unobserved", format(results[0].State))
		}
		if got := f.observation(f.lake, "y/"); got != nil {
			t.Errorf("GetRegisteredPath(y/) after promotion = %s, want unobserved", format(got))
		}
		under, err := f.store.RegisteredPathsUnder(f.ctx(), f.lake, "y/")
		if err != nil {
			t.Fatalf("RegisteredPathsUnder(y/) after promotion = %v", err)
		}
		wantSame(t, "RegisteredPathsUnder(y/) after promotion", under, []storage.RegisteredPathState{{
			Path:         "y/",
			RegisteredAt: at(14),
		}})
		page, err := f.store.ListPaths(f.ctx(), storage.PathList{Storage: f.lake, Limit: 100})
		if err != nil {
			t.Fatalf("ListPaths after promotion = %v", err)
		}
		for _, rec := range page.Records {
			if rec.Path == "y/" && rec.Observation != nil {
				t.Errorf("ListPaths(y/) after promotion = %s, want unobserved", format(rec.Observation))
			}
		}

		// A subsequent refresh with an earlier window [6, 7] succeeds because
		// promotion cleared observed_from along with observed_at.
		afterSeen := unstamped(subtree(observation.KindPrefix, 0, 1, 10, nil, 1))
		res, err := f.store.PublishPathRefresh(f.ctx(), f.lake, storage.PathRead{
			StorageID: f.lake,
			Path:      "y/",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(6),
			EndedAt:   at(7),
			Captured:  map[string]bool{"y/": true},
			Found:     map[string]storage.ObservationRecord{"y/": afterSeen},
		})
		if err != nil || res.UpdatedCount != 1 {
			t.Fatalf("PublishPathRefresh after promotion = (%s, %v), want updated", format(res), err)
		}
		wantAfter := inWindow(afterSeen, 6, 7)
		wantSame(t, "y/ after post-promotion refresh", f.observation(f.lake, "y/"), &wantAfter)
	})
}

// testOverlappingPathRefreshes publishes overlapping live refreshes in both
// orders to verify order-independent observation window settlement:
//   - slow read [T1, T5] vs fast read [T2, T3] -> [T2, T3] wins in both orders;
//   - same ObservedFrom with CoverageFull vs CoverageTruncated -> CoverageFull
//     wins in both orders even when CoverageTruncated has a later ObservedAt.
func testOverlappingPathRefreshes(t *testing.T, s *suite) {
	slowFound := unstamped(subtree(observation.KindDirectory, 0, 1, 100, new(int64(4096)), 1))
	fastFound := unstamped(subtree(observation.KindDirectory, 0, 2, 200, new(int64(8192)), 2))
	slowRead := func(id extid.StorageID) storage.PathRead {
		return storage.PathRead{
			StorageID: id,
			Path:      "runs",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(2),
			EndedAt:   at(6),
			Captured:  map[string]bool{"runs": true},
			Found:     map[string]storage.ObservationRecord{"runs": slowFound},
		}
	}
	fastRead := func(id extid.StorageID) storage.PathRead {
		return storage.PathRead{
			StorageID: id,
			Path:      "runs",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(3),
			EndedAt:   at(4),
			Captured:  map[string]bool{"runs": true},
			Found:     map[string]storage.ObservationRecord{"runs": fastFound},
		}
	}
	wantFast := inWindow(fastFound, 3, 4)

	for _, test := range []struct {
		name           string
		first, second  func(extid.StorageID) storage.PathRead
		secondUpdated  int64
		secondUnchange []storage.UnchangedPath
	}{
		{
			name:          "SlowThenFast",
			first:         slowRead,
			second:        fastRead,
			secondUpdated: 1,
		},
		{
			name:           "FastThenSlow",
			first:          fastRead,
			second:         slowRead,
			secondUpdated:  0,
			secondUnchange: []storage.UnchangedPath{{Path: "runs", Reason: storage.UnchangedSuperseded}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			r.register(id, "runs", storage.RegisterPathInput{}, at(1))

			firstRes, err := r.store.PublishPathRefresh(r.ctx(), id, test.first(id))
			if err != nil || firstRes.UpdatedCount != 1 {
				t.Fatalf("first PublishPathRefresh = (%s, %v), want updated", format(firstRes), err)
			}
			secondRes, err := r.store.PublishPathRefresh(r.ctx(), id, test.second(id))
			if err != nil || secondRes.UpdatedCount != test.secondUpdated || !same(secondRes.Unchanged, test.secondUnchange) {
				t.Fatalf("second PublishPathRefresh = (%s, %v), want updated %d and unchanged %s", format(secondRes), err, test.secondUpdated, format(test.secondUnchange))
			}
			wantSame(t, "final observation", r.observation(id, "runs"), &wantFast)
		})
	}

	fullFound := unstamped(subtree(observation.KindDirectory, 0, 5, 500, new(int64(8192)), 2))
	truncFound := unstamped(subtree(observation.KindDirectory, 0, 2, 200, new(int64(4096)), 1))
	truncFound.Coverage = observation.CoverageTruncated
	fullRead := func(id extid.StorageID) storage.PathRead {
		return storage.PathRead{
			StorageID: id,
			Path:      "runs",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(2),
			EndedAt:   at(4),
			Captured:  map[string]bool{"runs": true},
			Found:     map[string]storage.ObservationRecord{"runs": fullFound},
		}
	}
	truncRead := func(id extid.StorageID) storage.PathRead {
		return storage.PathRead{
			StorageID: id,
			Path:      "runs",
			Source:    storage.ObservationSourceLive,
			BeganAt:   at(2),
			EndedAt:   at(8),
			LeftOut:   true,
			Captured:  map[string]bool{"runs": true},
			Found:     map[string]storage.ObservationRecord{"runs": truncFound},
		}
	}
	wantFull := inWindow(fullFound, 2, 4)

	for _, test := range []struct {
		name           string
		first, second  func(extid.StorageID) storage.PathRead
		secondUpdated  int64
		secondUnchange []storage.UnchangedPath
	}{
		{
			name:           "SameFromFullThenTruncated",
			first:          fullRead,
			second:         truncRead,
			secondUpdated:  0,
			secondUnchange: []storage.UnchangedPath{{Path: "runs", Reason: storage.UnchangedSuperseded}},
		},
		{
			name:          "SameFromTruncatedThenFull",
			first:         truncRead,
			second:        fullRead,
			secondUpdated: 1,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			r.register(id, "runs", storage.RegisterPathInput{}, at(1))

			firstRes, err := r.store.PublishPathRefresh(r.ctx(), id, test.first(id))
			if err != nil || firstRes.UpdatedCount != 1 {
				t.Fatalf("first PublishPathRefresh = (%s, %v), want updated", format(firstRes), err)
			}
			secondRes, err := r.store.PublishPathRefresh(r.ctx(), id, test.second(id))
			if err != nil || secondRes.UpdatedCount != test.secondUpdated || !same(secondRes.Unchanged, test.secondUnchange) || secondRes.ReplacedFullObservedAt != nil {
				t.Fatalf("second PublishPathRefresh = (%s, %v), want updated %d, unchanged %s, no ReplacedFullObservedAt", format(secondRes), err, test.secondUpdated, format(test.secondUnchange))
			}
			wantSame(t, "final observation", r.observation(id, "runs"), &wantFull)
		})
	}
}

// testRegistrationWindowSettlement verifies that both
// PublishRegistrationObservation and PublishPassedOverObservation with
// replace = true settle against the stored observation using ObservedFrom
// window comparison: an earlier ObservedFrom never replaces a later one even
// with a later ObservedAt, CoverageFull beats CoverageTruncated at the same
// ObservedFrom, and an undated observation (ObservedFrom nil) loses to any
// dated observation.
func testRegistrationWindowSettlement(t *testing.T, s *suite) {
	type publisher func(r *record, lake extid.StorageID, path string, claim storage.FirstObservationClaim, seen storage.ObservationRecord) (bool, error)
	methods := []struct {
		name    string
		publish publisher
	}{
		{"PublishRegistrationObservation", func(r *record, lake extid.StorageID, path string, claim storage.FirstObservationClaim, seen storage.ObservationRecord) (bool, error) {
			return r.store.PublishRegistrationObservation(r.ctx(), lake, path, claim, seen, true)
		}},
		{"PublishPassedOverObservation", func(r *record, lake extid.StorageID, path string, claim storage.FirstObservationClaim, seen storage.ObservationRecord) (bool, error) {
			return r.store.PublishPassedOverObservation(r.ctx(), lake, path, claim, seen, true)
		}},
	}

	full := func(from, ended int, count int64) storage.ObservationRecord {
		return inWindow(subtree(observation.KindPrefix, ended, count, 10*count, nil, 1), from, ended)
	}
	truncated := func(from, ended int, count int64) storage.ObservationRecord {
		rec := full(from, ended, count)
		rec.Coverage = observation.CoverageTruncated
		return rec
	}

	cases := []struct {
		name      string
		existing  storage.ObservationRecord
		candidate storage.ObservationRecord
		wantWrite bool
	}{
		{
			name:      "EarlierFromLaterAtRejected",
			existing:  full(10, 12, 2),
			candidate: full(8, 20, 9),
			wantWrite: false,
		},
		{
			name:      "LaterFromEarlierAtAccepted",
			existing:  full(10, 20, 2),
			candidate: full(12, 15, 5),
			wantWrite: true,
		},
		{
			name:      "SameFromTruncatedLaterAtRejected",
			existing:  full(12, 15, 5),
			candidate: truncated(12, 25, 2),
			wantWrite: false,
		},
		{
			name:      "SameFromFullEarlierAtAccepted",
			existing:  truncated(12, 25, 2),
			candidate: full(12, 15, 5),
			wantWrite: true,
		},
		{
			name:      "DatedReplacesUndated",
			existing:  full(-1, 30, 1),
			candidate: full(5, 6, 4),
			wantWrite: true,
		},
		{
			name:      "UndatedDoesNotReplaceDated",
			existing:  full(5, 6, 4),
			candidate: full(-1, 50, 9),
			wantWrite: false,
		},
	}

	for _, method := range methods {
		t.Run(method.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					r := newRecord(t, s)
					lake := r.addBucket(r.gcsBucket("lake", "lake"))
					r.register(lake, "runs/", storage.RegisterPathInput{}, at(1))
					r.observe(lake, "runs/", tc.existing)

					claim, err := r.store.ClaimRegistrationObservation(r.ctx(), lake, "runs/", 0, true)
					if err != nil {
						t.Fatalf("ClaimRegistrationObservation = %v", err)
					}
					wrote, err := method.publish(r, lake, "runs/", claim, tc.candidate)
					if err != nil || wrote != tc.wantWrite {
						t.Fatalf("%s = (%t, %v), want %t", method.name, wrote, err, tc.wantWrite)
					}
					want := tc.existing
					if tc.wantWrite {
						want = tc.candidate
					}
					wantSame(t, "stored observation", r.observation(lake, "runs/"), &want)
				})
			}
		})
	}
}
