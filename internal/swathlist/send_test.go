// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathlist

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// TestListDiskFollowsNoLink lists a disk through a symbolic link to its
// folder: it is refused, as the server's lister refuses a root reached
// through one, and the folder linked to is not listed.
func TestListDiskFollowsNoLink(t *testing.T) {
	dir := testDir(t)
	disk := filepath.Join(dir, "disk")
	if err := os.MkdirAll(filepath.Join(disk, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(disk, link); err != nil {
		t.Fatal(err)
	}
	top := directoryFound(t, disk)
	if listed, err := ListDisk(t.Context(), link, top, t.TempDir(), io.Discard); err == nil {
		t.Errorf("ListDisk through a link = %s, want a refusal", listed)
	}
	if _, err := ListDisk(t.Context(), disk, top, t.TempDir(), io.Discard); err != nil {
		t.Errorf("ListDisk of the folder = %v", err)
	}
}

// TestListDiskListsOnlyTheDirectoryFoundThere replaces a disk's folder, once
// it was found, by another of the same name, as a mount that covers it does:
// it is refused with ErrRootChanged, and no listing is written.
func TestListDiskListsOnlyTheDirectoryFoundThere(t *testing.T) {
	dir := testDir(t)
	disk := filepath.Join(dir, "disk")
	if err := os.Mkdir(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	top := directoryFound(t, disk)
	if err := os.Rename(disk, filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(disk, 0o755); err != nil {
		t.Fatal(err)
	}

	parent := t.TempDir()
	if listed, err := ListDisk(t.Context(), disk, top, parent, io.Discard); listed != "" || !errors.Is(err, localfs.ErrRootChanged) {
		t.Errorf("ListDisk of another folder at the path = %q, %v, want ErrRootChanged", listed, err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Errorf("the refused listing left %d entries: %v", len(entries), err)
	}
}

// TestListDiskKeepsWhatItCouldRead lists a disk with a folder that cannot be
// read. The listing is final and returned, and its manifest counts the folder,
// as one the server's lister makes does.
func TestListDiskKeepsWhatItCouldRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the superuser reads every folder")
	}
	disk := filepath.Join(testDir(t), "disk")
	locked := filepath.Join(disk, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disk, "a.bin"), make([]byte, 5), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	listed, err := ListDisk(t.Context(), disk, directoryFound(t, disk), t.TempDir(), io.Discard)
	if err != nil {
		t.Fatalf("ListDisk = %v, want the listing of what could be read", err)
	}
	dataset, err := reader.OpenDir(t.Context(), listed, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dataset.Close() }()
	coverage := dataset.Metadata().Coverage
	if coverage == nil || coverage.StopReason == nil || *coverage.StopReason != "end_of_scope" || coverage.Unreadable == nil || *coverage.Unreadable != 1 {
		t.Errorf("coverage = %+v, want the end of the scope and 1 unread entry", coverage)
	}
}

// directoryFound is the directory at path as a look at a disk's top finds
// it, on a mount of its own.
func directoryFound(t *testing.T, path string) storage.TopMarker {
	t.Helper()
	locate := func(_ context.Context, _ *os.File, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory, Mount: "disk"}, nil
	}
	top, err := (localfs.MarkerDisk{Locate: locate}).ReadTop(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return top
}

// TestListFailureReason gives the reason of STORAGE_UNREACHABLE of each
// way a listing of a Bucket can fail that a live read's failure names.
func TestListFailureReason(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{&ListError{Class: "fatal", Cause: "access_denied", Err: swath.ErrSourceDenied}, "access_denied"},
		{&ListError{Class: "fatal", Cause: "not_found", Err: swath.ErrSourceNotFound}, "not_found"},
		{&ListError{Class: "fatal", Cause: "region_redirect", Err: errors.New("the listing failed (fatal)")}, "region_redirect"},
		{&ListError{Class: "stuck", Cause: "unreachable", Err: errors.New("the listing failed (stuck)")}, "network"},
		{&ListError{Class: "fatal", Err: errors.New(`hdfs: "/": after 9 attempts: Get "http://127.0.0.1:1": dial tcp 127.0.0.1:1: connect: connection refused`)}, "network"},
		{&ListError{Class: "disk_full", Err: errors.New("the listing failed (disk_full)")}, ""},
		{errors.New("other"), ""},
	} {
		if got := ListFailureReason(test.err); got != test.want {
			t.Errorf("ListFailureReason(%v) = %q, want %q", test.err, got, test.want)
		}
	}
}
