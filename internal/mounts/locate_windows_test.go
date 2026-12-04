// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// openFolder opens directory as the lookup's callers do: the folder itself,
// with no reparse point followed.
func openFolder(t *testing.T, directory string) *os.File {
	t.Helper()
	name, err := windows.UTF16PtrFromString(directory)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	opened := os.NewFile(uintptr(handle), directory)
	t.Cleanup(func() { opened.Close() })
	return opened
}

func TestLocateFindsTheDriveAFolderIsOn(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "données partagées")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	drive := filepath.VolumeName(directory) + `\`

	location, err := Locate(context.Background(), openFolder(t, directory), directory)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.ToSlash(strings.TrimPrefix(directory, drive))
	if location.Point != drive || location.Path != want {
		t.Fatalf("location = %+v, want point %s and path %s", location, drive, want)
	}
	if !strings.HasPrefix(location.Mount, `\\?\Volume{`) {
		t.Fatalf("mount = %q, want the volume's GUID name", location.Mount)
	}

	top, err := Locate(context.Background(), openFolder(t, drive), drive)
	if err != nil {
		t.Fatal(err)
	}
	if top.Point != drive || !top.Top() || top.Mount != location.Mount {
		t.Fatalf("drive root = %+v, want the top of %s on %s", top, drive, location.Mount)
	}
}

func TestLocateRefusesAPathThatIsNotTheOpenedFolder(t *testing.T) {
	directory := t.TempDir()
	deeper := filepath.Join(directory, "elsewhere")

	_, err := Locate(context.Background(), openFolder(t, directory), deeper)
	if !errors.Is(err, ErrUnverified) {
		t.Fatalf("err = %v, want ErrUnverified", err)
	}
}
