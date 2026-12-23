// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package sqlite

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/varveio/varve/internal/testtemp"
	"golang.org/x/sys/windows"
)

// TestOpenPassesASidecarBeingDeleted covers a -journal, -wal or -shm file
// that is being deleted while an open inspects the record's folder, as
// another process's last close leaves -shm and -wal for a moment: the
// inspection and the check of the sidecars take the file as absent, and
// Open, for which the deletion ends once the folder is inspected, opens the
// record. It names databaseExists and statSidecar because OpenRead and
// OpenExisting have no point between those checks and SQLite's own open at
// which a test can end the deletion.
func TestOpenPassesASidecarBeingDeleted(t *testing.T) {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		t.Run(suffix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "varve.db")
			createWindowsRecord(t, path)
			entry := path + suffix
			if err := os.WriteFile(entry, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			finishDeletion := beginDeletion(t, entry)

			if found, size, err := statSidecar(entry); found || size != 0 || err != nil {
				t.Errorf("statSidecar of a file being deleted = %t, %d, %v, want false, 0 and no error", found, size, err)
			}
			if exists, err := databaseExists(path); !exists || err != nil {
				t.Errorf("databaseExists beside a file being deleted = %t, %v, want true and no error", exists, err)
			}

			inspected := false
			recordFolderPrepared = func(string) {
				inspected = true
				finishDeletion()
			}
			defer func() { recordFolderPrepared = nil }()
			store, err := Open(context.Background(), path)
			if err := closeWindowsStore(store, err); err != nil {
				t.Errorf("Open beside a file being deleted: %v (cause: %v)", err, errors.Unwrap(err))
			}
			if !inspected {
				t.Error("Open did not pass its inspection of the folder")
			}
		})
	}
}

// TestOpenRefusesARecordBeingDeleted covers the database file or the
// migration lock being deleted: every open is refused where it inspects
// the folder, and none creates the file again once the deletion has
// completed. Were an Open to pass that inspection, the hook would complete
// the deletion before the record is created, and the test would find the
// new file. This also held when an open refused a sidecar being deleted;
// the test keeps what passes for a sidecar from passing for these two.
func TestOpenRefusesARecordBeingDeleted(t *testing.T) {
	for _, suffix := range []string{"", ".migrate.lock"} {
		for name, open := range windowsRecordOpens {
			t.Run("varve.db"+suffix+"/"+name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "varve.db")
				createWindowsRecord(t, path)
				entry := path + suffix
				if suffix != "" {
					if err := os.WriteFile(entry, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				finishDeletion := beginDeletion(t, entry)

				recordFolderPrepared = func(string) { finishDeletion() }
				defer func() { recordFolderPrepared = nil }()
				if err := open(path); !errors.Is(err, fs.ErrPermission) {
					t.Errorf("%s beside a deletion of %s = %v, want a refused access", name, entry, err)
				}

				finishDeletion()
				if _, err := os.Lstat(entry); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("%s after its deletion: %v, want none", entry, err)
				}
			})
		}
	}
}

// TestStatSidecarReportsADeniedFile covers a sidecar whose attributes the
// user may not read: that refusal is no deletion, and stays an error. It
// names inspectEntry, through a folder opened before the denial, because
// the denial closes the folder to statSidecar's own look at the entry.
func TestStatSidecarReportsADeniedFile(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(directory, "varve.db-wal")
	if err := os.WriteFile(entry, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	folder, err := openRecordFolder(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(folder) }()
	testtemp.UnreadableTree(t, directory, entry)

	if found, _, err := statSidecar(entry); found || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("statSidecar of a denied file = %t, %v, want a refused access", found, err)
	}
	_, found, err := inspectEntry(folder, filepath.Base(entry))
	if found || !errors.Is(err, fs.ErrPermission) || errors.Is(err, windows.STATUS_DELETE_PENDING) {
		t.Errorf("inspectEntry of a denied file = %t, %v, want a refused access and no pending deletion", found, err)
	}
}

// beginDeletion marks the file at path for deletion and holds the handle it
// marked it through, so that the deletion stays pending, the name still in
// its folder and every open of it refused, until the function it returns
// closes the handle and has seen the name go. The test's cleanup calls it
// otherwise. It fails the test unless an open by name answers
// STATUS_DELETE_PENDING.
func beginDeletion(t *testing.T, path string) func() {
	t.Helper()

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.DELETE|windows.SYNCHRONIZE, recordShare, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("open %s to delete it: %v", path, err)
	}
	marked, closed := false, false
	finish := func() {
		if closed {
			return
		}
		closed = true
		if err := windows.CloseHandle(handle); err != nil {
			t.Errorf("finish the deletion of %s: %v", path, err)
			return
		}
		if marked {
			waitUntilDeleted(t, path)
		}
	}
	t.Cleanup(finish)

	// FILE_DISPOSITION_INFO: one BOOLEAN, DeleteFile. os.Remove would not
	// do: it closes its handle, and the file can be gone when it returns.
	deleteFile := byte(1)
	if err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &deleteFile, uint32(unsafe.Sizeof(deleteFile))); err != nil {
		t.Fatalf("mark %s for deletion: %v", path, err)
	}
	marked = true

	if err := openByNativeName(path); !errors.Is(err, windows.STATUS_DELETE_PENDING) {
		t.Fatalf("open of %s while it is being deleted = %v, want STATUS_DELETE_PENDING: this test needs a deletion that is pending", path, err)
	}

	return finish
}

// waitUntilDeleted returns once no file has the name path, and fails the
// test when one still has it after ten seconds. It polls because the test's
// handle need not be the file's last: a virus scanner or another filter
// driver can hold one a moment longer, and nothing tells the test when it
// closes it.
func waitUntilDeleted(t *testing.T, path string) {
	t.Helper()

	const bound = 10 * time.Second
	deadline := time.After(bound)
	retry := time.NewTicker(10 * time.Millisecond)
	defer retry.Stop()
	for {
		err := openByNativeName(path)
		if errors.Is(err, windows.STATUS_OBJECT_NAME_NOT_FOUND) {
			return
		}
		select {
		case <-deadline:
			t.Errorf("%s is still there %s after its deletion: its last open answered %v", path, bound, err)
			return
		case <-retry.C:
		}
	}
}

// openByNativeName opens and closes the file at the absolute path to read
// its attributes, and returns the status Windows gave before any conversion
// to a Win32 error.
func openByNativeName(path string) error {
	name, err := windows.NewNTUnicodeString(`\??\` + path)
	if err != nil {
		return err
	}
	attributes := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attributes.Length = uint32(unsafe.Sizeof(attributes))

	var handle windows.Handle
	if err := windows.NtCreateFile(&handle, windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attributes,
		&windows.IO_STATUS_BLOCK{}, nil, 0, recordShare, windows.FILE_OPEN,
		windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0); err != nil {
		return err
	}
	return windows.CloseHandle(handle)
}
