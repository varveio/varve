// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func taken(context.Context, storage.InventoryOrigin) error { return nil }

func openTo(drops *dropoff.DropOffs, of extid.StorageID, handle string) (storage.DropOff, error) {
	return drops.Open(context.Background(), storage.DropOffOpening{Storage: of, Handle: handle, Check: taken})
}

// mustOpen opens a drop-off of lake for its commit.
func mustOpen(t *testing.T, drops *dropoff.DropOffs, handle string) storage.DropOff {
	t.Helper()
	held, err := openTo(drops, lake, handle)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	return held
}

func wantContent(t *testing.T, held storage.DropOff, name, want string) {
	t.Helper()
	file, err := held.OpenFile(name)
	if err != nil {
		t.Fatalf("OpenFile %s = %v", name, err)
	}
	content, err := io.ReadAll(file)
	if err := errors.Join(err, file.Close()); err != nil || string(content) != want {
		t.Fatalf("%s = %q, %v, want %q", name, content, err, want)
	}
}

func TestOpenGivesWhatWasPut(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	uploaded, written := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.ServerFolder)
	mustPut(t, drops, uploaded.Handle, "data/a", "1")
	if err := os.WriteFile(filepath.Join(written.PutAt, "a"), []byte("2"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		handle, name, content string
		most                  int64
	}{{uploaded.Handle, "data/a", "1", 100}, {written.Handle, "a", "2", 1000}} {
		held := mustOpen(t, home.serve(t), test.handle)
		if held.Origin() != storage.OriginClient || held.MaxBytes() != test.most {
			t.Errorf("origin %s, at most %d bytes, want client and %d", held.Origin(), held.MaxBytes(), test.most)
		}
		wantContent(t, held, test.name, test.content)
		if _, err := held.OpenFile("none"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("OpenFile of no file = %v", err)
		}
		held.Close()
	}
}

// TestOpenRefusals verifies Open checks handle validity before Check and
// concurrency limits.
func TestOpenRefusals(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	if _, err := openTo(drops, lake, "none"); err == nil {
		t.Fatal("a handle is taken where none was issued")
	}
	open, expired := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.Upload)
	other := reserve(t, drops, disk, dropoff.Upload)
	held := mustOpen(t, drops, open.Handle)
	defer held.Close()
	unread := func(context.Context, storage.InventoryOrigin) error {
		t.Error("the storage is asked before the handle is checked")
		return nil
	}
	refuses := func(_ context.Context, origin storage.InventoryOrigin) error {
		if origin != storage.OriginClient {
			t.Errorf("origin = %s, want client", origin)
		}
		return errStorageGone
	}
	for _, test := range []struct {
		name, handle string
		check        func(context.Context, storage.InventoryOrigin) error
		want         refusal
	}{
		{"no such handle", "none", unread, badHandle},
		{"another storage's", other.Handle, unread, badHandle},
		{"what the storage takes", open.Handle, refuses, storageGone},
		{"held already", open.Handle, taken, busy},
	} {
		_, err := drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: test.handle, Check: test.check})
		t.Run(test.name, func(t *testing.T) { wantRefusal(t, err, test.want) })
	}
	home.clock.pass(24 * time.Hour)
	_, err := drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: expired.Handle, Check: unread})
	wantRefusal(t, err, badHandle)
}

// TestAnUploadDuringACommit verifies uploads and commits mutually exclude each
// other on the same drop-off.
func TestAnUploadDuringACommit(t *testing.T) {
	home := newHome(t)
	drops, other := home.serve(t), home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	held := mustOpen(t, other, made.Handle)
	_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "a", Body: unread{t}, Check: there})
	wantRefusal(t, err, busy)
	held.Close()

	under := startUpload(t, drops, made.Handle, "a", "11", there)
	_, err = openTo(other, lake, made.Handle)
	wantRefusal(t, err, busy)
	if err := under.finish(); err != nil {
		t.Fatal(err)
	}
	held = mustOpen(t, other, made.Handle)
	wantContent(t, held, "a", "11")
	held.Close()
}

// TestTwoCommitsOfOneHandle verifies an un-ended commit leaves the drop-off
// intact while End removes its handle and triggers file deletion on Close.
func TestTwoCommitsOfOneHandle(t *testing.T) {
	home := newHome(t)
	drops, other := home.serve(t), home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	first := mustOpen(t, drops, made.Handle)
	_, err := openTo(other, lake, made.Handle)
	wantRefusal(t, err, busy)
	first.Close()
	dropoff.WaitCleanups(drops)

	second := mustOpen(t, other, made.Handle)
	wantContent(t, second, "a", "1")
	if err := second.End(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err = openTo(drops, lake, made.Handle)
	wantRefusal(t, err, badHandle)
	_, err = put(t, drops, made.Handle, "b", "2")
	wantRefusal(t, err, badHandle)
	home.wantFiles(t, map[string]string{"a": "1"})
	second.Close()
	dropoff.WaitCleanups(other)
	home.wantFiles(t, map[string]string{})
}

// TestTwoCommitsRunAtOnce enforces the concurrent commit limit across
// instances.
func TestTwoCommitsRunAtOnce(t *testing.T) {
	home := newHome(t)
	one, other := home.serve(t), home.serve(t)
	var handles []string
	for range 3 {
		handles = append(handles, reserve(t, one, lake, dropoff.Upload).Handle)
	}
	first, second := mustOpen(t, one, handles[0]), mustOpen(t, other, handles[1])
	_, err := openTo(one, lake, handles[2])
	wantRefusal(t, err, busy)
	mustPut(t, one, handles[2], "a", "1")
	first.Close()
	third := mustOpen(t, other, handles[2])
	third.Close()
	second.Close()
}

// TestAHandleExpiresDuringACommit verifies cleanup leaves an expired drop-off
// alone while its commit holds it.
func TestAHandleExpiresDuringACommit(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	held := mustOpen(t, drops, made.Handle)
	home.clock.pass(24 * time.Hour)
	if err := home.serve(t).Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantContent(t, held, "a", "1")
	if err := held.Reserve(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if err := held.End(t.Context()); err != nil {
		t.Fatal(err)
	}
	held.Close()
	dropoff.WaitCleanups(drops)
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("the drop-off is still there: %q", left)
	}
}

func TestAStorageIsRemovedDuringACommit(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.ServerFolder)
	if err := os.WriteFile(filepath.Join(made.PutAt, "a"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	held := mustOpen(t, drops, made.Handle)
	if err := home.serve(t).RemoveStorage(t.Context(), lake); err != nil {
		t.Fatal(err)
	}
	wantContent(t, held, "a", "1")
	_, err := openTo(drops, lake, made.Handle)
	wantRefusal(t, err, badHandle)
	held.Close()
	dropoff.WaitCleanups(drops)
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("the drop-off is still there: %q", left)
	}
}

// TestACleanupGoesByTheRecordToo cleans drop-offs whose listings were already
// recorded once no commit holds them.
func TestACleanupGoesByTheRecordToo(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	recorded, open := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, recorded.Handle, "a", "1")
	mustPut(t, drops, open.Handle, "b", "2")
	held := mustOpen(t, drops, recorded.Handle)
	sum := sha256.Sum256([]byte(recorded.Handle))
	home.recorded[hex.EncodeToString(sum[:])] = true
	if err := home.serve(t).Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantContent(t, held, "a", "1")
	held.Close()
	dropoff.WaitCleanups(drops)
	home.wantFiles(t, map[string]string{"b": "2"})
}

// TestCleanReleasesLockDuringOver verifies Clean does not hold the global
// folder lock while querying Options.Over.
func TestCleanReleasesLockDuringOver(t *testing.T) {
	home := newHome(t)
	home.limits.LockWait = 50 * time.Millisecond
	drops := home.serve(t)
	recorded := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, recorded.Handle, "a", "1")
	targetKey := storage.CommitKey(recorded.Handle)

	entered, release := make(chan struct{}), make(chan struct{})
	cleaner := dropoff.NewLimited(dropoff.Options{
		Folder: home.folder,
		Offers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: 100}},
		Now:    home.clock.now,
		Over: func(_ context.Context, _ extid.StorageID, key string) (bool, error) {
			if key == targetKey {
				close(entered)
				<-release
				return true, nil
			}
			return false, nil
		},
	}, home.limits)
	t.Cleanup(cleaner.Close)

	cleanDone := make(chan error, 1)
	go func() { cleanDone <- cleaner.Clean(context.Background()) }()

	<-entered
	// Another request must acquire the folder lock immediately while Over blocks.
	fresh, err := home.serve(t).Reserve(t.Context(), dropoff.Reservation{Storage: lake, Kind: dropoff.Upload, Origin: "client", Check: there})
	if err != nil {
		close(release)
		t.Fatalf("Reserve blocked while Clean queried Over: %v", err)
	}
	mustPut(t, drops, fresh.Handle, "b", "2")

	close(release)
	if err := <-cleanDone; err != nil {
		t.Fatalf("Clean = %v", err)
	}
	home.wantFiles(t, map[string]string{"b": "2"})
}

// TestBytesOfCopiesAreReserved counts commit copy reservations alongside
// uploaded files and recovers abandoned reservations on cleanup.
func TestBytesOfCopiesAreReserved(t *testing.T) {
	home := newHome(t)
	home.limits.HeldBytes = 100
	drops, other := home.serve(t), home.serve(t)
	uploaded, written := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.ServerFolder)
	mustPut(t, drops, uploaded.Handle, "a", strings.Repeat("x", 20))
	first, second := mustOpen(t, drops, uploaded.Handle), mustOpen(t, other, written.Handle)
	for _, test := range []struct {
		held storage.DropOff
		size int64
		fits bool
	}{
		{first, 81, false}, {first, 80, true}, {first, 50, true},
		{second, 31, false}, {second, 30, true}, {first, 51, false},
	} {
		err := test.held.Reserve(t.Context(), test.size)
		if test.fits && err != nil {
			t.Fatalf("Reserve %d = %v", test.size, err)
		}
		if !test.fits {
			wantRefusal(t, err, busy)
		}
	}
	third := reserve(t, drops, lake, dropoff.Upload)
	_, err := put(t, drops, third.Handle, "b", "1")
	wantRefusal(t, err, busy)
	second.Close()
	mustPut(t, drops, third.Handle, "b", strings.Repeat("y", 30))
	first.Close()
	dropoff.WaitCleanups(drops)
	dropoff.WaitCleanups(other)

	left := filepath.Join(home.folder, "committing-1.bytes")
	if err := os.WriteFile(left, []byte("100"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = put(t, drops, third.Handle, "c", "1")
	wantRefusal(t, err, busy)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	mustPut(t, drops, third.Handle, "c", "1")
}

// TestARecordedHandleNamesNoDropOff ends a recorded drop-off on first lookup so
// it remains closed even if the inventory is later deleted from the record.
func TestARecordedHandleNamesNoDropOff(t *testing.T) {
	for _, asked := range []string{"an upload", "a commit"} {
		t.Run(asked, func(t *testing.T) {
			home := newHome(t)
			drops := home.serve(t)
			made := reserve(t, drops, lake, dropoff.Upload)
			mustPut(t, drops, made.Handle, "a", "1")
			sum := sha256.Sum256([]byte(made.Handle))
			key := hex.EncodeToString(sum[:])
			home.recorded[key] = true
			ask := map[string]func() error{
				"an upload": func() error { _, err := put(t, drops, made.Handle, "b", "2"); return err },
				"a commit":  func() error { _, err := openTo(drops, lake, made.Handle); return err },
			}
			wantRefusal(t, ask[asked](), badHandle)
			home.recorded[key] = false
			for _, again := range ask {
				wantRefusal(t, again(), badHandle)
			}
		})
	}
}

// TestADropOffMarkedAsRecording treats a recording drop-off as busy while its
// commit runs and as over once the commit releases the lock without clearing it.
func TestADropOffMarkedAsRecording(t *testing.T) {
	for _, asked := range []string{"an upload", "a commit", "a cleanup"} {
		t.Run(asked, func(t *testing.T) {
			home := newHome(t)
			drops, other := home.serve(t), home.serve(t)
			made := reserve(t, drops, lake, dropoff.Upload)
			mustPut(t, drops, made.Handle, "a", "1")
			upload := func() error { _, err := put(t, other, made.Handle, "b", "2"); return err }
			commit := func() error { _, err := openTo(other, lake, made.Handle); return err }
			held := mustOpen(t, drops, made.Handle)
			if err := held.Recording(t.Context()); err != nil {
				t.Fatal(err)
			}
			wantRefusal(t, upload(), busy)
			wantRefusal(t, commit(), busy)
			if err := other.Clean(t.Context()); err != nil {
				t.Fatal(err)
			}
			home.wantFiles(t, map[string]string{"a": "1"})

			// Simulate a process ending without running background cleanup.
			drops.Close()
			held.Close()
			switch asked {
			case "an upload":
				wantRefusal(t, upload(), badHandle)
			case "a commit":
				wantRefusal(t, commit(), badHandle)
			}
			if err := other.Clean(t.Context()); err != nil {
				t.Fatal(err)
			}
			home.wantFiles(t, map[string]string{})
			wantRefusal(t, upload(), badHandle)
			wantRefusal(t, commit(), badHandle)
		})
	}
}

// TestADropOffThatWasNotRecorded verifies NotRecorded restores a drop-off for
// subsequent cleanup and commits.
func TestADropOffThatWasNotRecorded(t *testing.T) {
	home := newHome(t)
	drops, other := home.serve(t), home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	for range 2 {
		held := mustOpen(t, drops, made.Handle)
		if err := errors.Join(held.Recording(t.Context()), held.NotRecorded(t.Context())); err != nil {
			t.Fatal(err)
		}
		held.Close()
		if err := other.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	held := mustOpen(t, other, made.Handle)
	defer held.Close()
	wantContent(t, held, "a", "1")
}

func TestOpenFileFollowsNoLink(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.ServerFolder)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "a"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"a": filepath.Join(outside, "a"), "data": outside} {
		testtemp.Symlink(t, target, filepath.Join(made.PutAt, name))
	}
	held := mustOpen(t, drops, made.Handle)
	defer held.Close()
	wantLink := func(name string) {
		t.Helper()
		if _, err := held.OpenFile(name); !errors.Is(err, localfs.ErrNotRegularFile) {
			t.Errorf("OpenFile %s = %v, want ErrNotRegularFile", name, err)
		}
	}
	wantLink("a")
	wantLink("data/a")

	// The client owns PutAt and may replace it with a symlink before OpenFile.
	if err := os.Rename(made.PutAt, filepath.Join(outside, "away")); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	if err := os.Symlink(outside, made.PutAt); err != nil {
		t.Fatal(err)
	}
	wantLink("a")
}

// TestPlanDropOffBindingAndHeldFiles verifies plan-token reservation rules
// (upload only, plan expiry), handle binding across Open (C5 & K1), cleanup
// lifetime, and reading through the held files directory descriptor even when
// files is renamed and replaced concurrently.
func TestPlanDropOffBindingAndHeldFiles(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	planDigest := strings.Repeat("a", 64)
	otherDigest := strings.Repeat("b", 64)
	planExpiry := home.clock.now().UTC().Truncate(time.Microsecond).Add(2 * time.Hour)

	// Only upload is offered for a plan drop-off.
	_, err := drops.Reserve(t.Context(), dropoff.Reservation{
		Storage:         lake,
		Kind:            dropoff.ServerFolder,
		PlanTokenDigest: planDigest,
		ExpiresAt:       planExpiry,
		Check:           there,
	})
	wantRefusal(t, err, refusal{code: "INVALID_REQUEST", status: 400, field: "kind", reason: "kind_not_offered"})

	made, err := drops.Reserve(t.Context(), dropoff.Reservation{
		Storage:         lake,
		Kind:            dropoff.Upload,
		PlanTokenDigest: planDigest,
		ExpiresAt:       planExpiry,
		Check:           there,
	})
	if err != nil {
		t.Fatalf("Reserve plan drop-off = %v", err)
	}
	if !made.ExpiresAt.Equal(planExpiry) {
		t.Errorf("ExpiresAt = %v, want %v", made.ExpiresAt, planExpiry)
	}
	mustPut(t, drops, made.Handle, "patch.json", "original")

	// K1: a listing commit (empty PlanTokenDigest) refuses a plan handle.
	_, err = drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: made.Handle, Check: taken})
	wantRefusal(t, err, badHandle)

	// C5: another plan digest refuses the handle, and a listing handle is
	// refused when opened with a plan digest.
	_, err = drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: made.Handle, PlanTokenDigest: otherDigest, Check: taken})
	wantRefusal(t, err, badHandle)
	listing := reserve(t, drops, lake, dropoff.Upload)
	_, err = drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: listing.Handle, PlanTokenDigest: planDigest, Check: taken})
	wantRefusal(t, err, badHandle)

	// Opening with the matching plan digest holds the verified files folder.
	held, err := drops.Open(t.Context(), storage.DropOffOpening{Storage: lake, Handle: made.Handle, PlanTokenDigest: planDigest, Check: taken})
	if err != nil {
		t.Fatalf("Open plan drop-off = %v", err)
	}
	// Clean before expiry keeps the plan drop-off; even past expiry while held
	// the files stay readable.
	home.clock.pass(3 * time.Hour)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantContent(t, held, "patch.json", "original")

	// Rename files while held and replace it with another folder holding
	// different content: OpenFile still reads through the held descriptor.
	sum := sha256.Sum256([]byte(made.Handle))
	filesPath := filepath.Join(home.folder, lake.String(), hex.EncodeToString(sum[:16]), "files")
	if err := os.Rename(filesPath, filepath.Join(t.TempDir(), "moved")); err == nil {
		if err := os.MkdirAll(filesPath, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filesPath, "patch.json"), []byte("replaced"), 0o600); err != nil {
			t.Fatal(err)
		}
		wantContent(t, held, "patch.json", "original")
	} else {
		testtemp.SkipOpenFolderRename(t, err)
	}

	held.Close()
	// After Close past expiry, Clean removes the expired plan drop-off.
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(filesPath)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("expired plan drop-off folder still exists after Clean: %v", err)
	}
}

// committedInventories answers what the record knows of a commit key.
type committedInventories func() (storage.InventoryRecord, bool, error)

func (answer committedInventories) FindCommittedInventory(context.Context, extid.StorageID, string) (storage.InventoryRecord, bool, error) {
	return answer()
}

// TestADropOffIsOverOnceItsInventoryIsComplete goes by the status of the
// inventory that a commit of the handle recorded: one on its way, or that ended
// otherwise, keeps the files for a repeat.
func TestADropOffIsOverOnceItsInventoryIsComplete(t *testing.T) {
	unreadable := errors.New("the record cannot be read")
	for _, test := range []struct {
		name   string
		status storage.InventoryStatus
		found  bool
		err    error
		over   bool
		fails  error
	}{
		{name: "no commit"},
		{name: "running", status: storage.InventoryRunning, found: true},
		{name: "interrupted", status: storage.InventoryInterrupted, found: true},
		{name: "completed", status: storage.InventoryCompleted, found: true, over: true},
		{name: "no storage", err: storage.ErrStorageNotFound, over: true},
		{name: "no answer", err: unreadable, fails: unreadable},
	} {
		t.Run(test.name, func(t *testing.T) {
			over, err := dropoff.OverByRecord(committedInventories(func() (storage.InventoryRecord, bool, error) {
				return storage.InventoryRecord{Status: test.status}, test.found, test.err
			}))(t.Context(), lake, "key")
			if over != test.over || !errors.Is(err, test.fails) {
				t.Errorf("over = %v, %v, want %v, %v", over, err, test.over, test.fails)
			}
		})
	}
}
