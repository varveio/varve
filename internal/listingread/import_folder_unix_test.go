// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/varveio/varve/internal/swathtest"
)

// TestAManagedListingsManifestIsARegularFile reads, as the lister reads a
// listing it made, one whose manifest was replaced with a named pipe that
// nothing writes to, which a plain open waits on, or with a Unix socket,
// whose open fails with an error of its own. Neither is a listing.
func TestAManagedListingsManifestIsARegularFile(t *testing.T) {
	for _, test := range []struct {
		name string
		put  func(manifest string) error
	}{
		{"named pipe", func(manifest string) error { return syscall.Mkfifo(manifest, 0o600) }},
		{"socket", func(manifest string) error {
			// Relative to the working directory, so that the address stays
			// within a socket path's length.
			listener, err := net.Listen("unix", filepath.Join(filepath.Base(filepath.Dir(manifest)), filepath.Base(manifest)))
			if err == nil {
				t.Cleanup(func() { _ = listener.Close() })
			}
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			requireNoListingOnceReplaced(t, func(t *testing.T, manifest string) {
				if err := os.Remove(manifest); err != nil {
					t.Fatal(err)
				}
				if err := test.put(manifest); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

// TestAManagedListingsFileIsOpenedWithoutWaitingOnAPipe opens a file of a
// managed listing's folder again and again while another goroutine puts a
// regular file and a named pipe that nothing writes to at its name in
// turn. An open that looks at the name first and then waits for whatever
// it finds there passes the test above, which has the pipe there from the
// start, and stops here on the pipe that took the file's place in between.
// Nothing can hold an open between its two system calls, so the swaps run
// freely: an open that never waits passes in any order.
func TestAManagedListingsFileIsOpenedWithoutWaitingOnAPipe(t *testing.T) {
	const name = "manifest.json"
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("regular"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(at("pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder := newImportFolder(root)

	defer folder.Close()

	stop := make(chan struct{})
	swapped := make(chan error, 1)
	go func() {
		for {
			for _, kind := range []string{"regular", "pipe"} {
				if err := os.Link(at(kind), at("next")); err != nil {
					swapped <- err
					return
				}
				if err := os.Rename(at("next"), at(name)); err != nil {
					swapped <- err
					return
				}
			}
			select {
			case <-stop:
				swapped <- nil
				return
			default:
			}
		}
	}()

	// Each open that returns is reported, so that the wait is for one open
	// and not for all of them, however slow the machine is.
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		for range 5000 {
			if file, err := folder.Open(t.Context(), name); err == nil {
				_ = file.Close()
			}
			select {
			case returned <- struct{}{}:
			case <-stop:
				return
			}
		}
	}()
	const limit = 15 * time.Second
	for waiting := true; waiting; {
		select {
		case _, waiting = <-returned:
		case <-time.After(limit):
			t.Errorf("an open did not return within %s", limit)
			waiting = false
		}
	}

	close(stop)
	if t.Failed() {
		// Holding both ends of the pipe lets the open that waits on it go.
		// If the pipe cannot be opened, the open stays where it is and is
		// left behind; the swapper is still joined below.
		pipe, err := os.OpenFile(at("pipe"), os.O_RDWR, 0)
		if err != nil {
			t.Errorf("free the open that waits on the pipe: %v", err)
		} else {
			defer pipe.Close()
			for range returned {
			}
		}
	}
	if err := <-swapped; err != nil {
		t.Fatal(err)
	}
}

// TestImportOfASpecialFile imports a listing with a named pipe that nothing
// writes to, which a plain open waits on, in the place of one of its files.
func TestImportOfASpecialFile(t *testing.T) {
	record := openV1Record(t)
	bucket := swathtest.StorageIDOf(t, record.SwathTestBucket(t, "fixture-bucket"))
	for _, name := range []string{"manifest.json", "data/part-00000.parquet"} {
		directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects))
		path := filepath.Join(directory, name)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		record.AssertImportRefused(t, bucket, directory, "not_a_regular_file")
	}
}
