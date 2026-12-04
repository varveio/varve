// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/testtemp"
)

// TestAHomeSpelledByItsShortNameGetsOwnRows names the home by the short
// name Windows gives a long folder name: it is the same folder, so its own
// rows are written, while a home reached through a junction still gets none.
func TestAHomeSpelledByItsShortNameGetsOwnRows(t *testing.T) {
	long := filepath.Join(t.TempDir(), "a folder with a long name")
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	short := shortPath(t, long)
	if filepath.Base(short) == filepath.Base(long) {
		t.Skip("the volume gives no short names")
	}

	if _, ok := ownHome(t.Context(), Home(short)); !ok {
		t.Fatalf("home %s, the short name of %s, gets no own rows", short, long)
	}

	link := filepath.Join(t.TempDir(), "home")
	testtemp.DirectoryLink(t, long, link)
	if _, ok := ownHome(t.Context(), Home(link)); ok {
		t.Fatalf("home %s, reached through a junction, gets own rows", link)
	}
}

// shortPath is path with each component Windows has a short name for
// spelled by that name.
func shortPath(t *testing.T, path string) string {
	t.Helper()
	long, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(long, &buffer[0], uint32(len(buffer)))
	if err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(buffer[:n])
}
