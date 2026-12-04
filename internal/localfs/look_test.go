// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// diskEntry is one entry of a disk held in memory. Its device is the
// root's, 1, unless set; opensOn is the device a descriptor opened on it
// reports when that differs, as for a mount made after the stat; onList
// runs as a folder's names are read, as for a change made before the
// listing.
type diskEntry struct {
	mode     fileMode
	device   uint64
	opensOn  uint64
	inode    uint64
	entries  map[string]*diskEntry
	unlisted bool
	unsearch bool
	onList   func()
}

func (entry *diskEntry) metadata() fileMetadata {
	device := entry.device
	if device == 0 {
		device = 1
	}
	return fileMetadata{Mode: entry.mode, Device: device, Inode: entry.inode}
}

type diskFolder struct{ entry *diskEntry }

func (diskFolder) Close() error { return nil }

func (diskFolder) Fd() uintptr { return 0 }

// memoryDisk answers a look from memory. A disk with a fold finds an entry
// by any name of the same fold, as such a disk's lookups do, while the
// names of a folder keep the spelling they were made with.
type memoryDisk struct {
	root *diskEntry
	fold func(string) string
}

// fullFold folds case as a disk that also equates ß with ss does.
func fullFold(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), "ß", "ss")
}

func (disk memoryDisk) find(folder directory, name string) (*diskEntry, error) {
	entries := folder.(diskFolder).entry.entries
	if entry, ok := entries[name]; ok {
		return entry, nil
	}
	for spelled, entry := range entries {
		if disk.fold != nil && disk.fold(spelled) == disk.fold(name) {
			return entry, nil
		}
	}
	return nil, os.ErrNotExist
}

func (disk memoryDisk) openSearchRoot(context.Context, string) (directory, error) {
	return diskFolder{disk.root}, nil
}

func (disk memoryDisk) openSearch(parent directory, name string) (directory, error) {
	entry, err := disk.find(parent, name)
	if err != nil {
		return nil, err
	}
	if entry.mode != modeDirectory || entry.unsearch {
		return nil, errors.New("not a folder it may search")
	}
	return diskFolder{entry}, nil
}

func (disk memoryDisk) stat(folder directory) (fileMetadata, error) {
	entry := folder.(diskFolder).entry
	metadata := entry.metadata()
	if entry.opensOn != 0 {
		metadata.Device = entry.opensOn
	}
	return metadata, nil
}

func (disk memoryDisk) statAt(parent directory, name string) (fileMetadata, error) {
	entry, err := disk.find(parent, name)
	if err != nil {
		return fileMetadata{}, err
	}
	return entry.metadata(), nil
}

func (disk memoryDisk) names(folder directory) ([]string, error) {
	entry := folder.(diskFolder).entry
	if entry.unlisted {
		return nil, os.ErrPermission
	}
	if entry.onList != nil {
		entry.onList()
	}
	var names []string
	for name := range entry.entries {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

func (look memoryDisk) diskSpelling(_ context.Context, folder directory, part string, info fileMetadata) string {
	return diskSpelling(look, folder, part, info)
}

// newMemoryDisk holds Atlas/Runs/42, Atlas/notes.txt, a link Atlas/latest,
// a folder Atlas/Private that may be searched and not listed, holding a
// link Link and a folder Data, and a folder Atlas/Locked that may not be
// searched. Mounted is another device's folder, holding a link, and
// Swapped a folder whose open reaches another device. A disk that minds
// case also holds two folders, data and DATA, and two names of one file,
// notes and NOTES. One that ignores case holds Straße, and two names of
// one file, Maße and alias.
func newMemoryDisk(ignoresCase bool) memoryDisk {
	folder := func(inode uint64, entries map[string]*diskEntry) *diskEntry {
		return &diskEntry{mode: modeDirectory, inode: inode, entries: entries}
	}
	runs := folder(3, map[string]*diskEntry{"42": folder(4, nil)})
	private := folder(9, map[string]*diskEntry{
		"Link": {mode: modeSymlink, inode: 10},
		"Data": folder(11, nil),
	})
	private.unlisted = true
	locked := folder(12, map[string]*diskEntry{"x": folder(13, nil)})
	locked.unsearch = true
	atlas := folder(2, map[string]*diskEntry{
		"Runs":      runs,
		"notes.txt": {mode: modeRegular, inode: 5},
		"latest":    {mode: modeSymlink, inode: 6},
		"Private":   private,
		"Locked":    locked,
	})
	mounted := folder(1, map[string]*diskEntry{"latest": {mode: modeSymlink, device: 2, inode: 2}})
	mounted.device = 2
	swapped := folder(14, map[string]*diskEntry{"latest": {mode: modeSymlink, inode: 15}})
	swapped.opensOn = 3
	entries := map[string]*diskEntry{"Atlas": atlas, "Mounted": mounted, "Swapped": swapped}
	if !ignoresCase {
		entries["data"] = folder(7, nil)
		entries["DATA"] = folder(8, nil)
		notes := &diskEntry{mode: modeRegular, inode: 16}
		entries["notes"], entries["NOTES"] = notes, notes
		return memoryDisk{root: folder(1, entries)}
	}
	entries["Straße"] = folder(17, nil)
	measures := &diskEntry{mode: modeRegular, inode: 18}
	entries["Maße"], entries["alias"] = measures, measures
	return memoryDisk{root: folder(1, entries), fold: fullFold}
}

func TestLookAtPathComponentGrammar(t *testing.T) {
	requireLocatorSyntax(t)
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	locator := fileLocator(root)
	inspector := Inspector{}

	for _, path := range []string{"../child", "a//b", "/child", "."} {
		got, err := inspector.LookAtPath(t.Context(), locator, path)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
			t.Errorf("LookAtPath(%q) = %q, %v; want INVALID_PATH", path, got, err)
		}
	}

	const relative = "a/b"
	if got, err := inspector.LookAtPath(t.Context(), locator, relative); got != relative || err != nil {
		t.Errorf("LookAtPath(%q) = %q, %v; want %q, nil", relative, got, err, relative)
	}
}

func TestLookAtPathSpelling(t *testing.T) {
	for _, test := range []struct {
		name        string
		ignoresCase bool
		path, want  string
	}{
		{"each existing component as the disk spells it", true, "atlas/runs/42", "Atlas/Runs/42"},
		{"a missing tail as given", true, "ATLAS/runs/43/more", "Atlas/Runs/43/more"},
		{"below a file as given", true, "atlas/NOTES.TXT/x", "Atlas/notes.txt/x"},
		{"a disk that minds case keeps the request's", false, "atlas/runs", "atlas/runs"},
		{"two spellings on a disk that minds case are two folders", false, "DATA", "DATA"},
		{"a second name of one file on a disk that minds case is not the given one", false, "NOTES", "NOTES"},
		{"a name the disk equates beyond Go's case rules", true, "STRASSE", "Straße"},
		{"that name as it is spelled", true, "Straße", "Straße"},
		{"two names of one file leave the spelling as given", true, "MASSE", "MASSE"},
		{"a folder it may not list keeps what is below as given", true, "atlas/private/data", "Atlas/Private/data"},
		{"a folder it may not search keeps what is below as given", true, "atlas/locked/x", "Atlas/Locked/x"},
		{"another device is neither spelled nor entered", true, "MOUNTED/latest", "MOUNTED/latest"},
		{"an open that reaches another device is not entered", true, "swapped/latest", "Swapped/latest"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := lookAtPath(t.Context(), newMemoryDisk(test.ignoresCase), "/disk", test.path)
			if err != nil || got != test.want {
				t.Fatalf("look at %q = %q, %v; want %q", test.path, got, err, test.want)
			}
		})
	}
}

func TestLookAtPathRefusesASymbolicLink(t *testing.T) {
	for _, path := range []string{"Atlas/latest", "atlas/LATEST/below", "atlas/private/link"} {
		_, err := lookAtPath(t.Context(), newMemoryDisk(true), "/disk", path)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
			t.Fatalf("look at %q: %v; want INVALID_PATH", path, err)
		}
	}
}

// TestLookAtPathKeepsARemovedEntryAsGiven removes Notes after the look has
// found it as notes and NOTES and before it lists the folder, leaving a hard
// link archive: the look keeps notes and does not take archive for it.
func TestLookAtPathKeepsARemovedEntryAsGiven(t *testing.T) {
	notes := &diskEntry{mode: modeRegular, inode: 2}
	root := &diskEntry{
		mode:    modeDirectory,
		inode:   1,
		entries: map[string]*diskEntry{"Notes": notes, "archive": notes},
	}
	root.onList = func() { delete(root.entries, "Notes") }

	got, err := lookAtPath(t.Context(), memoryDisk{root: root, fold: fullFold}, "/disk", "notes")
	if err != nil || got != "notes" {
		t.Fatalf("look at %q = %q, %v; want %q", "notes", got, err, "notes")
	}
}
