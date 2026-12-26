// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package dropoff_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// TestNoLinkBelowTheFolderIsFollowed replaces each path level with a relative
// symlink to another drop-off and verifies uploads and cleanups never follow it.
func TestNoLinkBelowTheFolderIsFollowed(t *testing.T) {
	for _, test := range []struct {
		name string
		// link is the path inside the drop-off; ".." targets the storage folder.
		link string
		// others sends the target drop-off's handle instead of the linked one.
		others bool
		// of is the target drop-off's storage.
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

// TestAFolderSwappedDuringAnUpload verifies an upload publishes into the open
// folder descriptor it checked even if a symlink replaces its path mid-upload.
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

// TestANamedPipeIsNotWaitedFor verifies FIFOs standing at drop-off files fail
// immediately without blocking.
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

// TestALockThatCannotBeMadeIsUnavailable checks that unwritable drop-off
// folders surface UNAVAILABLE record failures.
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
	// Wait for the background cleanup before temporarily making the folder writable.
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

// TestDropOffsFolderSymlinkAndPipeRefused verifies that a symlink or FIFO at
// the drop-offs folder itself is refused without following or blocking across
// Reserve, Put, Clean, and RemoveStorage.
func TestDropOffsFolderSymlinkAndPipeRefused(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, at string) (target string)
	}{
		{
			name: "symlink to directory",
			setup: func(t *testing.T, at string) string {
				target := t.TempDir()
				if err := os.Symlink(target, at); err != nil {
					t.Fatal(err)
				}
				return target
			},
		},
		{
			name: "dangling symlink",
			setup: func(t *testing.T, at string) string {
				if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), at); err != nil {
					t.Fatal(err)
				}
				return ""
			},
		},
		{
			name: "named pipe",
			setup: func(t *testing.T, at string) string {
				if err := unix.Mkfifo(at, 0o600); err != nil {
					t.Fatal(err)
				}
				return ""
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := newHome(t)
			target := tc.setup(t, home.folder)
			drops := home.serve(t)

			ops := map[string]func() error{
				"Reserve": func() error {
					_, err := drops.Reserve(t.Context(), dropoff.Reservation{Storage: lake, Kind: dropoff.Upload, Origin: "client", Check: there})
					return err
				},
				"Put": func() error {
					_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: "0123456789abcdef0123456789abcdef", Name: "a", Body: unread{t}, Check: there})
					return err
				},
				"Clean": func() error {
					return drops.Clean(t.Context())
				},
				"RemoveStorage": func() error {
					return drops.RemoveStorage(t.Context(), lake)
				},
			}
			for opName, run := range ops {
				done := make(chan error, 1)
				go func() { done <- run() }()
				select {
				case err := <-done:
					if !errors.Is(err, localfs.ErrNotFolder) {
						t.Errorf("%s = %v, want localfs.ErrNotFolder", opName, err)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("%s blocked on %s", opName, tc.name)
				}
			}
			if target != "" {
				if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
					t.Errorf("symlink target holds %v, %v; want empty", entries, err)
				}
			}
		})
	}
}
