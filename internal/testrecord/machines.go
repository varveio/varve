// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// machineRules are the rules of the record's machines
// (storage.MachineRepository and the server's machine reads).
var machineRules = []rule{
	{"ReadsOfNone", testMachineReadsOfNone, core},
	{"OwnMachineCreated", testOwnMachineCreated, skippable},
	{"ReadsAgree", testMachineReadsAgree, core},
	{"Update", testMachineUpdate, core},
}

// testMachineReadsOfNone reads machines from a record that has none: the
// record's own machine is nil and no error (server.Store), and a machine
// named by ID or slug is storage.ErrMachineNotFound.
func testMachineReadsOfNone(t *testing.T, s *suite) {
	r := newRecord(t, s)
	unknown := extid.Payload{'m', 99}

	r.wantNoOwnMachine("of an empty record")
	machines, err := r.store.ListMachines(r.ctx())
	wantNone(t, "ListMachines", machines, err)
	_, err = r.store.GetMachineByID(r.ctx(), unknown)
	wantIs(t, "GetMachineByID", err, storage.ErrMachineNotFound)
	_, err = r.store.GetMachineBySlug(r.ctx(), "nowhere")
	wantIs(t, "GetMachineBySlug", err, storage.ErrMachineNotFound)
	_, err = r.store.UpdateMachine(r.ctx(), unknown, storage.MachineUpdate{Slug: new("renamed")}, at(1))
	wantIs(t, "UpdateMachine", err, storage.ErrMachineNotFound)
}

// testOwnMachineCreated creates the record's own machine by each write that
// creates it when the record has none (storage.OwnMachine), and refuses,
// writing nothing, an own machine with no name or with a name the write's
// own slug takes (storage.MachineNameRequiredError).
func testOwnMachineCreated(t *testing.T, s *suite) {
	s.needs(t, NoOwnMachine)
	nameless := storage.OwnMachine{ID: host.ID}
	for _, test := range []struct {
		name  string
		write func(r *record) error
		// refused is the name the refusal carries, nil when it names
		// none; the zero value for a write that is not refused.
		refused  *string
		refusal  bool
		wantDisk int64
	}{
		{
			name: "AddFilesystem",
			write: func(r *record) error {
				_, err := r.store.AddFilesystem(r.ctx(), r.filesystemAddition("file:///mnt/a", nil))
				return err
			},
			wantDisk: 1,
		},
		{
			name: "UpdateRecordMachine",
			write: func(r *record) error {
				_, err := r.store.UpdateRecordMachine(r.ctx(), host, storage.MachineUpdate{}, base)
				return err
			},
		},
		{
			name: "AddFilesystemWithoutName",
			write: func(r *record) error {
				addition := r.filesystemAddition("file:///mnt/a", nil)
				addition.Own = nameless
				_, err := r.store.AddFilesystem(r.ctx(), addition)
				return err
			},
			refusal: true,
		},
		{
			name: "UpdateRecordMachineWithoutName",
			write: func(r *record) error {
				_, err := r.store.UpdateRecordMachine(r.ctx(), nameless, storage.MachineUpdate{}, base)
				return err
			},
			refusal: true,
		},
		{
			name: "AddFilesystemWhoseSlugIsTheName",
			write: func(r *record) error {
				_, err := r.store.AddFilesystem(r.ctx(), r.filesystemAddition("file:///mnt/a", new(host.Name)))
				return err
			},
			refused: new(host.Name),
			refusal: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			held := r.everything()
			err := test.write(r)

			if test.refusal {
				var required *storage.MachineNameRequiredError
				if !errors.As(err, &required) || !same(required.Name, test.refused) {
					t.Errorf("write = %v, want a name required naming %s", err, format(test.refused))
				}
				r.wantNoOwnMachine("after a refusal")
				filesystems, err := r.store.ListFilesystems(r.ctx())
				if len(filesystems) != 0 || err != nil {
					t.Errorf("ListFilesystems after a refusal = (%s, %v), want none", format(filesystems), err)
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				return
			}

			if err != nil {
				t.Fatalf("write = %v", err)
			}
			machine, err := r.store.GetRecordMachine(r.ctx())
			if err != nil {
				t.Fatalf("GetRecordMachine = %v", err)
			}
			if machine == nil || machine.ID != host.ID || machine.Name != host.Name || machine.FilesystemCount != test.wantDisk {
				t.Errorf("GetRecordMachine = %s, want %v named %q with %d Filesystems", format(machine), host.ID, host.Name, test.wantDisk)
			}
		})
	}
}

// testMachineReadsAgree reads host by each read and finds the same machine, as
// it was created and updated, its times to the microsecond. A
// Filesystem added after the update is counted and leaves the update time,
// which only a change of the machine's slug, description or tags moves
// (Machine in the HTTP contract). host is the record's own machine, and in
// a store with NoOwnMachine the record still has none.
//
// That a machine's slug is its Name, which GetMachineBySlug finds it by,
// and that MachineRecord.Slug is nil, is current behavior, not stated in
// the contract.
func testMachineReadsAgree(t *testing.T, s *suite) {
	r := newRecord(t, s)
	r.addFilesystem("file:///mnt/a", nil)
	if _, err := r.store.UpdateMachine(r.ctx(), host.ID, storage.MachineUpdate{
		SetDescription: true,
		Description:    new("rack 4"),
		Tags:           map[string]*string{"team": new("ops")},
	}, at(1)); err != nil {
		t.Fatalf("UpdateMachine = %v", err)
	}
	later := r.filesystemAddition("file:///mnt/b", nil)
	later.Record.CreatedAt, later.Record.UpdatedAt, later.Now = at(2), at(2), at(2)
	if _, err := r.store.AddFilesystem(r.ctx(), later); err != nil {
		t.Fatalf("AddFilesystem after the update = %v", err)
	}
	want := storage.MachineRecord{
		ID:              host.ID,
		Name:            host.Name,
		Description:     new("rack 4"),
		Tags:            map[string]string{"team": "ops"},
		FilesystemCount: 2,
		CreatedAt:       base,
		UpdatedAt:       at(1),
	}

	if s.lacking(NoOwnMachine) {
		r.wantNoOwnMachine("of a record with a machine")
	} else {
		own, err := r.store.GetRecordMachine(r.ctx())
		if err != nil || own == nil {
			t.Fatalf("GetRecordMachine = (%s, %v)", format(own), err)
		}
		wantSame(t, "GetRecordMachine", *own, want)
	}
	byID, err := r.store.GetMachineByID(r.ctx(), host.ID)
	if err != nil {
		t.Fatalf("GetMachineByID = %v", err)
	}
	wantSame(t, "GetMachineByID", byID, want)
	bySlug, err := r.store.GetMachineBySlug(r.ctx(), host.Name)
	if err != nil {
		t.Fatalf("GetMachineBySlug = %v", err)
	}
	wantSame(t, "GetMachineBySlug", bySlug, want)
	listed, err := r.store.ListMachines(r.ctx())
	if err != nil {
		t.Fatalf("ListMachines = %v", err)
	}
	wantSame(t, "ListMachines", listed, []storage.MachineRecord{want})
}

// testMachineUpdate applies each kind of machine update to a machine given
// a description and tags first, and reads what it left
// (storage.MachineUpdate): a new slug renames the machine, a slug another
// resource holds is a *storage.SlugConflictError that changes nothing, a
// description is set, replaced and removed, and tags are set, removed one
// by one, leaving each other key as it is, and cleared. An update that
// changes nothing keeps the update time and a change takes now as it.
//
// That a write that changes nothing keeps the update time is current
// behavior, not stated in the contract.
func testMachineUpdate(t *testing.T, s *suite) {
	for _, test := range []struct {
		name    string
		updates []storage.MachineUpdate
		// want is the machine after the updates, from the one the setup
		// left.
		want func(storage.MachineRecord) storage.MachineRecord
		// conflict is the slug the last update is refused for.
		conflict string
	}{
		{
			name:    "NothingChanges",
			updates: []storage.MachineUpdate{{Slug: new(host.Name)}, {}, {SetDescription: true, Description: new("rack 4")}, {Tags: map[string]*string{"team": new("ops")}}},
			want:    func(m storage.MachineRecord) storage.MachineRecord { return m },
		},
		{
			name:    "Rename",
			updates: []storage.MachineUpdate{{Slug: new("renamed")}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Name, m.UpdatedAt = "renamed", at(2)
				return m
			},
		},
		{
			name:     "RenameToAStorageSlug",
			updates:  []storage.MachineUpdate{{Slug: new("disk")}},
			want:     func(m storage.MachineRecord) storage.MachineRecord { return m },
			conflict: "disk",
		},
		{
			name:    "ReplaceDescription",
			updates: []storage.MachineUpdate{{SetDescription: true, Description: new("rack 5")}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Description, m.UpdatedAt = new("rack 5"), at(2)
				return m
			},
		},
		{
			name:    "RemoveDescription",
			updates: []storage.MachineUpdate{{SetDescription: true}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Description, m.UpdatedAt = nil, at(2)
				return m
			},
		},
		{
			name:    "SetAndRemoveTags",
			updates: []storage.MachineUpdate{{Tags: map[string]*string{"team": nil, "site": new("lab")}}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Tags, m.UpdatedAt = map[string]string{"site": "lab"}, at(2)
				return m
			},
		},
		{
			name:    "RemoveOneOfTwoTags",
			updates: []storage.MachineUpdate{{Tags: map[string]*string{"site": new("lab")}}, {Tags: map[string]*string{"team": nil}}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Tags, m.UpdatedAt = map[string]string{"site": "lab"}, at(2)
				return m
			},
		},
		{
			name:    "ClearTags",
			updates: []storage.MachineUpdate{{ClearTags: true}},
			want: func(m storage.MachineRecord) storage.MachineRecord {
				m.Tags, m.UpdatedAt = nil, at(2)
				return m
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			disk := r.addFilesystem("file:///mnt/a", new("disk"))
			before, err := r.store.UpdateMachine(r.ctx(), host.ID, storage.MachineUpdate{
				SetDescription: true,
				Description:    new("rack 4"),
				Tags:           map[string]*string{"team": new("ops")},
			}, at(1))
			if err != nil {
				t.Fatalf("UpdateMachine of the setup = %v", err)
			}
			wantSame(t, "UpdateMachine of the setup", before, storage.MachineRecord{
				ID:              host.ID,
				Name:            host.Name,
				Description:     new("rack 4"),
				Tags:            map[string]string{"team": "ops"},
				FilesystemCount: 1,
				CreatedAt:       base,
				UpdatedAt:       at(1),
			})

			want := test.want(before)
			for index, update := range test.updates {
				last := index == len(test.updates)-1
				var held snapshot
				if last && test.conflict != "" {
					held = r.everything()
				}
				answered, err := r.store.UpdateMachine(r.ctx(), host.ID, update, at(2))
				switch {
				case last && test.conflict != "":
					wantSlugConflict(t, "UpdateMachine", err, test.conflict, disk.ID)
					wantHeld(t, "after the refusal", r.everything(), held)
				case err != nil:
					t.Fatalf("UpdateMachine %d = %v", index, err)
				case last:
					wantSame(t, "UpdateMachine", answered, want)
				}
			}
			read, err := r.store.GetMachineByID(r.ctx(), host.ID)
			if err != nil {
				t.Fatalf("GetMachineByID = %v", err)
			}
			wantSame(t, "GetMachineByID", read, want)
		})
	}
}
