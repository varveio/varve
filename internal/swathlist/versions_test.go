// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin || windows

package swathlist

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/refresh"
	swathlocal "github.com/varveio/swath/source/local"
)

// listedInventory is a managed inventory as the lister leaves it: a run
// folder that swath listed source into, and beside it the owner and
// supervisor locks and one attempt's report and log.
type listedInventory struct {
	inventories string
	files       InventoryFiles
	source      string
}

func newListedInventory(t *testing.T) listedInventory {
	t.Helper()
	base := testDir(t)
	inventory := listedInventory{
		inventories: filepath.Join(base, "inventories"),
		source:      filepath.Join(base, "source"),
	}
	inventory.files = NewInventoryFiles(inventory.inventories, "fs_one", "inv_one")
	for _, name := range []string{"a/one", "a/two", "b/three"} {
		writeTestFile(t, filepath.Join(inventory.source, name), name)
	}
	for _, path := range []string{inventory.files.OwnerPath(), inventory.files.SupervisorPath(), inventory.files.ReportPath(1), inventory.files.LogPath(1)} {
		writeTestFile(t, path, "")
	}

	_, err := swath.List(t.Context(), swath.ListOptions{Source: inventory.source, Output: inventory.files.Folder(), Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return inventory
}

// writeVersion writes, with swath's refresh, a version of the inventory
// in which a/ is listed again, after a new file there.
func (inventory listedInventory) writeVersion(t *testing.T) error {
	t.Helper()
	_, err := inventory.prepareVersion(t)
	return err
}

func (inventory listedInventory) prepareVersion(t *testing.T) (refresh.Result, error) {
	t.Helper()
	writeTestFile(t, filepath.Join(inventory.source, "a", "new"), "new")
	manifest, err := os.ReadFile(filepath.Join(inventory.files.Folder(), manifestName))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(manifest)

	directory, err := os.Open(inventory.source)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	source, err := swathlocal.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	return refresh.Prepare(t.Context(), refresh.Request{
		Source:             source,
		DatasetDir:         inventory.files.Folder(),
		BaseManifestSHA256: hex.EncodeToString(digest[:]),
		Prefix:             []byte("a/"),
	})
}

// lockWaitObserver returns an onLockWait callback and the channel receiving
// each lock operation an owner lock is about to wait for (sharedLockWait,
// exclusiveLockWait).
func lockWaitObserver() (func(int), <-chan int) {
	waits := make(chan int, 4)
	return func(how int) { waits <- how }, waits
}

// await is the next value of ch, or a failure naming what never came: a
// barrier that never engages fails the test rather than hanging it.
func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(30 * time.Second):
		t.Fatalf("%s never came", what)
		panic("unreachable")
	}
}

// TestRemoveInventoryFilesRemovesARefreshedInventory removes an inventory
// that a refresh wrote a version into: nothing of it is left, and its
// folder is gone.
func TestRemoveInventoryFilesRemovesARefreshedInventory(t *testing.T) {
	inventory := newListedInventory(t)
	listed := testTree(t, inventory.files.Folder())
	if err := inventory.writeVersion(t); err != nil {
		t.Fatal(err)
	}
	if versioned := testTree(t, inventory.files.Folder()); len(versioned) <= len(listed) {
		t.Fatalf("the run folder after the version = %q, want more than the listing's %q", versioned, listed)
	}

	if err := RemoveInventoryFiles(t.Context(), inventory.files, 1); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, inventory.inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}

// TestRemoveInventoryFilesRemovesAnInventoryNeverRefreshed removes a real
// listing that no refresh wrote into, as before versions: all of it.
func TestRemoveInventoryFilesRemovesAnInventoryNeverRefreshed(t *testing.T) {
	inventory := newListedInventory(t)

	if err := RemoveInventoryFiles(t.Context(), inventory.files, 1); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, inventory.inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}

// TestRemoveInventoryFilesRemovesAnInventoryMissingAPart removes a
// refreshed inventory after a part named by its first manifest was lost.
func TestRemoveInventoryFilesRemovesAnInventoryMissingAPart(t *testing.T) {
	inventory := newListedInventory(t)
	if err := inventory.writeVersion(t); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(inventory.files.Folder(), "data", "part-00000.parquet")
	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}

	if err := RemoveInventoryFiles(t.Context(), inventory.files, 1); err != nil {
		t.Fatalf("remove inventory with a missing part: %v", err)
	}
	if got := testTree(t, inventory.inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}

// TestRemoveInventoryFilesKeepsEverythingWhenVersionsStay makes the
// removal of the versions fail: the error says so, and every file of the
// inventory stays as it was.
func TestRemoveInventoryFilesKeepsEverythingWhenVersionsStay(t *testing.T) {
	inventory := newListedInventory(t)
	if err := inventory.writeVersion(t); err != nil {
		t.Fatal(err)
	}
	before := testTree(t, inventory.inventories)
	failed := errors.New("the disk refused")
	ops := cleanupOps{prune: func(context.Context, *os.Root, []string) error { return failed }}

	if err := ops.removeInventoryFiles(t.Context(), inventory.files, 1); !errors.Is(err, failed) {
		t.Fatalf("removal = %v, want the versions' failure", err)
	}
	if after := testTree(t, inventory.inventories); !slices.Equal(after, before) {
		t.Fatalf("left after the failed removal = %q, want all of %q", after, before)
	}
}

// TestRemoveInventoryFilesWaitsForAVersionBeingWritten starts a removal
// while a refresh holds the inventory's versions: the removal waits, the
// refresh writes its version into the folder as it was, and the removal
// then removes that version with the rest.
func TestRemoveInventoryFilesWaitsForAVersionBeingWritten(t *testing.T) {
	inventory := newListedInventory(t)
	onWait, waits := lockWaitObserver()
	held, err := lockVersions(t.Context(), inventory.files.Folder(), onWait)
	if err != nil {
		t.Fatal(err)
	}
	if how := await(t, waits, "the refresh's lock"); how != sharedLockWait {
		t.Fatalf("the refresh waited for lock %d, want shared", how)
	}
	var writing atomic.Bool
	writing.Store(true)
	ops := cleanupOps{
		onLockWait: onWait,
		prune: func(ctx context.Context, dir *os.Root, keep []string) error {
			if writing.Load() {
				t.Error("the versions were pruned while a refresh was writing one")
			}
			return refresh.PruneIn(ctx, dir, keep)
		},
	}

	removed := make(chan error, 1)
	go func() { removed <- ops.removeInventoryFiles(context.Background(), inventory.files, 1) }()
	if how := await(t, waits, "the removal's wait"); how != exclusiveLockWait {
		t.Fatalf("the removal waited for lock %d, want exclusive", how)
	}
	if err := inventory.writeVersion(t); err != nil {
		t.Fatalf("the version written while the removal waits: %v", err)
	}
	writing.Store(false)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}

	if err := await(t, removed, "the end of the removal"); err != nil {
		t.Fatal(err)
	}
	if got := testTree(t, inventory.inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}

// TestRemoveInventoryFilesRefusesAReplacedRun checks that cleanup leaves
// another listing alone when the run directory changes during the lock wait.
func TestRemoveInventoryFilesRefusesAReplacedRun(t *testing.T) {
	inventory := newListedInventory(t)
	other := newListedInventory(t)
	version, err := other.prepareVersion(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := refresh.SetCurrent(t.Context(), other.files.Folder(), version.ManifestSHA256, ""); err != nil {
		t.Fatal(err)
	}
	before := testTree(t, other.files.Folder())

	onWait, waits := lockWaitObserver()
	held, err := lockVersions(t.Context(), inventory.files.Folder(), onWait)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if held != nil {
			_ = held.Close()
		}
	}()
	if how := await(t, waits, "the refresh's lock"); how != sharedLockWait {
		t.Fatalf("the refresh waited for lock %d, want shared", how)
	}

	removed := make(chan error, 1)
	go func() {
		removed <- (cleanupOps{onLockWait: onWait}).removeInventoryFiles(t.Context(), inventory.files, 1)
	}()
	if how := await(t, waits, "the removal's wait"); how != exclusiveLockWait {
		t.Fatalf("the removal waited for lock %d, want exclusive", how)
	}
	folder := inventory.files.Folder()
	if err := os.Rename(folder, folder+".held"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other.files.Folder(), folder); err != nil {
		t.Fatal(err)
	}
	closeErr := held.Close()
	held = nil
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	removeErr := await(t, removed, "the end of the removal")
	if got, err := refresh.Current(t.Context(), folder); err != nil || got != version.ManifestSHA256 {
		t.Errorf("replacement CURRENT = %q, %v; want %q", got, err, version.ManifestSHA256)
	}
	if after, err := os.Stat(folder); err != nil || !after.IsDir() {
		t.Errorf("replacement listing directory was lost: %v", err)
	} else if after := testTree(t, folder); !slices.Equal(after, before) {
		t.Errorf("replacement listing tree = %q, want %q", after, before)
	}
	if !errors.Is(removeErr, errNotOwnFolder) {
		t.Errorf("removal = %v, want the changed directory refused", removeErr)
	}
}

func TestPruneVersionsUsesHeldRunAfterSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot rename a directory held open by os.Root")
	}
	inventory := newListedInventory(t)
	folder := inventory.files.Folder()
	version, err := inventory.prepareVersion(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := refresh.SetCurrent(t.Context(), folder, version.ManifestSHA256, ""); err != nil {
		t.Fatal(err)
	}

	// Both directories must accept the same expected CURRENT digest.
	replacement := filepath.Join(filepath.Dir(folder), "replacement")
	if err := os.CopyFS(replacement, os.DirFS(folder)); err != nil {
		t.Fatal(err)
	}
	before := testTree(t, replacement)
	contents := make(map[string][]byte)
	for _, name := range before {
		if strings.HasSuffix(name, "/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(replacement, name))
		if err != nil {
			t.Fatal(err)
		}
		contents[name] = data
	}

	storage, err := os.OpenRoot(filepath.Dir(folder))
	if err != nil {
		t.Fatal(err)
	}
	defer storage.Close()
	run, err := storage.OpenRoot(filepath.Base(folder))
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()

	if err := os.Rename(folder, folder+".held"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, folder); err != nil {
		t.Fatal(err)
	}

	lock, err := pruneVersions(t.Context(), storage, run, inventory.files, cleanupOps{})
	if err != nil {
		t.Fatal(err)
	}
	if lock != nil {
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"CURRENT", "manifests", "patches"} {
		if _, err := run.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("held run %s: stat error = %v, want not exist", name, err)
		}
	}
	if after := testTree(t, folder); !slices.Equal(after, before) {
		t.Errorf("replacement listing tree = %q, want %q", after, before)
	}
	for name, want := range contents {
		got, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("replacement file %s changed (read error %v)", name, err)
		}
	}
}

func TestRemoveInventoryFilesKeepsReplacementAfterPruning(t *testing.T) {
	inventory := newListedInventory(t)
	replacement := newListedInventory(t)
	folder := inventory.files.Folder()
	moved := folder + ".held"
	before := testTree(t, replacement.files.Folder())

	handoff, proceed := make(chan struct{}), make(chan struct{})
	ops := cleanupOps{
		prune: func(ctx context.Context, dir *os.Root, keep []string) error {
			err := refresh.PruneIn(ctx, dir, keep)
			close(handoff)
			<-proceed
			return err
		},
	}
	removed, finished := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(finished)
		removed <- ops.removeInventoryFiles(t.Context(), inventory.files, 1)
	}()
	defer func() {
		close(proceed)
		<-finished
	}()

	await(t, handoff, "the layout cleanup handoff")
	if err := os.Rename(folder, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement.files.Folder(), folder); err != nil {
		t.Fatal(err)
	}

	// Release the handoff once and wait for cleanup before inspecting either listing.
	proceed <- struct{}{}
	removeErr := await(t, removed, "the end of the removal")
	if _, err := os.Stat(folder); err != nil {
		t.Fatalf("replacement listing was lost: %v", err)
	}
	if after := testTree(t, folder); !slices.Equal(after, before) {
		t.Errorf("replacement listing tree = %q, want %q", after, before)
	}
	if after := testTree(t, moved); len(after) != 0 {
		t.Errorf("original listing tree = %q, want empty", after)
	}
	if !errors.Is(removeErr, errNotOwnFolder) {
		t.Errorf("removal = %v, want the changed directory refused", removeErr)
	}
}

// TestLockVersionsAfterARemovalIsRefused has a refresh wait for the
// inventory's versions while a removal holds them: once the removal ends,
// the refresh is refused, and writes no version.
func TestLockVersionsAfterARemovalIsRefused(t *testing.T) {
	inventory := newListedInventory(t)
	onWait, waits := lockWaitObserver()
	pruning, proceed := make(chan struct{}, 1), make(chan struct{})
	ops := cleanupOps{
		onLockWait: onWait,
		prune: func(ctx context.Context, dir *os.Root, keep []string) error {
			pruning <- struct{}{}
			<-proceed
			return refresh.PruneIn(ctx, dir, keep)
		},
	}

	removed := make(chan error, 1)
	go func() { removed <- ops.removeInventoryFiles(context.Background(), inventory.files, 1) }()
	await(t, waits, "the removal's lock")
	await(t, pruning, "the removal's prune")
	locked := make(chan error, 1)
	go func() {
		lock, err := lockVersions(t.Context(), inventory.files.Folder(), onWait)
		if err == nil {
			err = errors.Join(errors.New("locked"), lock.Close())
		}
		locked <- err
	}()
	if how := await(t, waits, "the refresh's wait"); how != sharedLockWait {
		t.Fatalf("the refresh waited for lock %d, want shared", how)
	}
	close(proceed)

	if err := await(t, removed, "the end of the removal"); err != nil {
		t.Fatal(err)
	}
	if err := await(t, locked, "the refresh's lock"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refresh's lock after the removal: %v, want it refused as gone", err)
	}
	if got := testTree(t, inventory.inventories); !slices.Equal(got, []string{"fs_one/"}) {
		t.Fatalf("left after the removal = %q, want only the storage's folder", got)
	}
}
