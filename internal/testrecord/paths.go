// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// pathRules are the rules of registered paths: their registration,
// registration keys, batches, unregistration, relinks and the reads of
// where a path stands among the registered paths (storage.PathRepository
// and the server's path reads).
var pathRules = []rule{
	{"ReadsOfNone", testPathReadsOfNone, core},
	{"Register", testRegister, core},
	{"RegistrationKeys", testRegistrationKeys, core},
	{"WritesThatRegister", testWritesThatRegister, core},
	{"Batch", testRegistrationBatch, core},
	{"AtomicBatch", testAtomicRegistrationBatch, core},
	{"Unregister", testUnregister, core},
	{"Relink", testRelink, core},
	{"NearestAncestor", testNearestAncestor, core},
	{"ListRegistrations", testListRegistrations, core},
}

// testPathReadsOfNone reads and writes paths that are not registered, and
// storages the record does not hold.
func testPathReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", new("disk"))
	r.register(id, "kept", storage.RegisterPathInput{}, at(1))
	unknown := storageID(extid.Filesystem, extid.Payload{'f', 99})
	allow := func(storage.MetadataState) error { return nil }
	held := r.everything()

	_, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), "absent")
	wantIs(t, "GetRegisteredPath", err, storage.ErrPathRecordNotFound)
	_, err = r.store.GetRegisteredPath(r.ctx(), unknown.Owner(), "")
	wantIs(t, "GetRegisteredPath of an unknown storage", err, storage.ErrStorageNotFound)
	_, err = r.store.GetMetadataState(r.ctx(), unknown.Owner(), "")
	wantIs(t, "GetMetadataState of an unknown storage", err, storage.ErrStorageNotFound)
	_, _, err = r.store.RegistrationPath(r.ctx(), id, 1<<40)
	wantIs(t, "RegistrationPath of an unknown key", err, storage.ErrPathRecordNotFound)
	for _, test := range []struct {
		named storage.NamedStorage
		path  string
		want  error
	}{
		{storage.NamedStorage{ID: id}, "absent", storage.ErrPathRecordNotFound},
		{storage.NamedStorage{ID: id}, "", storage.ErrPathIsRoot},
		{storage.NamedStorage{ID: unknown}, "kept", storage.ErrStorageNotFound},
		{storage.NamedStorage{ID: id, Slug: "other"}, "kept", storage.ErrStorageNotFound},
	} {
		_, err := r.store.UnregisterPath(r.ctx(), test.named, test.path, true, allow)
		wantIs(t, "UnregisterPath("+format(test.named)+", "+test.path+")", err, test.want)
	}
	_, err = r.store.RelinkSources(r.ctx(), storage.NamedStorage{ID: id}, "absent")
	wantIs(t, "RelinkSources", err, storage.ErrPathRecordNotFound)
	_, err = r.store.RelinkSources(r.ctx(), storage.NamedStorage{ID: id}, "")
	wantIs(t, "RelinkSources of the root", err, storage.ErrPathIsRoot)

	state := r.state(id, "absent")
	if state.Registration != nil || state.RegistrationKey != 0 {
		t.Errorf("GetMetadataState of a path not registered = %s, want no registration and a zero key", format(state))
	}
	if got := r.registered(id, "kept"); len(got) != 1 {
		t.Errorf("after the refusals, kept is registered %v", got)
	}
	wantHeld(t, "after the refusals", r.everything(), held)
}

// testRegister registers paths of a Filesystem and a Bucket: a new path is
// created as a manual registration at the write's time with no observation,
// a repeat with the same tags registers and changes nothing, one with an
// attribute no store can keep is refused and registers nothing, and a
// storage's root is registered when the storage is added, at its creation
// time.
func testRegister(t *testing.T, s *suite) {
	r := newRecord(t, s)
	ids := []extid.StorageID{
		r.addFilesystem("file:///mnt/a", new("disk")),
		r.addBucket(r.gcsBucket("lake", "lake")),
	}

	for _, id := range ids {
		path := map[extid.Type]string{extid.Filesystem: "runs/one", extid.Bucket: "runs/one/"}[id.Type]
		root, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), "")
		if err != nil || !root.RegisteredAt.Equal(base) || root.RegistrationMethod != storage.RegisteredManually {
			t.Errorf("%v root = (%s, %v), want registered manually at %v", id, format(root), err, base)
		}

		for step, wantCreated := range []bool{true, false} {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: path, Input: storage.RegisterPathInput{Tags: tags("team", "ops")}}}, at(step+1))
			if err != nil || len(results) != 1 || results[0].Created != wantCreated || results[0].MetadataChanged != wantCreated {
				t.Errorf("%v ApplyRegistrationsAtomically #%d = (%s, %v), want created/changed %t", id, step+1, format(results), err, wantCreated)
			}
		}
		refused := path + "refused"
		held := r.everything()
		if results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: refused, Input: storage.RegisterPathInput{Tags: tags("team", "ops"), Attributes: invalidAttribute}}}, at(1)); err == nil || len(results) != 0 {
			t.Errorf("%v ApplyRegistrationsAtomically with an attribute no store can keep = (%s, %v), want refused", id, format(results), err)
		}
		if got := r.registered(id, refused); len(got) != 0 {
			t.Errorf("%v after the refusal, registered %q", id, got)
		}
		wantHeld(t, "after the refusal", r.everything(), held)
		got, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), path)
		if err != nil {
			t.Fatalf("GetRegisteredPath = %v", err)
		}
		want := storage.PathRecord{
			StorageID:          id.Owner(),
			Path:               path,
			RegisteredAt:       at(1),
			UpdatedAt:          at(1),
			Attributes:         map[string]storage.AttributeValue{},
			RegistrationMethod: storage.RegisteredManually,
		}
		wantSame(t, "GetRegisteredPath", got, want)
	}
}

// testRegistrationKeys reads the keys of registrations
// (storage.RegistrationKey): each is nonzero, the same for every write to
// the path while it stays registered, and new to the record after it is
// unregistered and registered again, even at the same registration time.
// RegistrationPath finds a registration by its key, and nothing by a key
// whose registration is gone.
func testRegistrationKeys(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addBucket(r.gcsBucket("lake", "lake"))

	first := r.register(id, "runs/", storage.RegisterPathInput{}, at(1)).RegistrationKey
	other := r.register(id, "logs/", storage.RegisterPathInput{}, at(1)).RegistrationKey
	written := r.register(id, "runs/", storage.RegisterPathInput{Tags: tags("team", "ops")}, at(2)).RegistrationKey
	if first == 0 || other == 0 || first == other || written != first {
		t.Errorf("keys = runs/ %d, logs/ %d, runs/ after a write %d; want nonzero, distinct, kept by a write", first, other, written)
	}
	if path, method, err := r.store.RegistrationPath(r.ctx(), id, first); err != nil || path != "runs/" || method != storage.RegisteredManually {
		t.Errorf("RegistrationPath(%d) = (%q, %q, %v), want runs/ manual", first, path, method, err)
	}

	r.unregister(id, "runs/")
	_, _, err := r.store.RegistrationPath(r.ctx(), id, first)
	wantIs(t, "RegistrationPath of an unregistered key", err, storage.ErrPathRecordNotFound)

	again := r.register(id, "runs/", storage.RegisterPathInput{}, at(1)).RegistrationKey
	if again == 0 || again == first || again == other {
		t.Errorf("key of runs/ registered again at the same time = %d, want one new to the record (had %d and %d)", again, first, other)
	}
	_, _, err = r.store.RegistrationPath(r.ctx(), id, first)
	wantIs(t, "RegistrationPath of the replaced key", err, storage.ErrPathRecordNotFound)
	if state := r.state(id, "runs/"); state.RegistrationKey != again {
		t.Errorf("GetMetadataState key = %d, want %d", state.RegistrationKey, again)
	}
}

// testWritesThatRegister writes metadata on a path that is not registered:
// a write of a tag, a description or attributes registers it at the
// write's time (AGENTS.md: writing direct metadata implies registration),
// and a removal of one, or a write only to a registered path, registers
// nothing. Each write that registers reports that it created the
// registration and changed its metadata.
func testWritesThatRegister(t *testing.T, s *suite) {
	for _, test := range []struct {
		name      string
		write     func(r *record, id extid.StorageID) error
		registers bool
	}{
		{"Tags", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{Tags: tags("team", "ops")}}}, at(1))
			if err == nil && (len(results) != 1 || !results[0].Created || !results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(tags) = %s, want a new registration", format(results))
			}
			return err
		}, true},
		{"Description", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{Description: new("nightly")}}}, at(1))
			if err == nil && (len(results) != 1 || !results[0].Created || !results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(description) = %s, want a new registration", format(results))
			}
			return err
		}, true},
		{"Attributes", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"size": 3.0}}}}, at(1))
			if err == nil && (len(results) != 1 || !results[0].Created || !results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(attributes) = %s, want a new registration", format(results))
			}
			return err
		}, true},
		{"RegisterOnlyIfRegistered", func(r *record, id extid.StorageID) error {
			state := r.register(id, "runs", storage.RegisterPathInput{Tags: tags("team", "ops"), OnlyIfRegistered: true}, at(1))
			if state.Registration != nil || state.RegistrationKey != 0 {
				r.t.Errorf("an OnlyIfRegistered write answered %s, want no registration", format(state))
			}
			return nil
		}, false},
		{"RemoveTagsOnlyIfRegistered", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{RemoveTags: []string{"team"}, OnlyIfRegistered: true}}}, at(1))
			if err == nil && (len(results) != 1 || results[0].Created || results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(remove tags) = %s, want unchanged", format(results))
			}
			return err
		}, false},
		{"ClearDescriptionOnlyIfRegistered", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{ClearDescription: true, OnlyIfRegistered: true}}}, at(1))
			if err == nil && (len(results) != 1 || results[0].Created || results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(clear description) = %s, want unchanged", format(results))
			}
			return err
		}, false},
		{"RemoveAttributesOnlyIfRegistered", func(r *record, id extid.StorageID) error {
			results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{{Path: "runs", Input: storage.RegisterPathInput{RemoveAttributes: []string{"size"}, OnlyIfRegistered: true}}}, at(1))
			if err == nil && (len(results) != 1 || results[0].Created || results[0].MetadataChanged) {
				r.t.Errorf("ApplyRegistrationsAtomically(remove attributes) = %s, want unchanged", format(results))
			}
			return err
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			if err := test.write(r, id); err != nil {
				t.Fatalf("write = %v", err)
			}

			got, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), "runs")
			if !test.registers {
				wantIs(t, "GetRegisteredPath", err, storage.ErrPathRecordNotFound)
				return
			}
			if err != nil || !got.RegisteredAt.Equal(at(1)) || got.RegistrationMethod != storage.RegisteredManually {
				t.Errorf("GetRegisteredPath = (%s, %v), want registered manually at %v", format(got), err, at(1))
			}
		})
	}
}

// testRegistrationBatch applies a batch of writes, each in a transaction
// of its own (storage.PathRepository.ApplyRegistrations): one result per
// write in order, a write that fails sets only its own Err with a zero
// State and the later writes are made, and a result's State is the path as
// read after the whole batch, so that it holds a tag a later write set
// above it.
func testRegistrationBatch(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "kept", storage.RegisterPathInput{}, at(1))

	results, err := r.store.ApplyRegistrations(r.ctx(), id, []storage.RegistrationWrite{
		{Path: "runs/one"},
		{Path: "broken", Input: storage.RegisterPathInput{Description: new("lost"), Tags: tags("team", "lost"), Attributes: invalidAttribute}},
		{Path: "kept"},
		{Path: "runs", Input: storage.RegisterPathInput{Tags: tags("team", "ops")}},
	}, at(2))
	if err != nil {
		t.Fatalf("ApplyRegistrations = %v", err)
	}
	if len(results) != 4 {
		t.Fatalf("ApplyRegistrations = %d results, want 4", len(results))
	}

	for index, want := range []struct {
		created bool
		failed  bool
	}{{created: true}, {failed: true}, {}, {created: true}} {
		result := results[index]
		if (result.Err != nil) != want.failed || result.Created != want.created {
			t.Errorf("result %d = %s (err %v), want created %t, failed %t", index, format(result), result.Err, want.created, want.failed)
		}
		if want.failed && !same(result.State, storage.MetadataState{}) {
			t.Errorf("failed result %d State = %s, want zero", index, format(result.State))
		}
		if !want.failed && result.State.RegistrationKey == 0 {
			t.Errorf("result %d has no key", index)
		}
	}
	inherited := results[0].State.Tags
	if len(inherited) != 1 || inherited[0] != (storage.TagRecord{Path: "runs", Key: "team", Value: "ops"}) {
		t.Errorf("runs/one's receipt tags = %s, want the tag the later write set on runs", format(inherited))
	}
	if got := r.registered(id, "runs/one", "broken", "kept", "runs"); !same(got, []string{"runs/one", "kept", "runs"}) {
		t.Errorf("registered after the batch = %q, want every path but the failed one", got)
	}
	if left, err := r.store.ListTagsForPaths(r.ctx(), id.Owner(), []string{"broken"}); err != nil || len(left) != 0 {
		t.Errorf("tags of the failed write = (%s, %v), want none", format(left), err)
	}
}

// testAtomicRegistrationBatch applies a batch of writes in one transaction
// (storage.PathRepository.ApplyRegistrationsAtomically): a failed write
// rolls back them all and is a *storage.RegistrationWriteError naming it,
// with no results; otherwise each result's State is its path as the
// transaction read it after the writes, also for a write that wrote
// nothing.
func testAtomicRegistrationBatch(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	held := r.everything()

	results, err := r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{
		{Path: "runs/one"},
		{Path: "runs/two"},
		{Path: "broken", Input: storage.RegisterPathInput{Attributes: invalidAttribute}},
	}, at(1))
	var failed *storage.RegistrationWriteError
	if !errors.As(err, &failed) || failed.Index != 2 || results != nil {
		t.Errorf("failed ApplyRegistrationsAtomically = (%s, %v), want the error of write 2 and no results", format(results), err)
	}
	if got := r.registered(id, "runs/one", "runs/two", "broken"); len(got) != 0 {
		t.Errorf("registered after a failed batch = %q, want none", got)
	}
	wantHeld(t, "after the refusal", r.everything(), held)

	results, err = r.store.ApplyRegistrationsAtomically(r.ctx(), id, []storage.RegistrationWrite{
		{Path: "runs/one"},
		{Path: "absent", Input: storage.RegisterPathInput{Tags: tags("team", "ops"), OnlyIfRegistered: true}},
		{Path: "runs", Input: storage.RegisterPathInput{Tags: tags("team", "ops")}},
	}, at(2))
	if err != nil || len(results) != 3 {
		t.Fatalf("ApplyRegistrationsAtomically = (%s, %v), want 3 results", format(results), err)
	}
	if !results[0].Created || results[0].State.RegistrationKey == 0 || len(results[0].State.Tags) != 1 {
		t.Errorf("result 0 = %s, want created with the tag the later write set above it", format(results[0]))
	}
	if results[1].Created || results[1].State.Registration != nil || results[1].State.RegistrationKey != 0 {
		t.Errorf("result 1 = %s, want nothing written and no registration", format(results[1]))
	}
	if got := r.registered(id, "runs/one", "absent", "runs"); !same(got, []string{"runs/one", "runs"}) {
		t.Errorf("registered after the batch = %q", got)
	}
}

// testUnregister unregisters paths (storage.PathRepository.UnregisterPath):
// a path with a description, tags or attributes is refused with
// storage.ErrPathHasMetadata and its state unless force is set, answer is
// shown the state before the delete and its refusal deletes nothing, and
// the paths under the one unregistered stay registered.
func testUnregister(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		input  storage.RegisterPathInput
		force  bool
		refuse bool
		want   error
	}{
		{name: "Bare"},
		{name: "Tags", input: storage.RegisterPathInput{Tags: tags("team", "ops")}, want: storage.ErrPathHasMetadata},
		{name: "Description", input: storage.RegisterPathInput{Description: new("nightly")}, want: storage.ErrPathHasMetadata},
		{name: "Attributes", input: storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"size": 3.0}}, want: storage.ErrPathHasMetadata},
		{name: "Forced", input: storage.RegisterPathInput{Tags: tags("team", "ops")}, force: true},
		{name: "AnswerRefuses", refuse: true, want: errRefused},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", new("disk"))
			r.register(id, "runs", test.input, at(1))
			r.register(id, "runs/one", storage.RegisterPathInput{}, at(1))
			before := r.state(id, "runs")
			held := r.everything()

			var answered *storage.MetadataState
			state, err := r.store.UnregisterPath(r.ctx(), storage.NamedStorage{ID: id, Slug: "disk"}, "runs", test.force, func(state storage.MetadataState) error {
				answered = &state
				if test.refuse {
					return errRefused
				}
				return nil
			})

			if test.want != nil {
				wantIs(t, "UnregisterPath", err, test.want)
				if test.want == storage.ErrPathHasMetadata && (answered != nil || !same(state, before)) {
					t.Errorf("refused UnregisterPath = %s, answered %t; want the path's state %s and no answer", format(state), answered != nil, format(before))
				}
				if got := r.registered(id, "runs", "runs/one"); len(got) != 2 {
					t.Errorf("registered after a refusal = %q, want both", got)
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				return
			}
			if err != nil {
				t.Fatalf("UnregisterPath = %v", err)
			}
			if answered == nil || !same(*answered, before) || !same(state, before) {
				t.Errorf("UnregisterPath = %s, answer shown %s, want both %s", format(state), format(answered), format(before))
			}
			if got := r.registered(id, "runs", "runs/one"); !same(got, []string{"runs/one"}) {
				t.Errorf("registered after UnregisterPath = %q, want runs/one alone", got)
			}
			if after := r.state(id, "runs"); after.Registration != nil || len(after.Tags) != 0 {
				t.Errorf("GetMetadataState after UnregisterPath = %s, want nothing left on the path", format(after))
			}
		})
	}
}

// testRelink relinks a registered path and those under it to another path
// (storage.PathRepository.RelinkPath): check is shown the sources in path
// order and its refusal writes nothing, a target registered already is a
// *storage.PathAlreadyRegisteredError, and otherwise each source is
// registered anew at its target, at now, with its description, tags and
// attributes and a new key but no observation, and is unregistered where
// it was.
func testRelink(t *testing.T, s *suite) {
	for _, test := range []struct {
		name   string
		target bool
		refuse bool
	}{
		{name: "Moved"},
		{name: "CheckRefuses", refuse: true},
		{name: "TargetRegistered", target: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", new("disk"))
			old := r.register(id, "old", storage.RegisterPathInput{
				Tags:        tags("team", "ops"),
				Description: new("nightly"),
				Attributes:  map[string]storage.AttributeValue{"size": 3},
			}, at(1))
			oldOne := r.register(id, "old/one", storage.RegisterPathInput{}, at(1))
			r.observe(id, "old", observed(observation.KindSymlink, 1))
			if test.target {
				r.register(id, "new/one", storage.RegisterPathInput{}, at(1))
			}
			named := storage.NamedStorage{ID: id}
			held := r.everything()

			sources, err := r.store.RelinkSources(r.ctx(), named, "old")
			wantSources := []storage.RelinkSource{{Path: "old"}, {Path: "old/one"}}
			if err != nil || !same(sources, wantSources) {
				t.Errorf("RelinkSources = (%s, %v), want %s", format(sources), err, format(wantSources))
			}

			var shown []storage.RelinkSource
			moved, err := r.store.RelinkPath(r.ctx(), named, []storage.RelinkMove{{From: "old", To: "new"}, {From: "old/one", To: "new/one"}}, at(2), func(sources []storage.RelinkSource) error {
				shown = sources
				if test.refuse {
					return errRefused
				}
				return nil
			})
			wantSame(t, "check shown", shown, wantSources)

			switch {
			case test.refuse:
				wantIs(t, "RelinkPath", err, errRefused)
			case test.target:
				var registered *storage.PathAlreadyRegisteredError
				if !errors.As(err, &registered) {
					t.Errorf("RelinkPath onto a registered path = %v, want a PathAlreadyRegisteredError", err)
				}
			case err != nil:
				t.Fatalf("RelinkPath = %v", err)
			}
			if test.refuse || test.target {
				if got := r.registered(id, "old", "old/one", "new"); !same(got, []string{"old", "old/one"}) {
					t.Errorf("registered after a refusal = %q, want the sources alone", got)
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				return
			}

			if len(moved) != 2 || moved[0].From != "old" || moved[1].From != "old/one" {
				t.Fatalf("RelinkPath = %s, want old and old/one moved in order", format(moved))
			}
			if got := r.registered(id, "old", "old/one", "new", "new/one"); !same(got, []string{"new", "new/one"}) {
				t.Errorf("registered after RelinkPath = %q, want the targets alone", got)
			}
			for index, move := range []struct {
				to   string
				from storage.MetadataState
			}{{"new", old}, {"new/one", oldOne}} {
				now := r.state(id, move.to)
				wantSame(t, "RelinkPath answer for "+move.to, moved[index].State, now)
				record := now.Registration
				if record == nil || !record.RegisteredAt.Equal(at(2)) || now.RegistrationKey == 0 || now.RegistrationKey == move.from.RegistrationKey {
					t.Errorf("%s after RelinkPath = %s, want registered anew at %v with a new key", move.to, format(now), at(2))
					continue
				}
				wantSame(t, move.to+" description", record.Description, move.from.Registration.Description)
				wantSame(t, move.to+" attributes", record.Attributes, move.from.Registration.Attributes)
				if record.Observation != nil {
					t.Errorf("%s after RelinkPath has the observation %s, want none", move.to, format(record.Observation))
				}
			}
			wantSame(t, "new tags", r.state(id, "new").Tags, []storage.TagRecord{{Path: "new", Key: "team", Value: "ops"}})
		})
	}
}

// testNearestAncestor reads the nearest registered path above a path
// (NearestRegisteredAncestor): by whole components in a Filesystem, and by
// the prefixes that end in "/" in a Bucket, the root when no other is.
func testNearestAncestor(t *testing.T, s *suite) {
	for _, test := range []struct {
		kind       extid.Type
		registered []string
		path       string
		want       string
	}{
		{extid.Filesystem, []string{"a", "a/b"}, "a/b/c", "a/b"},
		{extid.Filesystem, []string{"a", "a/b/c"}, "a/b/c", "a"},
		{extid.Filesystem, []string{"a/b"}, "a/bc/d", ""},
		{extid.Filesystem, nil, "a", ""},
		{extid.Bucket, []string{"a/", "a/b/"}, "a/b/c", "a/b/"},
		{extid.Bucket, []string{"a/b"}, "a/b/c", ""},
		{extid.Bucket, []string{"a/"}, "a/", ""},
		{extid.Bucket, []string{"a/"}, "a/b/", "a/"},
	} {
		t.Run(string(test.kind)+"/"+test.path, func(t *testing.T) {
			r := newRecord(t, s)
			id := r.addFilesystem("file:///mnt/a", nil)
			if test.kind == extid.Bucket {
				id = r.addBucket(r.gcsBucket("lake", "lake"))
			}
			for _, path := range test.registered {
				r.register(id, path, storage.RegisterPathInput{}, at(1))
			}

			got, err := r.store.NearestRegisteredAncestor(r.ctx(), id.Owner(), test.path)
			if err != nil || got != test.want {
				t.Errorf("%s with %q: NearestRegisteredAncestor(%q) = (%q, %v), want %q", test.kind, test.registered, test.path, got, err, test.want)
			}
		})
	}
}

// testListRegistrations reads the registrations of a set of paths
// (ListRegistrationsForPaths): each registered one with what was written
// on it, and nothing for one that is not. Their order is not stated.
func testListRegistrations(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "b", storage.RegisterPathInput{Description: new("second")}, at(1))
	r.register(id, "A", storage.RegisterPathInput{Attributes: map[string]storage.AttributeValue{"size": 3, "owner": "ana"}}, at(2))
	r.observe(id, "b", subtree(observation.KindDirectory, 3, 2, 9, nil, 1))

	listed, err := r.store.ListRegistrationsForPaths(r.ctx(), id, []string{"b", "absent", "A"})
	if err != nil {
		t.Fatalf("ListRegistrationsForPaths = %v", err)
	}
	want := []storage.PathRecord{
		{StorageID: id.Owner(), Path: "b", RegisteredAt: at(1), UpdatedAt: at(1), Description: new("second"), Observation: r.observation(id, "b"), RegistrationMethod: storage.RegisteredManually},
		{StorageID: id.Owner(), Path: "A", RegisteredAt: at(2), UpdatedAt: at(2), Attributes: map[string]storage.AttributeValue{"size": json.Number("3"), "owner": "ana"}, RegistrationMethod: storage.RegisteredManually},
	}
	wantSameSet(t, "ListRegistrationsForPaths", listed, want, func(record storage.PathRecord) string { return record.Path })
	for _, record := range want {
		got, err := r.store.GetRegisteredPath(r.ctx(), id.Owner(), record.Path)
		if err != nil {
			t.Fatalf("GetRegisteredPath = %v", err)
		}
		wantSame(t, "GetRegisteredPath", got, record)
	}
}
