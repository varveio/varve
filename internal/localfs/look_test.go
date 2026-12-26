// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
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
	// entersLinks opens a link that has entries as the folder it leads
	// to, as an open that follows links would.
	entersLinks bool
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
	enters := entry.mode == modeDirectory || (disk.entersLinks && entry.mode == modeSymlink && entry.entries != nil)
	if !enters || entry.unsearch {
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

func (disk memoryDisk) eachName(_ context.Context, folder directory, yield func(string) bool) error {
	names, err := disk.names(folder)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !yield(name) {
			return nil
		}
	}
	return nil
}

func (look memoryDisk) diskSpelling(ctx context.Context, folder directory, part string, info fileMetadata) string {
	return diskSpelling(ctx, look, folder, part, info)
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

// TestLookAtPathRefusesASymbolicLink looks at a path that is a symbolic
// link, and at paths through one, on a disk that ignores case: each is
// INVALID_PATH naming the path as given, and the message names the link
// in the disk's spelling of the folders above it.
func TestLookAtPathRefusesASymbolicLink(t *testing.T) {
	for _, test := range []struct{ path, message string }{
		{"Atlas/latest", `"Atlas/latest" is a symbolic link, which is never registered or followed`},
		{"atlas/LATEST/below", `"atlas/LATEST/below" has a symbolic link at "Atlas/LATEST", which is never followed`},
		{"atlas/private/link", `"atlas/private/link" has a symbolic link at "Atlas/Private/link", which is never followed`},
	} {
		_, err := lookAtPath(t.Context(), newMemoryDisk(true), "/disk", test.path)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
			t.Fatalf("look at %q: %v; want INVALID_PATH", test.path, err)
		}
		if failure.Message() != test.message || fmt.Sprint(failure.Details()) != fmt.Sprintf("map[path:%s]", test.path) {
			t.Errorf("look at %q: %q %v; want %q naming the path", test.path, failure.Message(), failure.Details(), test.message)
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

func TestSpellPathForARead(t *testing.T) {
	for _, test := range []struct {
		name        string
		ignoresCase bool
		path, want  string
	}{
		{"each existing component as the disk spells it", true, "atlas/runs/42", "Atlas/Runs/42"},
		{"a parent typed in another case", true, "ATLAS/Runs", "Atlas/Runs"},
		{"a missing tail as given", true, "atlas/RUNS/43/More", "Atlas/Runs/43/More"},
		{"a link spelled as its folder holds it and not entered", true, "atlas/LATEST/below", "Atlas/latest/below"},
		{"a link as the last component", true, "ATLAS/Latest", "Atlas/latest"},
		{"a link in a folder it may not list as given", true, "atlas/private/link/x", "Atlas/Private/link/x"},
		{"another device is neither spelled nor entered", true, "MOUNTED/latest", "MOUNTED/latest"},
		{"a disk that minds case keeps every component", false, "atlas/runs/42", "atlas/runs/42"},
		{"a disk that minds case keeps a link as given", false, "Atlas/LATEST", "Atlas/LATEST"},
		{"two folders that differ in case are two folders", false, "data", "data"},
	} {
		t.Run(test.name, func(t *testing.T) {
			disk := newMemoryDisk(test.ignoresCase)
			disk.entersLinks = true
			latest := disk.root.entries["Atlas"].entries["latest"]
			latest.entries = map[string]*diskEntry{"Below": {mode: modeDirectory, inode: 19}}

			got, err := inspectPath(t.Context(), disk, "/disk", test.path, spellForRead)
			if err != nil || got != test.want {
				t.Fatalf("spell %q = %q, %v; want %q", test.path, got, err, test.want)
			}
		})
	}
}

// TestSpellPathKeepsWhatItCannotSpell checks the paths SpellPath returns
// as given on this machine's disk: one that is not canonical, with ".." or
// a leading "/", is no way out of the root, and on a disk that minds case
// another spelling of an existing folder names nothing. A link leading out
// of the root is never followed.
func TestSpellPathKeepsWhatItCannotSpell(t *testing.T) {
	requireLocatorSyntax(t)
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "Secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "root")
	if err := os.MkdirAll(filepath.Join(root, "Lab", "Data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "Lab", "out")); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"", "Lab/Data", "Lab/Data/missing/More", "Lab/out/Secret", "Lab/out/secret", "../root/Lab", "Lab/../../x", "/Lab", "Lab//Data", "Lab/./Data"} {
		if got := SpellPath(t.Context(), root, "", path); got != path {
			t.Errorf("SpellPath(%q) = %q; want it as given", path, got)
		}
	}
	if got := SpellPath(t.Context(), filepath.Join(root, "missing"), "", "Lab"); got != "Lab" {
		t.Errorf("SpellPath under a missing root = %q; want it as given", got)
	}
}

// TestSpellPathFollowsThisDisk asks the disk of a temporary folder, not Go,
// whether it ignores case: where it does, as on Windows and a default Mac
// volume, a path typed in another case takes the names the folders hold,
// a parent included, and a missing tail stays as typed; where it minds
// case, as on Linux, the path is returned as typed.
func TestSpellPathFollowsThisDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "Lab", "Data"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(root, "lAB"))
	ignoresCase := err == nil

	for _, test := range []struct{ path, folding string }{
		{"lab/data", "Lab/Data"},
		{"LAB/Data", "Lab/Data"},
		{"Lab/DATA/missing/More", "Lab/Data/missing/More"},
		{"Lab/Data", "Lab/Data"},
	} {
		want := test.path
		if ignoresCase {
			want = test.folding
		}
		if got := SpellPath(t.Context(), root, "", test.path); got != want {
			t.Errorf("SpellPath(%q) = %q; want %q (disk ignores case: %t)", test.path, got, want, ignoresCase)
		}
	}
}

// TestLookAtPathKeepsAHardLinkLeftByARemovedName removes notes after the
// look has found it as notes and, its case swapped, as NOTES, a hard link
// to it on a disk that minds case, and before it lists the folder. NOTES is
// then the only name Go equates with notes, and is the entry; the look
// keeps notes, which no longer resolves, and does not take NOTES for it.
func TestLookAtPathKeepsAHardLinkLeftByARemovedName(t *testing.T) {
	notes := &diskEntry{mode: modeRegular, inode: 2}
	root := &diskEntry{
		mode:    modeDirectory,
		inode:   1,
		entries: map[string]*diskEntry{"notes": notes, "NOTES": notes},
	}
	root.onList = func() { delete(root.entries, "notes") }

	for _, kind := range []inspection{lookBeforeWrite, spellForRead} {
		got, err := inspectPath(t.Context(), memoryDisk{root: root}, "/disk", "notes", kind)
		if err != nil || got != "notes" {
			t.Fatalf("look at %q = %q, %v; want %q", "notes", got, err, "notes")
		}
		root.entries["notes"] = notes
	}
}

// TestSpellingAFolderStopsAtItsBound reads a folder of more names than the
// look reads, every one another name of the entry, so that only reading
// them all could choose one; the look keeps the spelling as given.
func TestSpellingAFolderStopsAtItsBound(t *testing.T) {
	data := &diskEntry{mode: modeDirectory, inode: 2}
	entries := map[string]*diskEntry{"Data": data}
	for i := range maxSpellingNames {
		entries[fmt.Sprintf("x%06d", i)] = &diskEntry{mode: modeRegular, inode: uint64(3 + i)}
	}
	disk := memoryDisk{root: &diskEntry{mode: modeDirectory, inode: 1, entries: entries}, fold: fullFold}

	if got, err := inspectPath(t.Context(), disk, "/disk", "data", spellForRead); err != nil || got != "data" {
		t.Fatalf("spell %q = %q, %v; want it as given", "data", got, err)
	}
	delete(entries, "x000000")
	if got, err := inspectPath(t.Context(), disk, "/disk", "data", spellForRead); err != nil || got != "Data" {
		t.Fatalf("spell %q within the bound = %q, %v; want %q", "data", got, err, "Data")
	}
}

// TestSpellingGivesUpOnAStalledDisk spells a path whose root never opens,
// as on a mount that stopped answering: the look gives the path as given
// once its time is up, and does not wait for the open.
func TestSpellingGivesUpOnAStalledDisk(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	done := make(chan string, 1)
	go func() {
		done <- spellWithin(ctx, "lab/data", func(context.Context) (string, error) {
			<-release
			return "Lab/Data", nil
		})
	}()
	select {
	case got := <-done:
		if got != "lab/data" {
			t.Fatalf("spelled a stalled disk as %q; want the path as given", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the look waited on a stalled disk")
	}
}

// TestSpellingReadsOnlyTheMarkedFilesystem opens the root a Filesystem that
// requires its marker is spelled from: only the top of its mount holding
// the marker that names it, as a read of that Filesystem requires. A disk
// put in its place, with no marker or another's, and a folder below the
// top are not it.
func TestSpellingReadsOnlyTheMarkedFilesystem(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	below := filepath.Join(root, "below")
	if err := os.Mkdir(below, 0o700); err != nil {
		t.Fatal(err)
	}
	disk := MarkerDisk{Locate: PathMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		relative, err := filepath.Rel(root, directory)
		if relative == "." {
			relative = ""
		}
		return mounts.Location{Point: root, Path: filepath.ToSlash(relative), Mount: "test"}, err
	})}
	const id, other = "fs_d6jc2s8fctc5g3p2m7g0", "fs_d6jc2s8fctc5g3p2m7k0"
	opens := func(directory, filesystemID string) bool {
		opened, err := disk.openSpellingRoot(t.Context(), directory, filesystemID)
		if err == nil {
			opened.Close()
		}
		return err == nil
	}

	if opens(root, id) {
		t.Error("a top with no marker was taken for the Filesystem")
	}
	for _, marker := range []struct {
		folder, id string
	}{{root, other}, {below, id}} {
		if err := os.WriteFile(filepath.Join(marker.folder, MarkerName), []byte(marker.id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if opens(root, id) || opens(below, id) {
		t.Error("another Filesystem's top, or a folder below a top, was taken for the Filesystem")
	}
	if err := os.WriteFile(filepath.Join(root, MarkerName), []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !opens(root, id) || !opens(root, "") {
		t.Error("the Filesystem's own top, or a root with no marker asked for, did not open")
	}
}

// TestZeroMarkerDiskSpellDefaultsToMountsLocate checks that a zero-value
// MarkerDisk uses mounts.Locate in SpellPath and SpellTop rather than failing
// with mounts.ErrNoLookup.
func TestZeroMarkerDiskSpellDefaultsToMountsLocate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	below := filepath.Join(root, "below")
	if err := os.Mkdir(below, 0o700); err != nil {
		t.Fatal(err)
	}
	wantLocation, err := LocateMount(t.Context(), below)
	if errors.Is(err, mounts.ErrNoLookup) {
		t.Skip("platform has no mount lookup")
	}
	if err != nil {
		t.Fatal(err)
	}

	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	if err := os.WriteFile(filepath.Join(below, MarkerName), []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if opened, err := (MarkerDisk{}).openSpellingRoot(t.Context(), below, id); err == nil {
		opened.Close()
		t.Error("MarkerDisk{}.openSpellingRoot accepted a non-mount-top folder as a marked Filesystem")
	} else if !errors.Is(err, errNotTheFilesystem) {
		t.Errorf("MarkerDisk{}.openSpellingRoot error = %v, want errNotTheFilesystem", err)
	}
	if got := (MarkerDisk{}).SpellPath(t.Context(), below, id, "missing"); got != "missing" {
		t.Errorf("MarkerDisk{}.SpellPath = %q, want path as given", got)
	}

	var accepted bool
	var gotTop storage.TopMarker
	_ = (MarkerDisk{}).SpellTop(t.Context(), below, func(top storage.TopMarker) bool {
		accepted = true
		gotTop = top
		return false
	}, "missing")
	if !accepted {
		t.Fatal("MarkerDisk{}.SpellTop did not invoke accept; nil Locate was not defaulted to mounts.Locate")
	}
	if gotTop.Location != wantLocation {
		t.Errorf("MarkerDisk{}.SpellTop location = %+v, want %+v", gotTop.Location, wantLocation)
	}
}
