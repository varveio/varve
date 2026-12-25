// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// admissionPanic is the value an admission's release panics with.
type admissionPanic string

// lockedInventory is the folder of an inventory with its owner lock file,
// as a listing kept in the record has, which LockVersions takes shared.
func lockedInventory(t *testing.T) (folder, owner string) {
	t.Helper()
	folder = filepath.Join(t.TempDir(), "inv_locked")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	owner = folder + ".owner"
	if err := os.WriteFile(owner, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return folder, owner
}

// lockAvailable reports whether the owner lock at owner can be taken
// exclusive at once, as a removal of the inventory's files takes it.
func lockAvailable(t *testing.T, owner string) bool {
	t.Helper()
	file, err := os.Open(owner)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false
	}
	return syscall.Flock(int(file.Fd()), syscall.LOCK_UN) == nil
}

// TestACaptureLetsGoOfItsVersionsWhenItsAdmissionPanics opens a capture
// whose lease cannot be acquired and whose admission panics as it is given
// back: the panic reaches the caller with its value, and the inventory's
// versions are let go of, so a removal can take its owner lock.
func TestACaptureLetsGoOfItsVersionsWhenItsAdmissionPanics(t *testing.T) {
	folder, owner := lockedInventory(t)
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	browser := &inventoryBrowser{open: map[string]*inventoryEntry{}, closed: true}
	limits := &settings{admission: storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		return ctx, func() { panic(admissionPanic("the host failed to take the read back")) }, nil
	})}
	observer := &versionObserver{inventories: browser, limits: limits, binding: binding}
	inventory := storage.InventoryInUse{Handle: &storage.InventoryHandleRecord{Managed: true, Location: folder}}

	got := panicked(func() {
		_, _ = observer.openCapture(t.Context(), extid.StorageID{Type: extid.Filesystem}, "data", inventory, storage.CaptureFolder)
	})
	if got != admissionPanic("the host failed to take the read back") {
		t.Fatalf("openCapture panicked with %v, want the admission's panic", got)
	}
	if !lockAvailable(t, owner) {
		t.Fatal("the inventory's owner lock is still held after the capture failed")
	}
}

// TestACaptureReleasedAfterAPanicLetsGoOfItsVersions releases a capture
// that holds the inventory's versions and whose reader panics as it
// closes, twice: each release panics with the reader's value, the
// admission is given back once, and the owner lock is free after the
// first.
func TestACaptureReleasedAfterAPanicLetsGoOfItsVersions(t *testing.T) {
	folder, owner := lockedInventory(t)
	versions, err := swathlist.LockVersions(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	if lockAvailable(t, owner) {
		t.Fatal("the owner lock is free while the capture holds the versions")
	}
	admitted := 0
	capture := &versionCapture{listed: panickingInventory{}, versions: versions, admission: sync.OnceFunc(func() { admitted++ })}

	for range 2 {
		if got := panicked(capture.release); got != "the listing failed to close" {
			t.Fatalf("release panicked with %v, want the reader's panic", got)
		}
		if admitted != 1 || !lockAvailable(t, owner) {
			t.Fatalf("after release: admission given back %d times, owner lock free %t; want once and free", admitted, lockAvailable(t, owner))
		}
	}
}

// disarmedRanges records that the live observer was disarmed.
type disarmedRanges struct {
	versionRanges
	disarmed *bool
}

func (ranges disarmedRanges) disarm() { *ranges.disarmed = true }

// TestDisarmAfterAPanickingReleaseDropsTheCapture disarms an observer
// whose armed capture panics as it is released: the panic reaches the
// caller, and the observer holds no capture and its live observer is
// disarmed.
func TestDisarmAfterAPanickingReleaseDropsTheCapture(t *testing.T) {
	disarmed := false
	observer := &versionObserver{versionRanges: disarmedRanges{disarmed: &disarmed}, armed: &versionCapture{listed: panickingInventory{}, admission: func() {}}}
	if got := panicked(observer.disarm); got != "the listing failed to close" {
		t.Fatalf("disarm panicked with %v, want the reader's panic", got)
	}
	if observer.armed != nil || !disarmed {
		t.Fatalf("after disarm: armed %v, live observer disarmed %t; want none and disarmed", observer.armed, disarmed)
	}
}
