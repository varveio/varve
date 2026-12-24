// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package dropoff_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
)

// TestNoLinkBelowTheFolderIsFollowed puts a relative link to another
// drop-off in place of each folder on the way to a file. A link to a
// sibling stays in the folder that holds it, where os.Root follows it. An
// upload, a cleanup and a removal all leave the other drop-off as it was.
func TestNoLinkBelowTheFolderIsFollowed(t *testing.T) {
	for _, test := range []struct {
		name string
		// link is a path in each of the two drop-offs. ".." is the
		// storage's folder.
		link string
		// others says the handle sent is the other drop-off's.
		others bool
		// of is the other drop-off's storage.
		of extid.StorageID
	}{
		{"the storage's folder", "..", true, disk},
		{"the drop-off of another storage", "", false, disk},
		{"the drop-off of the same storage", "", false, lake},
		{"files", "files", false, disk},
		{"a part's folder", "files/data", false, disk},
		{"the state", "state", false, disk},
		{"the lock", "lock", false, disk},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := newHome(t)
			drops := home.serve(t)
			linked := reserve(t, drops, lake, dropoff.Upload)
			place := home.places(t, lake)[0]
			other := reserve(t, drops, test.of, dropoff.Upload)
			target := ""
			for _, made := range home.places(t, test.of) {
				if made != place {
					target = made
				}
			}
			if err := os.MkdirAll(filepath.Join(target, "files", "data"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(target, "files", "data", "kept"), []byte("1"), 0o600); err != nil {
				t.Fatal(err)
			}
			at := filepath.Join(place, test.link)
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(filepath.Dir(at), filepath.Join(target, test.link))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(relative, at); err != nil {
				t.Fatal(err)
			}

			handle := linked.Handle
			if test.others {
				handle = other.Handle
			}
			if stored, err := put(t, drops, handle, "data/new", "2"); err == nil {
				t.Errorf("Put through the link = %+v", stored)
			}
			_ = drops.Clean(t.Context())
			if test.of != lake {
				_ = drops.RemoveStorage(t.Context(), lake)
			}
			content, err := os.ReadFile(filepath.Join(target, "files", "data", "kept"))
			if err != nil || string(content) != "1" {
				t.Errorf("the other drop-off's file = %q, %v", content, err)
			}
			if entries, err := os.ReadDir(filepath.Join(target, "files", "data")); err != nil || len(entries) != 1 {
				t.Errorf("the other drop-off holds %v, %v, want its one file", entries, err)
			}
			for _, name := range []string{"state", "lock"} {
				if _, err := os.Lstat(filepath.Join(target, name)); err != nil {
					t.Errorf("the other drop-off lost its %s: %v", name, err)
				}
			}
		})
	}
}

// TestAFolderSwappedDuringAnUpload puts a link in place of a folder after
// the checks and before the file is kept: it is kept in the folder checked.
func TestAFolderSwappedDuringAnUpload(t *testing.T) {
	for _, swapped := range []string{"", "files"} {
		home := newHome(t)
		drops := home.serve(t)
		made := reserve(t, drops, lake, dropoff.Upload)
		reserve(t, drops, disk, dropoff.Upload)
		place, target := home.places(t, lake)[0], home.places(t, disk)[0]
		under := startUpload(t, drops, made.Handle, "a", "11", there)
		away := filepath.Join(t.TempDir(), "away")
		if err := os.Rename(filepath.Join(place, swapped), away); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(target, swapped), filepath.Join(place, swapped)); err != nil {
			t.Fatal(err)
		}
		if err := under.finish(); err != nil {
			t.Fatal(err)
		}
		if swapped == "" {
			away = filepath.Join(away, "files")
		}
		if content, err := os.ReadFile(filepath.Join(away, "a")); err != nil || string(content) != "11" {
			t.Errorf("the folder checked has %q, %v", content, err)
		}
		if entries, err := os.ReadDir(filepath.Join(target, "files")); err != nil || len(entries) != 0 {
			t.Errorf("the other drop-off holds %v, %v", entries, err)
		}
	}
}

// TestANamedPipeIsNotWaitedFor puts one where the package reads a file.
func TestANamedPipeIsNotWaitedFor(t *testing.T) {
	for _, name := range []string{"files/a", "state", "lock", "used"} {
		home := newHome(t)
		drops := home.serve(t)
		made := reserve(t, drops, lake, dropoff.Upload)
		at := filepath.Join(home.places(t, lake)[0], filepath.FromSlash(name))
		_ = os.Remove(at)
		if err := unix.Mkfifo(at, 0o600); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := drops.Put(context.Background(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "a", Body: unread{t}, Check: there})
			done <- err
		}()
		select {
		case err := <-done:
			if name == "files/a" {
				wantRefusal(t, err, fileExists)
			} else if err == nil {
				t.Errorf("Put with a pipe for %s succeeded", name)
			}
		case <-time.After(time.Minute):
			t.Fatalf("Put waits for the pipe %s", name)
		}
	}
}

// TestALockThatCannotBeMadeIsUnavailable needs a user whom a folder's mode
// binds.
func TestALockThatCannotBeMadeIsUnavailable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in any folder")
	}
	home := newHome(t)
	drops := home.serve(t)
	if err := os.Mkdir(home.folder, 0o500); err != nil {
		t.Fatal(err)
	}
	_, lock := drops.Reserve(t.Context(), dropoff.Reservation{Storage: lake, Kind: dropoff.Upload, Check: there})
	if err := os.WriteFile(filepath.Join(home.folder, "x"), nil, 0o600); err == nil {
		t.Fatal("the folder takes a file")
	}
	// The cleanup that the refused reservation started takes the turns too, and
	// makes their locks if it runs while the folder can be written.
	dropoff.WaitCleanups(drops)
	if err := os.Chmod(home.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home.folder, "lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home.folder, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home.folder, 0o700) })
	_, turn := drops.TakeTurn(t.Context())
	for _, err := range []error{lock, turn} {
		wantRefusal(t, err, busy)
		if !apierr.IsRecordFailure(err) {
			t.Errorf("%v is not logged by the server", err)
		}
	}
}
