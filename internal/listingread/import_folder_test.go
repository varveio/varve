// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
)

// TestAManagedListingsManifestIsNotReadThroughALink reads, as the lister
// reads a listing it made, one whose manifest was replaced with a link to
// that same manifest under another name in the folder. The link stays
// inside the folder, so only a read that follows no link refuses it.
func TestAManagedListingsManifestIsNotReadThroughALink(t *testing.T) {
	requireNoListingOnceReplaced(t, func(t *testing.T, manifest string) {
		if err := os.Rename(manifest, manifest+".real"); err != nil {
			t.Fatal(err)
		}
		testtemp.Symlink(t, filepath.Base(manifest)+".real", manifest)
	})
}

// TestAManagedListingsManifestIsNotADirectory reads, as the lister reads a
// listing it made, one whose manifest was replaced with a directory.
func TestAManagedListingsManifestIsNotADirectory(t *testing.T) {
	requireNoListingOnceReplaced(t, func(t *testing.T, manifest string) {
		if err := os.Remove(manifest); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(manifest, 0o700); err != nil {
			t.Fatal(err)
		}
	})
}

// TestAFailedOpenOfAManagedListingsFileIsTriedAgain fails the open of a
// file of a managed listing's folder with an error of the system, beside
// a regular file or a directory at its name. Only an error that a name
// that is not a regular file's gives, with such a name there, is no
// listing (unopenedListing); any other stays the error it was, so that the
// settlement is left for a later read, whatever is at the name by then.
// It opens through the unexported folder, since an error of the open is
// the one thing a reader of a real folder cannot be given on purpose.
func TestAFailedOpenOfAManagedListingsFileIsTriedAgain(t *testing.T) {
	for _, test := range []struct {
		name      string
		failure   syscall.Errno
		directory bool
		noListing bool
	}{
		{"an I/O error beside a directory", syscall.EIO, true, false},
		{"too many open files beside a directory", syscall.EMFILE, true, false},
		{"permission denied beside a directory", syscall.EACCES, true, false},
		{"no device beside a regular file", syscall.ENXIO, false, false},
		{"a socket's error on Linux", syscall.ENXIO, true, true},
		{"a socket's error on macOS", syscall.EOPNOTSUPP, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			folder := newImportFolder(root)
			defer folder.Close()
			if test.directory {
				err = root.Mkdir(seekparquet.ManifestName, 0o700)
			} else {
				err = root.WriteFile(seekparquet.ManifestName, nil, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}

			file, err := folder.Open(&failingOpen{Context: t.Context(), failure: test.failure}, seekparquet.ManifestName)
			if err == nil {
				_ = file.Close()
				t.Fatal("the open did not fail")
			}
			want := error(test.failure)
			if test.noListing {
				want = storage.ErrNotAListing
			}
			if got := unopenedListing(t.Context(), err); !errors.Is(got, want) {
				t.Fatalf("unopenedListing(%v) = %v, want %v", err, got, want)
			}
		})
	}
}

// failingOpen is a context that makes ImportFolder.Open's open fail with
// failure: Open asks it first whether to go on, and localfs.OpenMember
// asks it again just before the system's open and returns what it says.
type failingOpen struct {
	context.Context
	failure error
	asked   bool
}

func (ctx *failingOpen) Err() error {
	if !ctx.asked {
		ctx.asked = true
		return nil
	}
	return ctx.failure
}

// requireNoListingOnceReplaced makes a listing in a folder of a workspace,
// checks that it reads (readFolderListing), has replace put something else
// at its manifest's path, and requires the next read to answer promptly
// that there is no listing there: storage.ErrNotAListing, which settles an
// inventory, and not a failure that leaves it for a later read. replace
// runs with the folder's parent as the working directory.
func requireNoListingOnceReplaced(t *testing.T, replace func(t *testing.T, manifest string)) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := swathlist.OpenWorkspace(root, "inventories", "fs_one")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	files := workspace.Files("inv_two")
	if err := workspace.MakeFolder(files); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(files.Folder()))
	run := swathlist.FilesystemListing(root)
	run.Output = files.FolderName()
	if code := swathlist.RunListing(t.Context(), run, io.Discard, io.Discard); code != 0 {
		t.Fatalf("listing exited %d", code)
	}
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(root))
	if err != nil {
		t.Fatal(err)
	}
	read := func() error {
		open := func() (*os.Root, error) { return workspace.OpenFolder(files) }
		_, err := readFolderListing(t.Context(), binding, open, nil, nil, nil)
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("the listing as made: %v", err)
	}

	replace(t, filepath.Join(files.Folder(), seekparquet.ManifestName))
	done := make(chan error, 1)
	go func() { done <- read() }()
	const limit = 15 * time.Second
	select {
	case err := <-done:
		if !errors.Is(err, storage.ErrNotAListing) {
			t.Fatalf("readFolderListing() error = %v, want %v", err, storage.ErrNotAListing)
		}
	case <-time.After(limit):
		t.Fatalf("the read did not return within %s", limit)
	}
}

// TestAFolderOpenedByPathRefusesOnlyWhatIsNotARegularFile opens a file of
// a folder opened by its path (OpenImportFolder), as a recorded listing's
// is, where a missing manifest and an unreadable one are answered apart
// (openFolderVersion): a directory at the name is missing, and an error of
// the system beside it stays that error.
func TestAFolderOpenedByPathRefusesOnlyWhatIsNotARegularFile(t *testing.T) {
	location, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(location, seekparquet.ManifestName), 0o700); err != nil {
		t.Fatal(err)
	}
	folder, err := OpenImportFolder(t.Context(), location)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()

	if _, err := folder.Open(t.Context(), seekparquet.ManifestName); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("open of a directory = %v, want %v", err, fs.ErrNotExist)
	}
	failing := &failingOpen{Context: t.Context(), failure: syscall.EMFILE}
	if _, err := folder.Open(failing, seekparquet.ManifestName); !errors.Is(err, syscall.EMFILE) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("open that failed beside a directory = %v, want %v", err, syscall.EMFILE)
	}
}
