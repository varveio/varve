// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// A live summary of a folder that holds a named pipe or a socket counts
// them as other entries, as a listing of the Filesystem does, and never
// fails; one of a folder it cannot read says so, as du does, and not that
// the temporary inventory cannot be written.
func TestTemporaryInventoryReadsWhatTheListingFinds(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(folder, "pipe"), 0o600); err != nil {
		t.Skip(err)
	}
	locked := filepath.Join(folder, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}

	// read summarizes path under folder as a live summary holds it: opened
	// for search alone below the folder it holds.
	read := func(path string) (int64, error) {
		t.Helper()
		root, err := localfs.OpenDirectory(t.Context(), folder)
		if errors.Is(err, listing.ErrUnsupported) {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		facts, err := swathlocal.ReadRootFacts(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		target, err := openLiveFolder(t.Context(), root, facts.Device, path)
		if err != nil {
			// Where a folder of mode 000 cannot be opened even for
			// search, a live summary answers the same refusal here.
			return 0, liveReadError(t.Context(), err)
		}
		if target != root {
			defer target.Close()
		}
		source := &liveReads{limits: &listingLimits{summaryRows: 100}}
		summary, _, err := source.temporaryPatterns(t.Context(), extid.StorageID{Type: extid.Filesystem}, target, filepath.Join(folder, path), 0)
		return summary.Total.Count, err
	}

	if files, err := read(""); err != nil || files != 1 {
		t.Errorf("summary of a folder with a named pipe = %d files, %v; want its one file", files, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads a folder of mode 000")
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	_, err := read("locked")
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath || failure.Error() != "selected path is inaccessible" {
		t.Errorf("summary of a folder it cannot read = %v, want selected path is inaccessible", err)
	}
}
