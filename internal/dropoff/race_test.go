// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/varveio/varve/internal/dropoff"
)

// heldBody delivers its first byte, closes arrived, and blocks until release is
// closed before sending the remaining bytes.
type heldBody struct {
	content          string
	arrived, release chan struct{}
	read             int
}

func (body *heldBody) Read(p []byte) (int, error) {
	switch body.read {
	case 0:
		body.read = copy(p, body.content[:1])
		return body.read, nil
	case 1:
		close(body.arrived)
		<-body.release
	}
	n := copy(p, body.content[body.read:])
	body.read += n
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// upload represents an in-flight Put blocked on its body reader.
type upload struct {
	body *heldBody
	done chan error
}

// startUpload waits until Put has passed pre-body checks and written its first
// byte.
func startUpload(t *testing.T, drops *dropoff.DropOffs, handle, name, content string, check func(context.Context) error) upload {
	t.Helper()
	under := upload{
		body: &heldBody{content: content, arrived: make(chan struct{}), release: make(chan struct{})},
		done: make(chan error, 1),
	}
	go func() {
		_, err := drops.Put(context.Background(), dropoff.File{Storage: lake, Handle: handle, Name: name, Body: under.body, Check: check})
		under.done <- err
	}()
	select {
	case <-under.body.arrived:
	case err := <-under.done:
		t.Fatalf("the upload of %s ended before its body: %v", name, err)
	}
	return under
}

// finish unblocks the body reader and returns Put's error.
func (under upload) finish() error {
	close(under.body.release)
	return <-under.done
}

// TestAHandleExpiresDuringAnUpload verifies cleanup leaves an expired drop-off
// intact while an upload holds it, then deletes it once the upload finishes.
func TestAHandleExpiresDuringAnUpload(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	under := startUpload(t, drops, made.Handle, "b", "22", there)
	home.clock.pass(24 * time.Hour)
	if err := home.serve(t).Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := home.files(t); got["a"] != "1" || got["receiving-1.part"] != "2" {
		t.Fatalf("the cleanup left %q of an upload that runs", got)
	}
	wantRefusal(t, under.finish(), badHandle)
	dropoff.WaitCleanups(drops)
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("the drop-off is still there: %q", left)
	}
	home.wantFiles(t, map[string]string{})
}

func TestAStorageIsRemovedDuringAnUpload(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	removed := make(chan struct{})
	under := startUpload(t, drops, made.Handle, "a", "11", func(context.Context) error {
		select {
		case <-removed:
			return errStorageGone
		default:
			return nil
		}
	})
	close(removed)
	if err := home.serve(t).RemoveStorage(t.Context(), lake); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, under.finish(), storageGone)
	dropoff.WaitCleanups(drops)
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("the drop-off is still there: %q", left)
	}
	home.wantFiles(t, map[string]string{})
}

// TestAStorageIsRemovedDuringAReservation verifies Reserve re-checks the
// storage under the folder lock.
func TestAStorageIsRemovedDuringAReservation(t *testing.T) {
	home := newHome(t)
	drops, other := home.serve(t), home.serve(t)
	reserve(t, drops, disk, dropoff.Upload)
	looked, removed := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		looks := 0
		_, err := drops.Reserve(context.Background(), dropoff.Reservation{Storage: lake, Kind: dropoff.Upload, Check: func(context.Context) error {
			if looks++; looks == 1 {
				close(looked)
				<-removed
				return nil
			}
			return errStorageGone
		}})
		done <- err
	}()
	<-looked
	if err := other.RemoveStorage(t.Context(), lake); err != nil {
		t.Fatal(err)
	}
	close(removed)
	wantRefusal(t, <-done, storageGone)
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("the removed storage has %q", left)
	}
}

func TestTwoUploadsOfOneName(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	under := startUpload(t, drops, made.Handle, "a", "11", there)
	_, err := home.serve(t).Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "a", Body: unread{t}, Check: there})
	wantRefusal(t, err, busy)
	if err := under.finish(); err != nil {
		t.Fatal(err)
	}
	home.wantFiles(t, map[string]string{"a": "11"})
}

// TestTwoFilesAreReceivedAtOnce counts uploads and archive turns together.
func TestTwoFilesAreReceivedAtOnce(t *testing.T) {
	home := newHome(t)
	one, other := home.serve(t), home.serve(t)
	made := reserve(t, one, lake, dropoff.Upload)
	refused := func() {
		t.Helper()
		_, err := other.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "c", Body: unread{t}, Check: there})
		wantRefusal(t, err, busy)
		_, err = one.TakeTurn(t.Context())
		wantRefusal(t, err, busy)
	}
	first := startUpload(t, one, made.Handle, "a", "11", there)
	second := startUpload(t, other, made.Handle, "b", "22", there)
	refused()
	if err := second.finish(); err != nil {
		t.Fatal(err)
	}
	release, err := other.TakeTurn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	refused()
	release()
	mustPut(t, other, made.Handle, "c", "33")
	if err := first.finish(); err != nil {
		t.Fatal(err)
	}
	home.wantFiles(t, map[string]string{"a": "11", "b": "22", "c": "33"})
}

// TestTwoUploadsForTheLastRoom starts two uploads that each fit alone and
// verifies the second is refused against the winner's state.
func TestTwoUploadsForTheLastRoom(t *testing.T) {
	for _, test := range []struct {
		name          string
		files         int
		held          int64
		size          int
		first, second string
		want          refusal
	}{
		{"bytes of the drop-off", 9, 1000, 60, "a", "b", tooLarge},
		{"bytes held", 9, 100, 60, "a", "b", busy},
		{"files", 1, 1000, 40, "a", "b", tooMany},
		{"a name", 9, 1000, 40, "data", "data/a", fileExists},
	} {
		t.Run(test.name, func(t *testing.T) {
			content := strings.Repeat("x", test.size)
			home := newHome(t)
			home.limits.Files, home.limits.HeldBytes = test.files, test.held
			one, other := home.serve(t), home.serve(t)
			made := reserve(t, one, lake, dropoff.Upload)
			target := made
			if test.want == busy {
				target = reserve(t, one, lake, dropoff.Upload)
			}
			first := startUpload(t, one, made.Handle, test.first, content, there)
			second := startUpload(t, other, target.Handle, test.second, content, there)
			if err := first.finish(); err != nil {
				t.Fatal(err)
			}
			wantRefusal(t, second.finish(), test.want)
			home.wantFiles(t, map[string]string{test.first: content})
		})
	}
}

// steadyBody delivers one byte per Read and records the peak combined size of
// active part files on disk.
type steadyBody struct {
	home home
	left int
	most int64
}

func (body *steadyBody) Read(p []byte) (int, error) {
	var total int64
	for _, part := range []string{"receiving-1.part", "receiving-2.part"} {
		if info, err := os.Stat(filepath.Join(body.home.folder, part)); err == nil {
			total += info.Size()
		}
	}
	body.most = max(body.most, total)
	if body.left == 0 {
		return 0, io.EOF
	}
	body.left--
	p[0] = 'y'
	return 1, nil
}

// TestBytesOfTwoBodiesAreReserved verifies concurrent uploads never exceed the
// byte limit on disk and release reserved bytes on failure.
func TestBytesOfTwoBodiesAreReserved(t *testing.T) {
	for _, test := range []struct {
		name string
		held int64
		both bool
	}{
		{"of one drop-off", 1000, true},
		{"of the server", 100, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := newHome(t)
			home.limits.HeldBytes = test.held
			one, other := home.serve(t), home.serve(t)
			first := reserve(t, one, lake, dropoff.Upload)
			second := first
			if !test.both {
				second = reserve(t, one, lake, dropoff.Upload)
			}
			started, broken := make(chan struct{}), make(chan struct{})
			failed := errors.New("the client went away")
			done := make(chan error, 1)
			go func() {
				body := io.MultiReader(strings.NewReader(strings.Repeat("x", 60)), waitingFailure{started, broken, failed})
				_, err := one.Put(context.Background(), dropoff.File{Storage: lake, Handle: first.Handle, Name: "a", Body: body, Check: there})
				done <- err
			}()
			<-started
			put := func(size int) (*steadyBody, error) {
				body := &steadyBody{home: home, left: size}
				_, err := other.Put(t.Context(), dropoff.File{Storage: lake, Handle: second.Handle, Name: "b", Body: body, Check: there})
				return body, err
			}
			body, err := put(60)
			wantRefusal(t, err, busy)
			if body.most != 100 {
				t.Fatalf("at most %d bytes were on the disk, want 100", body.most)
			}
			close(broken)
			if err := <-done; !errors.Is(err, failed) {
				t.Fatal(err)
			}
			if _, err := put(60); err != nil {
				t.Fatalf("a file sent once the other failed = %v", err)
			}
		})
	}
}

// waitingFailure closes read when reached, blocks until fail is closed, then
// returns err.
type waitingFailure struct {
	read, fail chan struct{}
	err        error
}

func (body waitingFailure) Read([]byte) (int, error) {
	close(body.read)
	<-body.fail
	return 0, body.err
}

// TestBytesCountUntilTheyAreDeleted verifies files of an ended drop-off still
// count against HeldBytes until cleanup deletes them.
func TestBytesCountUntilTheyAreDeleted(t *testing.T) {
	home := newHome(t)
	home.limits.HeldBytes = 100
	drops := home.serve(t)
	gone, kept := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, disk, dropoff.Upload)
	mustPut(t, drops, gone.Handle, "a", strings.Repeat("x", 60))
	under := startUpload(t, drops, gone.Handle, "b", "22", there)
	if err := drops.RemoveStorage(t.Context(), lake); err != nil {
		t.Fatal(err)
	}
	send := func() error {
		_, err := home.serve(t).Put(t.Context(), dropoff.File{Storage: disk, Handle: kept.Handle, Name: "c", Body: strings.NewReader(strings.Repeat("y", 60)), Check: there})
		return err
	}
	wantRefusal(t, send(), busy)
	_, err := put(t, drops, gone.Handle, "d", "")
	wantRefusal(t, err, badHandle)
	wantRefusal(t, under.finish(), badHandle)
	dropoff.WaitCleanups(drops)
	if err := send(); err != nil {
		t.Fatalf("a file sent once the bytes were deleted = %v", err)
	}
}

// TestAStoppedUploadLeavesItsTurn recovers leftover part, target, and stale
// usage files left by a process killed mid-upload.
func TestAStoppedUploadLeavesItsTurn(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "b", "1")
	place := home.places(t, lake)[0]
	relative, err := filepath.Rel(home.folder, place)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		filepath.Join(home.folder, "receiving-1.part"):   "half",
		filepath.Join(home.folder, "receiving-1.target"): filepath.ToSlash(relative) + "/a",
		filepath.Join(place, "used"):                     `{"files":2,"bytes":100}`,
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	whole := strings.Repeat("w", 99)
	mustPut(t, drops, made.Handle, "a", whole)
	home.wantFiles(t, map[string]string{"a": whole, "b": "1"})
}

func TestADecisionThatNeverEndsIsUnavailable(t *testing.T) {
	home := newHome(t)
	home.limits.LockWait = 20 * time.Millisecond
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	drops.Close()
	held := flock.New(filepath.Join(home.folder, "lock"))
	if locked, err := held.TryLock(); err != nil || !locked {
		t.Fatalf("the folder's lock = %t, %v", locked, err)
	}
	defer held.Unlock()
	_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "a", Body: unread{t}, Check: there})
	wantRefusal(t, err, busy)
}

// TestTwoRemovalsOfOneDropOff runs concurrent storage removals and verifies
// none fail on entries already deleted by another worker.
func TestTwoRemovalsOfOneDropOff(t *testing.T) {
	for range 20 {
		home := newHome(t)
		drops := home.serve(t)
		made := reserve(t, drops, lake, dropoff.Upload)
		for _, name := range []string{"a", "data/b", "data/c"} {
			mustPut(t, drops, made.Handle, name, "1")
		}
		start, done := make(chan struct{}), make(chan error, 4)
		for range cap(done) {
			other := home.serve(t)
			go func() {
				<-start
				done <- other.RemoveStorage(context.Background(), lake)
			}()
		}
		close(start)
		for range cap(done) {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if left := home.places(t, lake); len(left) != 0 {
			t.Fatalf("the drop-off is still there: %q", left)
		}
	}
}

// swappingContext replaces place with a new open drop-off once cleanup has
// ended the original one.
type swappingContext struct {
	context.Context
	place string
	swap  func()
}

func (ctx *swappingContext) Err() error {
	if _, err := os.Lstat(filepath.Join(ctx.place, "ended")); err == nil && ctx.swap != nil {
		swap := ctx.swap
		ctx.swap = nil
		swap()
	}
	return ctx.Context.Err()
}

// TestACleanupRemovesTheDropOffItChecked verifies cleanup removes only the
// folder descriptor it checked and preserves a newly swapped open folder.
func TestACleanupRemovesTheDropOffItChecked(t *testing.T) {
	for _, test := range []struct {
		name   string
		remove func(*dropoff.DropOffs, context.Context) error
	}{
		{"a cleanup", (*dropoff.DropOffs).Clean},
		{"a storage's removal", func(drops *dropoff.DropOffs, ctx context.Context) error { return drops.RemoveStorage(ctx, lake) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := newHome(t)
			drops := home.serve(t)
			made := reserve(t, drops, lake, dropoff.Upload)
			mustPut(t, drops, made.Handle, "a", "1")
			place, away := home.places(t, lake)[0], filepath.Join(t.TempDir(), "away")
			home.clock.pass(24 * time.Hour)
			swapped := false
			ctx := &swappingContext{Context: t.Context(), place: place}
			ctx.swap = func() {
				if err := os.Rename(place, away); err != nil {
					t.Errorf("move the drop-off away: %v", err)
					return
				}
				swapped = true
				for _, folder := range []string{place, filepath.Join(place, "files")} {
					if err := os.Mkdir(folder, 0o700); err != nil {
						t.Error(err)
					}
				}
				for name, content := range map[string]string{"state": `{"kind":"upload","expires_at":"2027-01-01T00:00:00Z"}`, "files/kept": "2"} {
					if err := os.WriteFile(filepath.Join(place, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
						t.Error(err)
					}
				}
			}
			if err := test.remove(drops, ctx); err == nil {
				t.Error("the removal does not say that another folder took the name")
			}
			if !swapped {
				t.Fatal("the drop-off was not swapped")
			}
			home.wantFiles(t, map[string]string{"kept": "2"})
			if entries, err := os.ReadDir(away); err != nil || len(entries) != 0 {
				t.Errorf("the drop-off checked holds %v, %v, want nothing", entries, err)
			}
		})
	}
}

// TestACleanupTakesMoreThanItHoldsOpen removes more expired drop-offs than one
// batch holds open at once.
func TestACleanupTakesMoreThanItHoldsOpen(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	for range 33 {
		reserve(t, drops, lake, dropoff.Upload)
	}
	home.clock.pass(24 * time.Hour)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	if left := home.places(t, lake); len(left) != 0 {
		t.Fatalf("%d drop-offs are left", len(left))
	}
}
