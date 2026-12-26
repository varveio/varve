// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package listingread

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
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
	const (
		name  = "manifest.json"
		opens = 5000
		limit = 15 * time.Second
	)
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	if err := os.WriteFile(at("regular"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(at("pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Hold one spare descriptor so cleanup can still open the pipe to free a
	// blocked opener even if the process hits its descriptor limit.
	spare, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if spare != nil {
			_ = spare.Close()
		}
	}()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder := newImportFolder(root)
	openerJoined := false
	defer func() {
		if openerJoined {
			_ = folder.Close()
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	stop := make(chan struct{})
	var stopOnce sync.Once
	stopAll := func() {
		stopOnce.Do(func() {
			cancel()
			close(stop)
		})
	}

	swapDone := make(chan struct{})
	var swapErr error
	var swapReported bool
	go func() {
		defer close(swapDone)
		for {
			for _, kind := range []string{"regular", "pipe"} {
				select {
				case <-stop:
					return
				default:
				}
				if err := os.Link(at(kind), at("next")); err != nil {
					swapErr = err
					return
				}
				if err := os.Rename(at("next"), at(name)); err != nil {
					swapErr = err
					return
				}
			}
		}
	}()
	defer func() {
		stopAll()
		<-swapDone
		if swapErr != nil && !swapReported {
			t.Errorf("swapper failed: %v", swapErr)
		}
	}()

	// Each open that returns is reported, so each open is individually
	// bounded regardless of how slow the machine is.
	returned := make(chan struct{})
	openerDone := make(chan struct{})
	var openErr error
	go func() {
		defer close(openerDone)
		for range opens {
			select {
			case <-stop:
				return
			default:
			}
			file, err := folder.Open(ctx, name)
			if err == nil {
				_ = file.Close()
			} else if ctx.Err() != nil {
				return
			} else if !errors.Is(err, fs.ErrNotExist) {
				openErr = err
				return
			}
			select {
			case returned <- struct{}{}:
			case <-stop:
				return
			}
		}
	}()
	defer func() {
		stopAll()
		select {
		case <-openerDone:
			openerJoined = true
			return
		default:
		}
		// Release the spare descriptor so opening the pipe cannot fail on a
		// full descriptor table; holding both ends unblocks any open waiting on
		// it, and main is no longer reading returned so the opener exits via stop.
		if spare != nil {
			_ = spare.Close()
			spare = nil
		}
		pipe, err := os.OpenFile(at("pipe"), os.O_RDWR, 0)
		if err != nil {
			t.Errorf("free the open that waits on the pipe: %v", err)
			return
		}
		defer func() { _ = pipe.Close() }()
		<-openerDone
		openerJoined = true
	}()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	for i := range opens {
		timer.Reset(limit)
		select {
		case <-returned:
		case <-swapDone:
			swapReported = true
			t.Fatalf("swapper exited early at open %d: %v", i, swapErr)
		case <-openerDone:
			if openErr != nil {
				t.Fatalf("open %d failed unexpectedly: %v", i, openErr)
			}
			t.Fatalf("opener exited early after %d opens", i)
		case <-timer.C:
			t.Fatalf("open %d did not return within %s", i, limit)
		}
	}
	<-openerDone
	if openErr != nil {
		t.Fatalf("open failed unexpectedly: %v", openErr)
	}
}
