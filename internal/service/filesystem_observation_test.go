// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
	"golang.org/x/sys/unix"
)

func TestFilesystemObservationTransitionsThroughLocalClient(t *testing.T) {
	t.Run("file absent directory", func(t *testing.T) {
		fixture := newFilesystemObservationFixture(t)
		fixture.register("node")
		writeObservationFile(t, filepath.Join(fixture.root, "node"), []byte("file"))
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindFile, true, false)

		if err := os.Remove(filepath.Join(fixture.root, "node")); err != nil {
			t.Fatal(err)
		}
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindAbsent, false, false)

		mustObservationMkdir(t, filepath.Join(fixture.root, "node"))
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindDirectory, false, true)
	})

	t.Run("directory absent file", func(t *testing.T) {
		fixture := newFilesystemObservationFixture(t)
		fixture.register("node")
		mustObservationMkdir(t, filepath.Join(fixture.root, "node"))
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindDirectory, false, true)

		if err := os.Remove(filepath.Join(fixture.root, "node")); err != nil {
			t.Fatal(err)
		}
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindAbsent, false, false)

		writeObservationFile(t, filepath.Join(fixture.root, "node"), nil)
		fixture.refresh("node")
		fixture.assertObservation("node", observation.KindFile, true, false)
	})
}

func TestFilesystemObservationDistinguishesEmptyKindsThroughLocalClient(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	for _, path := range []string{"zero", "empty", "absent"} {
		fixture.register(path)
	}
	writeObservationFile(t, filepath.Join(fixture.root, "zero"), nil)
	mustObservationMkdir(t, filepath.Join(fixture.root, "empty"))

	for _, path := range []string{"zero", "empty", "absent"} {
		fixture.refresh(path)
	}
	zero := fixture.assertObservation("zero", observation.KindFile, true, false)
	empty := fixture.assertObservation("empty", observation.KindDirectory, false, true)
	fixture.assertObservation("absent", observation.KindAbsent, false, false)
	if zero.Observation.Exact.Bytes != 0 || empty.Observation.Stats.Count != 0 {
		t.Fatalf("empty facts = zero %#v, directory %#v", zero.Observation, empty.Observation)
	}
}

func TestFilesystemObservationPublishesSymlinkThenFIFOThroughLocalClient(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	fixture.register("node")
	testtemp.Symlink(t, "outside", filepath.Join(fixture.root, "node"))
	fixture.refresh("node")
	fixture.assertObservation("node", observation.KindSymlink, false, false)

	if err := os.Remove(filepath.Join(fixture.root, "node")); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(fixture.root, "node"), 0o600); err != nil {
		t.Skipf("FIFO unsupported by test host: %v", err)
	}
	fixture.refresh("node")
	fixture.assertObservation("node", observation.KindOther, false, false)
}

func TestFilesystemObservationCascadesNonDirectoryToRegisteredDescendants(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	mustObservationMkdir(t, filepath.Join(fixture.root, "parent"))
	mustObservationMkdir(t, filepath.Join(fixture.root, "parent", "child"))
	fixture.register("parent")
	fixture.register("parent/child")
	fixture.refresh("parent")
	fixture.assertObservation("parent", observation.KindDirectory, false, true)
	fixture.assertObservation("parent/child", observation.KindDirectory, false, true)
	beforeParentGeneration := fixture.generation("parent")
	beforeChildGeneration := fixture.generation("parent/child")

	if err := os.Remove(filepath.Join(fixture.root, "parent", "child")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(fixture.root, "parent")); err != nil {
		t.Fatal(err)
	}
	writeObservationFile(t, filepath.Join(fixture.root, "parent"), []byte("now a file"))
	response := fixture.refresh("parent")
	if response.UpdatedCount != 2 || response.UnchangedCount != 0 {
		t.Fatalf("cascade response = %#v", response)
	}
	fixture.assertObservation("parent", observation.KindFile, true, false)
	fixture.assertObservation("parent/child", observation.KindAbsent, false, false)
	parentGeneration := fixture.generation("parent")
	childGeneration := fixture.generation("parent/child")
	if parentGeneration != beforeParentGeneration+1 || childGeneration != beforeChildGeneration+1 || parentGeneration != childGeneration {
		t.Fatalf("cascade generations = parent %d→%d, child %d→%d", beforeParentGeneration, parentGeneration, beforeChildGeneration, childGeneration)
	}
}

func TestFilesystemObservationCascadesSymlinkToRegisteredDescendantsWithoutFollowing(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	mustObservationMkdir(t, filepath.Join(fixture.root, "parent"))
	mustObservationMkdir(t, filepath.Join(fixture.root, "parent", "child"))
	fixture.register("parent")
	fixture.register("parent/child")
	fixture.refresh("parent")
	fixture.assertObservation("parent/child", observation.KindDirectory, false, true)
	beforeParentGeneration := fixture.generation("parent")
	beforeChildGeneration := fixture.generation("parent/child")

	if err := os.Remove(filepath.Join(fixture.root, "parent", "child")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(fixture.root, "parent")); err != nil {
		t.Fatal(err)
	}
	outside := fixture.t.TempDir()
	mustObservationMkdir(t, filepath.Join(outside, "child"))
	testtemp.Symlink(t, outside, filepath.Join(fixture.root, "parent"))

	response := fixture.refresh("parent")
	if response.UpdatedCount != 2 || response.UnchangedCount != 0 {
		t.Fatalf("cascade response = %#v", response)
	}
	fixture.assertObservation("parent", observation.KindSymlink, false, false)
	fixture.assertObservation("parent/child", observation.KindAbsent, false, false)
	parentGeneration := fixture.generation("parent")
	childGeneration := fixture.generation("parent/child")
	if parentGeneration != beforeParentGeneration+1 || childGeneration != beforeChildGeneration+1 || parentGeneration != childGeneration {
		t.Fatalf("cascade generations = parent %d→%d, child %d→%d", beforeParentGeneration, parentGeneration, beforeChildGeneration, childGeneration)
	}
}

func TestFilesystemRootUnavailableFailsWithoutObservationChanges(t *testing.T) {
	fixture := newFilesystemObservationFixture(t)
	fixture.register("node")
	mustObservationMkdir(t, filepath.Join(fixture.root, "node"))
	fixture.refresh("node")
	beforeRoot := fixture.readRecord("").Observation
	beforeNode := fixture.readRecord("node").Observation

	moved := fixture.root + "-unavailable"
	if err := os.Rename(fixture.root, moved); err != nil {
		t.Fatal(err)
	}
	live := storage.EntrySourceLive
	_, err := fixture.record.backend.Refresher.RefreshPath(context.Background(), fixture.id, "node", storage.PathRefreshRequest{Source: &live})
	if !swathtest.HasCode(err, apierr.CodeStorageUnreachable) {
		t.Fatalf("refresh under an unavailable root error = %v, want STORAGE_UNREACHABLE", err)
	}
	if after := fixture.readRecord("").Observation; !reflect.DeepEqual(after, beforeRoot) {
		t.Fatalf("root observation changed: before %#v after %#v", beforeRoot, after)
	}
	if after := fixture.readRecord("node").Observation; !reflect.DeepEqual(after, beforeNode) {
		t.Fatalf("child observation changed: before %#v after %#v", beforeNode, after)
	}
}

func TestFilesystemEntriesUseOneNoFollowKindDecision(t *testing.T) {
	t.Run("unobserved path uses one no-follow kind decision", func(t *testing.T) {
		fixture := newFilesystemObservationFixture(t)
		mustObservationMkdir(t, filepath.Join(fixture.root, "directory"))
		writeObservationFile(t, filepath.Join(fixture.root, "file"), nil)

		listed, err := fixture.entries("directory")
		if err != nil || listed.Source != storage.EntrySourceLive || len(listed.Items) != 0 {
			t.Fatalf("unobserved directory listing = (%#v, %v)", listed, err)
		}
		_, err = fixture.entries("file")
		assertFilesystemObservationCode(t, err, apierr.CodeInvalidPath)
		_, err = fixture.entries("absent")
		assertFilesystemObservationCode(t, err, apierr.CodeInvalidPath)
	})
}

type filesystemObservationFixture struct {
	t      *testing.T
	root   string
	id     extid.StorageID
	record *v1Record
	store  *storesqlite.Store
}

func newFilesystemObservationFixture(t *testing.T) filesystemObservationFixture {
	t.Helper()
	root := t.TempDir()
	record := openV1Record(t)

	slug := "fixture"
	created, err := record.AddStorage(context.Background(), apiv1.CreateStorageRequest{Kind: apiv1.StorageKindFilesystem, Settings: swathtest.NewStorageSettings(apiv1.NewFilesystem{Path: root}), Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created.Storage)
	store, err := storesqlite.Open(context.Background(), record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close observation reader: %v", err)
		}
	})

	return filesystemObservationFixture{t: t, root: root, id: id, record: record, store: store}
}

// register registers path without a first observation.
func (fixture filesystemObservationFixture) register(path string) {
	fixture.t.Helper()
	if _, err := fixture.record.Register(context.Background(), fixture.id.String(), apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
		fixture.t.Fatalf("register %q: %v", path, err)
	}
}

// refresh reads path, below the root, live.
func (fixture filesystemObservationFixture) refresh(path string) apiv1.RefreshResult {
	fixture.t.Helper()
	live := apiv1.SourceLive
	response, err := fixture.record.Refresh(context.Background(), fixture.id.String(), path, apiv1.RefreshRequest{Source: &live})
	if err != nil {
		fixture.t.Fatalf("refresh %q: %v", path, err)
	}

	return response
}

// entries lists one level of the Filesystem live.
func (fixture filesystemObservationFixture) entries(path string) (explore.EntryPage, error) {
	live := storage.EntrySourceLive
	return fixture.record.backend.Explore.ListEntries(context.Background(), fixture.id, path, explore.EntriesRequest{Source: &live, Limit: 100})
}

func (fixture filesystemObservationFixture) readRecord(path string) storage.PathRecord {
	fixture.t.Helper()
	record, err := fixture.store.GetRegisteredPath(context.Background(), fixture.id.Owner(), path)
	if err != nil {
		fixture.t.Fatalf("read %q: %v", path, err)
	}

	return record
}

func (fixture filesystemObservationFixture) generation(path string) int64 {
	fixture.t.Helper()
	claim, err := fixture.store.ClaimRegistrationObservation(context.Background(), fixture.id, path, 0, true)
	if err != nil {
		fixture.t.Fatalf("read generation %q: %v", path, err)
	}

	return claim.Generation
}

func (fixture filesystemObservationFixture) assertObservation(path string, kind observation.Kind, exact, stats bool) storage.PathRecord {
	fixture.t.Helper()
	record := fixture.readRecord(path)
	if record.Observation == nil || record.Observation.Kind != kind || (record.Observation.Exact != nil) != exact || (record.Observation.Stats != nil) != stats {
		fixture.t.Fatalf("observation %q = %#v, want kind %q exact=%t stats=%t", path, record.Observation, kind, exact, stats)
	}

	return record
}

func writeObservationFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustObservationMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func assertFilesystemObservationCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}
