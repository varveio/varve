// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// spaceOnDisk is the size NTFS allocates to a directory, as reported by its handle.
func spaceOnDisk(t *testing.T, path string) int64 {
	t.Helper()

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)

	var info struct {
		allocation int64
		endOfFile  int64
		links      uint32
		deleted    uint8
		directory  uint8
	}
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	return info.allocation
}

// recordForHomeSwap captures the own-folder writer from a real directory
// before it is moved. On Windows the fixture keeps its open database
// outside that directory so SQLite's handles cannot block the move.
func recordForHomeSwap(t *testing.T) (*v1Record, Home, string) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "outer")
	home := Home(filepath.Join(parent, homeName))
	if err := os.MkdirAll(filepath.Dir(home.DatabasePath()), 0o700); err != nil {
		t.Fatal(err)
	}

	backend, closeRecord, err := OpenBackendWith(t.Context(), Home(t.TempDir()), "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})
	backend.FilesystemAdded = newOwnFolders(home, backend.Service, nil).FilesystemAdded
	return v1Over(t, backend, home), home, parent
}

func holdRetentionFiles(t *testing.T, folder string) {
	t.Helper()

	// Go opens the manifest without FILE_SHARE_DELETE. Retention can read
	// around it but cannot remove it or its containing folder.
	file, err := os.Open(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
}

func substituteListingFolder(t *testing.T, record *v1Record, closeRecord *func() error, folder string) *v1Record {
	t.Helper()

	// Windows denies the rename while the record holds the listing open.
	closeListing := *closeRecord
	*closeRecord = nil
	if err := closeListing(); err != nil {
		t.Fatal(err)
	}
	linkListingFolder(t, folder)
	return openV1RecordAt(t, record.home)
}
