// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// lookDisk is the disk of a Filesystem whose look at a path a test
// decides. It records each path looked at, in order, and answers look's
// spelling and error, or the path as given when look is nil or answers ""
// with no error. Any other read of the disk fails the test.
type lookDisk struct {
	t      *testing.T
	looked []string
	look   func(path string) (string, error)
}

func (disk *lookDisk) LookAtPath(_ context.Context, _, path string) (string, error) {
	disk.looked = append(disk.looked, path)
	if disk.look == nil {
		return path, nil
	}
	spelling, err := disk.look(path)
	if spelling == "" && err == nil {
		return path, nil
	}
	return spelling, err
}

func (disk *lookDisk) InspectFilesystem(string) (storage.FilesystemRegistration, error) {
	disk.t.Error("the disk was inspected")
	return storage.FilesystemRegistration{}, errors.New("not read")
}

func (disk *lookDisk) SameDirectory(storage.FilesystemRegistration, string) bool {
	disk.t.Error("a directory was compared")
	return false
}

// lookingService is a service whose disk is disk and whose clock reads
// *now, over a record with one Filesystem on this machine, added on a
// temporary folder by another service; it answers the record's store
// and the Filesystem's ID.
func lookingService(t *testing.T, disk *lookDisk, now *time.Time) (*storage.Service, *storesqlite.Store, extid.StorageID) {
	t.Helper()
	adder := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	added, err := adder.AddFilesystem(context.Background(), storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	store := storeOf(t, adder)
	service := teststorage.New(store, storage.Machine{Files: disk}, storage.Readers{}, func() time.Time { return *now }, nil)

	return service, store, added.Resource.ID()
}

// symlinkAndFoldedLook stands for a disk on which latest is a symbolic
// link, refused as the local disk's look refuses it, and that ignores
// case, spelling atlas Atlas.
func symlinkAndFoldedLook(path string) (string, error) {
	switch {
	case path == "latest" || strings.HasPrefix(path, "latest/"):
		return "", apierr.New(apierr.CodeInvalidPath, "the path is a symbolic link or passes through one", map[string]any{"path": path})
	case strings.EqualFold(path, "atlas"):
		return "Atlas", nil
	}
	return "", nil
}

// written is what a test compares of a storage.PathWrite.
type written struct {
	Path      string
	Created   bool
	Changed   bool
	StateRead bool
}

// TestAWriteLooksAtAPathItWouldRegister writes to a Filesystem whose disk
// has a symbolic link at latest and spells atlas Atlas. A write that would
// register a path with no row looks at it: the look's refusal refuses the
// write, and its spelling is the path stored, so another spelling of a
// registered folder is a repeat. A write that registers nothing, or edits
// a registered path, looks at nothing.
func TestAWriteLooksAtAPathItWouldRegister(t *testing.T) {
	project, draft := "atlas", "draft"
	set := storage.PathPatch{Tags: map[string]*string{"project": &project}}
	remove := storage.PathPatch{Tags: map[string]*string{"stage": nil}}
	for _, test := range []struct {
		name       string
		registered string
		create     bool
		path       string
		patch      storage.PathPatch
		refused    apierr.Code
		want       written
		tags       int
		looked     []string
	}{
		{name: "CreateRefusedByTheLook", create: true, path: "latest", refused: apierr.CodeInvalidPath, looked: []string{"latest"}},
		{name: "CreateBelowRefusedByTheLook", create: true, path: "latest/result.txt", refused: apierr.CodeInvalidPath, looked: []string{"latest/result.txt"}},
		{name: "PatchThatSetsRefusedByTheLook", path: "latest", patch: set, refused: apierr.CodeInvalidPath, looked: []string{"latest"}},
		{name: "PatchThatOnlyRemovesLooksAtNothing", path: "latest", patch: remove, want: written{Path: "latest", StateRead: true}, looked: nil},
		{name: "EditOfARegisteredPathLooksAtNothing", registered: "latest", path: "latest", patch: remove, want: written{Path: "latest", Changed: true, StateRead: true}, looked: nil},
		{name: "RepeatOfARegisteredPathLooksAtNothing", registered: "latest", create: true, path: "latest", want: written{Path: "latest", StateRead: true}, tags: 1, looked: nil},
		{name: "CreateStoresTheDisksSpelling", create: true, path: "atlas", want: written{Path: "Atlas", Created: true, Changed: true, StateRead: true}, looked: []string{"atlas"}},
		{name: "CreateByAnotherSpellingIsARepeat", registered: "Atlas", create: true, path: "ATLAS", want: written{Path: "Atlas", StateRead: true}, tags: 1, looked: []string{"ATLAS"}},
		{name: "PatchByAnotherSpellingEditsTheFolder", registered: "Atlas", path: "atlas", patch: set, want: written{Path: "Atlas", Changed: true, StateRead: true}, tags: 2, looked: []string{"atlas"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
			disk := &lookDisk{t: t, look: symlinkAndFoldedLook}
			service, store, id := lookingService(t, disk, &now)
			if test.registered != "" {
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: test.registered, Input: storage.RegisterPathInput{Tags: map[string]string{"stage": draft}}}}, now); err != nil {
					t.Fatal(err)
				}
			}

			write := service.UpdatePath
			if test.create {
				write = service.CreatePath
			}
			result, err := write(ctx, id, test.path, test.patch)

			if !slices.Equal(disk.looked, test.looked) {
				t.Errorf("looked at %q, want %q", disk.looked, test.looked)
			}
			if test.refused != "" {
				assertCode(t, err, test.refused)
				if state, err := store.GetMetadataState(ctx, id.Owner(), test.path); err != nil || state.Registration != nil {
					t.Fatalf("%s after the refusal = (%+v, %v), want it not registered", test.path, state.Registration, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := (written{Path: result.Path, Created: result.Created, Changed: result.Changed, StateRead: result.StateRead}); got != test.want {
				t.Errorf("write = %+v, want %+v", got, test.want)
			}
			if registered := result.State.Registration != nil; registered != (test.want.Created || test.registered != "") {
				t.Errorf("answered registration %+v, want one only for a path registered", result.State.Registration)
			}
			if len(result.State.Tags) != test.tags {
				t.Errorf("answered tags %+v, want %d", result.State.Tags, test.tags)
			}
		})
	}
}

// TestRemovingAWholeMemberKeepsVarveKeys removes every tag and every
// attribute of a path that also holds keys Varve wrote, then does it
// again, each time previewed by a dry run first. The keys Varve wrote stay
// and do not refuse the patch; the first removal changes the path and the
// second, which finds only Varve's keys, changes nothing, as its preview
// says.
func TestRemovingAWholeMemberKeepsVarveKeys(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	service, store, id := lookingService(t, &lookDisk{t: t}, &now)
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{
		Path: "atlas",
		Input: storage.RegisterPathInput{
			Tags:       map[string]string{"project": "atlas", "varve.contents": "inventories"},
			Attributes: map[string]storage.AttributeValue{"seed": 7.0, "varve.inventory_id": "inv_x"},
		},
	}}, now); err != nil {
		t.Fatal(err)
	}

	clear := storage.PathPatch{RemoveTags: true, RemoveAttributes: true}
	for _, want := range []storage.PathBatchStatus{storage.PathBatchUpdated, storage.PathBatchUnchanged} {
		preview, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{DryRun: true, Items: []storage.PathBatchItem{{Path: "atlas", Patch: clear}}})
		if err != nil || len(preview) != 1 || preview[0].Status != want {
			t.Fatalf("preview = (%+v, %v), want %s", preview, err, want)
		}

		cleared, err := service.UpdatePath(ctx, id, "atlas", clear)
		if err != nil {
			t.Fatal(err)
		}
		if cleared.Changed != (want == storage.PathBatchUpdated) {
			t.Errorf("removal changed %t, want %t as previewed %s", cleared.Changed, !cleared.Changed, want)
		}
		tags := []string{}
		for _, tag := range cleared.State.Tags {
			tags = append(tags, tag.Key+"="+tag.Value)
		}
		if !slices.Equal(tags, []string{"varve.contents=inventories"}) || len(cleared.State.Registration.Attributes) != 1 || cleared.State.Registration.Attributes["varve.inventory_id"] != "inv_x" {
			t.Errorf("after removing every member: tags %q, attributes %v; want Varve's keys alone", tags, cleared.State.Registration.Attributes)
		}
	}
}

// committedStore is the record's store, which runs committed once after
// its first atomic write that commits, before the write's caller sees
// the result.
type committedStore struct {
	*storesqlite.Store
	committed func(ctx context.Context)
}

func (store *committedStore) ApplyRegistrationsAtomically(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	results, err := store.Store.ApplyRegistrationsAtomically(ctx, id, writes, now)
	if committed := store.committed; err == nil && committed != nil {
		store.committed = nil
		committed(ctx)
	}
	return results, err
}

// TestAPatchThatOnlyRemovesAnswersWhatItsTransactionSaw removes a tag from
// a path that is not registered; another call registers the path with
// that tag after the patch commits and before it answers. The patch wrote
// nothing, and answers the null registration its transaction saw, not the
// other call's.
func TestAPatchThatOnlyRemovesAnswersWhatItsTransactionSaw(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	_, store, id := lookingService(t, &lookDisk{t: t}, &now)
	committed := &committedStore{Store: store, committed: func(ctx context.Context) {
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "atlas", Input: storage.RegisterPathInput{Tags: map[string]string{"team": "blue"}}}}, now); err != nil {
			t.Errorf("register = %v", err)
		}
	}}
	service := teststorage.New(committed, storage.Machine{Files: &lookDisk{t: t}}, storage.Readers{}, func() time.Time { return now }, nil)

	removed, err := service.UpdatePath(ctx, id, "atlas", storage.PathPatch{Tags: map[string]*string{"team": nil}})
	if err != nil {
		t.Fatal(err)
	}
	if removed.Created || removed.Changed || !removed.StateRead || removed.State.Registration != nil || len(removed.State.Tags) != 0 {
		t.Fatalf("patch = %+v, want nothing written and the null registration its transaction read", removed)
	}
	if stored, err := store.GetMetadataState(ctx, id.Owner(), "atlas"); err != nil || stored.Registration == nil {
		t.Fatalf("stored = (%+v, %v), want the other call's registration", stored.Registration, err)
	}
}

// TestCreatePathKeepsUTF8Description validates through CreatePath and
// cleanDescription that non-ASCII UTF-8 and literal U+FFFD are accepted and
// stored intact.
func TestCreatePathKeepsUTF8Description(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	service, store, id := lookingService(t, &lookDisk{t: t}, &now)
	const description = "café 茶\uFFFD"

	write, err := service.CreatePath(ctx, id, "a", storage.PathPatch{Description: new(description)})
	if err != nil {
		t.Fatalf("CreatePath = %v", err)
	}
	if write.State.Registration == nil || write.State.Registration.Description == nil || *write.State.Registration.Description != description {
		t.Errorf("write registration = %+v, want description %q", write.State.Registration, description)
	}
	stored, err := store.GetRegisteredPath(ctx, id.Owner(), "a")
	if err != nil || stored.Description == nil || *stored.Description != description {
		t.Errorf("stored = (%+v, %v), want description %q", stored, err, description)
	}
}
