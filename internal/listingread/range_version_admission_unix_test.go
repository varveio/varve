// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// oneAtATime is an admission (Options.Admit) that admits one read at a
// time, each waiting for the one before it to be released or for its
// caller's context to end, and counts the reads it holds admitted.
type oneAtATime struct {
	turn chan struct{}
	held atomic.Int32
}

func newOneAtATime() *oneAtATime {
	return &oneAtATime{turn: make(chan struct{}, 1)}
}

func (hook *oneAtATime) admit(ctx context.Context) (func(), error) {
	select {
	case hook.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	hook.held.Add(1)
	return func() {
		hook.held.Add(-1)
		<-hook.turn
	}, nil
}

// TestACaptureWaitsForTheVersionsLockWithNoAdmission arms a capture of a
// managed inventory whose owner lock a listing's process holds exclusive,
// as a worker does until it has settled the listing, through an admission
// of one read at a time. The capture waits for the lock without an
// admission, so the worker's own read is admitted; once the worker lets go
// of the lock, the capture goes on.
func TestACaptureWaitsForTheVersionsLockWithNoAdmission(t *testing.T) {
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	handle := fixtureHandle(t, files.Folder())
	handle.Managed = true
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })
	hook := newOneAtATime()
	observer := &versionObserver{
		versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}},
		inventories:   browser,
		binding:       binding,
		limits:        &settings{admission: hook.admit},
	}

	// The worker holds the owner lock exclusive.
	owner, err := os.Open(files.OwnerPath())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := syscall.Flock(int(owner.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	captured := make(chan error, 1)
	go func() {
		_, err := observer.CaptureRange(t.Context(), id, "bulk/", storage.InventoryInUse{Handle: &handle}, storage.CaptureWhole)
		captured <- err
	}()
	waitInLockVersions(t)
	if held := hook.held.Load(); held != 0 {
		t.Fatalf("the capture holds %d admissions while it waits for the versions lock, want none", held)
	}

	// The worker's read is admitted, and then it lets go of the lock.
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	release, err := hook.admit(ctx)
	if err != nil {
		t.Fatalf("the worker's read while the capture waits = %v, want it admitted", err)
	}
	release()
	if err := syscall.Flock(int(owner.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-captured:
		if err != nil {
			t.Fatalf("capture = %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the capture did not go on once the lock was let go")
	}
	observer.disarm()
	if held := hook.held.Load(); held != 0 {
		t.Errorf("%d admissions held once the capture was dropped, want none", held)
	}
}

// waitInLockVersions waits until a goroutine waits in
// swathlist.LockVersions.
func waitInLockVersions(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	buffer := make([]byte, 1<<20)
	for !strings.Contains(string(buffer[:runtime.Stack(buffer, true)]), "swathlist.LockVersions") {
		if time.Now().After(deadline) {
			t.Fatal("no goroutine waits for the versions lock")
		}
		runtime.Gosched()
	}
}

// TestACaptureOfAReceivedInventoryIsAdmitted arms the capture of a received
// inventory through an admission of one read at a time. The capture is admitted
// once, holds its admission while it is armed, and gives it back once dropped.
func TestACaptureOfAReceivedInventoryIsAdmitted(t *testing.T) {
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	handle := fixtureHandle(t, files.Folder())
	handle.Received = true
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })
	hook := newOneAtATime()
	var asked atomic.Int32
	observer := &versionObserver{
		versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}},
		inventories:   browser,
		binding:       binding,
		limits: &settings{admission: func(ctx context.Context) (func(), error) {
			asked.Add(1)
			return hook.admit(ctx)
		}},
	}

	captured, err := observer.CaptureRange(t.Context(), id, "bulk/", storage.InventoryInUse{Handle: &handle}, storage.CaptureFolder)
	if err != nil || !captured {
		t.Fatalf("capture = (%t, %v), declined: %v; want it armed", captured, err, observer.declined)
	}
	if asked.Load() != 1 || hook.held.Load() != 1 {
		t.Fatalf("the armed capture was asked %d admissions and holds %d, want 1 and 1", asked.Load(), hook.held.Load())
	}
	observer.disarm()
	if held := hook.held.Load(); held != 0 {
		t.Errorf("%d admissions held once the capture was dropped, want none", held)
	}
}

// endedOnArm are ranges that end ctx's request once they armed the
// capture, and record that the live observer was disarmed.
type endedOnArm struct {
	versionRanges
	end      context.CancelFunc
	disarmed *bool
}

func (ranges endedOnArm) arm(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error) {
	captured, err := ranges.versionRanges.arm(ctx, path, listed, prepare)
	*ranges.disarmed = false
	ranges.end()
	return captured, err
}

func (ranges endedOnArm) disarm() {
	*ranges.disarmed = true
	ranges.versionRanges.disarm()
}

// TestACaptureWhoseRequestEndedDisarmsTheLiveObserverWhenItsReleasePanics
// arms a capture in a request that ends as it is armed, whose admission
// panics as it is given back: the panic reaches the caller, and the live
// observer is disarmed all the same.
func TestACaptureWhoseRequestEndedDisarmsTheLiveObserverWhenItsReleasePanics(t *testing.T) {
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	handle := fixtureHandle(t, files.Folder())
	handle.Managed = true
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })

	ctx, end := context.WithCancel(t.Context())
	defer end()
	disarmed := false
	observer := &versionObserver{
		versionRanges: endedOnArm{versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}}, end: end, disarmed: &disarmed},
		inventories:   browser,
		binding:       binding,
		limits: &settings{admission: func(context.Context) (func(), error) {
			return func() { panic(admissionPanic("the host failed to take the read back")) }, nil
		}},
	}

	var captured bool
	got := panicked(func() {
		captured, err = observer.CaptureRange(ctx, id, "bulk/", storage.InventoryInUse{Handle: &handle}, storage.CaptureFolder)
	})
	if got != admissionPanic("the host failed to take the read back") {
		t.Fatalf("CaptureRange panicked with %v (it gave %t, %v, declined %v), want the admission's panic", got, captured, err, observer.declined)
	}
	if !disarmed {
		t.Fatal("the live observer is still armed after a capture whose request ended")
	}
}
