// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package sqlite

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// TestOpenReadInReadOnlyFolderRefusesARecordMountedAlone mounts a record's
// database file, without its folder, in a read-only folder while a
// committed write is still in the -wal file beside the original. A copy of
// the file would serve the state before that write. Once the writer has
// closed, the original's whole folder, mounted read-only, is read.
func TestOpenReadInReadOnlyFolderRefusesARecordMountedAlone(t *testing.T) {
	source := taggedRecord(t, "before")
	writer := rawDatabase(t, source)
	defer writer.Close()
	execAll(t, writer, "UPDATE path_tags SET value = replace(value, 'before', 'after')")
	if len(readFixtureFile(t, source+"-wal")) == 0 {
		t.Fatal("the write-ahead log holds no frames")
	}

	folder := t.TempDir()
	path := filepath.Join(folder, "varve.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mountReadOnly(t, folder, folder)
	mountFixture(t, source, path, "", unix.MS_BIND, "")
	before := snapshotFiles(t, []string{source, source + "-wal", path, path + "-wal", path + "-shm", path + "-journal"})

	reader, exists, err := OpenRead(t.Context(), path)
	if reader != nil {
		t.Errorf("OpenRead served tags %v, want a refusal", tagValues(t, reader))
		_ = reader.Close()
	}
	if !exists {
		t.Error("OpenRead reports no record")
	}
	wantUnavailable(t, err, "database "+path+" is mounted without its folder, so any changes still in varve.db-wal beside the original cannot be seen. Mount the folder that holds the record, not the file alone")
	requireFilesUnchanged(t, "refusal", before)

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	whole := t.TempDir()
	mountReadOnly(t, filepath.Dir(source), whole)
	reader, _, err = OpenRead(t.Context(), filepath.Join(whole, "varve.db"))
	if err != nil {
		t.Fatalf("OpenRead of a record whose folder is mounted: %v", err)
	}
	defer reader.Close()
	if got := tagValues(t, reader); !maps.Equal(got, map[string]int{"after": taggedPaths}) {
		t.Errorf("tags of the mounted folder = %v, want every one of the write", got)
	}
}

// fullFolder returns a folder on a filesystem too small for a record.
func fullFolder(t *testing.T) string {
	t.Helper()

	folder := t.TempDir()
	mountFixture(t, "tmpfs", folder, "tmpfs", 0, "size=16k")
	return folder
}

// mountReadOnly binds folder source to target and makes that mount
// read-only, for root too.
func mountReadOnly(t *testing.T, source, target string) {
	t.Helper()

	mountFixture(t, source, target, "", unix.MS_BIND, "")
	if err := unix.Mount("", target, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
		t.Fatal(err)
	}
}

// mountFixture mounts source on target until the test ends, or skips the
// test where the process may not mount.
func mountFixture(t *testing.T, source, target, kind string, flags uintptr, data string) {
	t.Helper()

	if err := unix.Mount(source, target, kind, flags, data); err != nil {
		t.Skipf("test host cannot mount: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(target, 0); err != nil {
			t.Errorf("unmount fixture: %v", err)
		}
	})
}
