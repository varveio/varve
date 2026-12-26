// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// LookAtPath looks at path, relative to the Filesystem root that locator
// names, before a write registers it (storage.FilesystemInspector). It walks one
// component at a time with folders opened for search only, follows no
// symbolic link and reads no contents. A path that is a symbolic link, or
// that has one among its components, is refused with INVALID_PATH; a link
// above the root is no part of the path. Each component that exists is
// returned in the spelling the disk holds for it, so that on a disk that
// ignores case one folder is one path. The look stops quietly where a
// component is missing, cannot be searched or is on another device than
// the root, and what follows is kept as given; a root it cannot open is
// looked at no further.
func (Inspector) LookAtPath(ctx context.Context, locator, path string) (string, error) {
	root, err := locatorPath(locator)
	if err != nil {
		return "", err
	}

	if err := validateCanonicalPath(path); err != nil {
		return "", err
	}

	return lookAtPath(ctx, nativeLook{}, root, path)
}

// CheckRefreshFolder refuses a path known to be a non-folder or on
// another device and returns the relative path of that entry with the error.
// It follows no link and leaves an unresolved path to the refresh, which can
// remove a missing folder from the inventory.
func (Inspector) CheckRefreshFolder(ctx context.Context, root, path string) (string, error) {
	if err := validateCanonicalPath(path); err != nil {
		return "", err
	}

	blocked, err := inspectPath(ctx, liveLook{}, root, path, checkFolder)
	if err != nil {
		return blocked, err
	}
	return "", nil
}

// lookOperations are what a look needs of a disk. Folders are opened for
// search only.
type lookOperations interface {
	openSearchRoot(context.Context, string) (directory, error)
	openSearch(directory, string) (directory, error)
	stat(directory) (fileMetadata, error)
	statAt(directory, string) (fileMetadata, error)
	diskSpelling(context.Context, directory, string, fileMetadata) string
}

type nativeLook struct {
	nativeOperations
}

func (nativeLook) openSearchRoot(ctx context.Context, root string) (directory, error) {
	return OpenSearchDirectory(ctx, root)
}

func (nativeLook) openSearch(parent directory, name string) (directory, error) {
	return openSearchAt(int(parent.Fd()), name)
}

// SpellPath returns path, a path inside the Filesystem whose top is the
// folder root on this machine, with each component that exists in the
// spelling the disk holds for it. On a disk that ignores case, lab/data
// then names lab/Data as the disk does; a disk that minds case leaves
// every component as given. It walks as LookAtPath does, one component at
// a time from root with folders opened for search only, and reads no
// contents. It never refuses: a symbolic link or junction is spelled as
// the folder holding it spells the link itself, never by its target, and
// is not entered. The walk also stops where a component is missing,
// cannot be searched or is on another device than root, and what follows
// is kept as given.
//
// With filesystemID, root is read only when it is the top of its mount
// and holds the marker naming that Filesystem, the rule a read of a
// Filesystem that requires its marker follows, and the walk starts from
// the handle the marker was read on. The whole look, the open of root
// included, takes at most spellingBudget and ends with ctx; past either
// it gives path as given and leaves a blocked open behind. A path that is
// not canonical, such as one with "..", and a root it cannot open or
// identify, are returned as given.
func SpellPath(ctx context.Context, root, filesystemID, path string) string {
	return (MarkerDisk{Locate: mounts.Locate}).SpellPath(ctx, root, filesystemID, path)
}

// withDefaultLocate returns disk with a nil Locate replaced by mounts.Locate.
func (disk MarkerDisk) withDefaultLocate() MarkerDisk {
	if disk.Locate == nil {
		disk.Locate = mounts.Locate
	}
	return disk
}

// SpellPath is SpellPath using disk's mount lookup to verify root when
// filesystemID is set. A nil Locate defaults to mounts.Locate.
func (disk MarkerDisk) SpellPath(ctx context.Context, root, filesystemID, path string) string {
	if path == "" || validateCanonicalPath(path) != nil {
		return path
	}
	disk = disk.withDefaultLocate()
	ctx, cancel := context.WithTimeout(ctx, spellingBudget)
	defer cancel()

	return spellWithin(ctx, path, func(ctx context.Context) (string, error) {
		top, err := disk.openSpellingRoot(ctx, root, filesystemID)
		if err != nil {
			return path, nil
		}
		defer top.Close()

		return inspectFrom(ctx, nativeLook{}, top, path, spellForRead)
	})
}

// SpellTop is SpellPath from root, within the same budget, only when accept
// takes what is there. That is root's mount, and its marker when root is the
// mount's top, read on the handle the walk starts from. A root whose mount
// cannot be looked up, or that accept refuses, keeps path as given.
func SpellTop(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string {
	return (MarkerDisk{Locate: mounts.Locate}).SpellTop(ctx, root, accept, path)
}

// SpellTop is SpellTop using disk's mount lookup. A nil Locate defaults to
// mounts.Locate.
func (disk MarkerDisk) SpellTop(ctx context.Context, root string, accept func(storage.TopMarker) bool, path string) string {
	return disk.spellTopWith(ctx, nativeLook{}, root, accept, path)
}

func (disk MarkerDisk) spellTopWith(ctx context.Context, look lookOperations, root string, accept func(storage.TopMarker) bool, path string) string {
	if path == "" || validateCanonicalPath(path) != nil {
		return path
	}
	disk = disk.withDefaultLocate()
	ctx, cancel := context.WithTimeout(ctx, spellingBudget)
	defer cancel()

	return spellWithin(ctx, path, func(ctx context.Context) (string, error) {
		opened, top, err := disk.open(ctx, root)
		if err != nil {
			return path, nil
		}
		defer opened.Close()
		if top.Top() {
			top = readMarkerAt(opened, top)
		}
		if !accept(top) {
			return path, nil
		}
		return inspectFrom(ctx, look, opened, path, spellForRead)
	})
}

// spellingBudget bounds SpellPath, which runs before the command's own
// time limit applies: a mount that stops answering costs a target this
// long, and the target then keeps its spelling.
const spellingBudget = 2 * time.Second

// spellWithin runs spell and gives its answer, or path when spell fails or
// ctx ends first. A spell still blocked in the system then finishes alone
// and its answer is dropped.
func spellWithin(ctx context.Context, path string, spell func(context.Context) (string, error)) string {
	answer := make(chan string, 1)
	go func() {
		spelled, err := spell(ctx)
		if err != nil || ctx.Err() != nil {
			spelled = path
		}
		answer <- spelled
	}()

	select {
	case spelled := <-answer:
		return spelled
	case <-ctx.Done():
		return path
	}
}

// openSpellingRoot opens root for search. With filesystemID it also
// requires root to be the top of its mount holding the marker that names
// that Filesystem, read on the opened handle, unless this platform cannot
// find a mount, where a read of the Filesystem checks no marker either.
func (disk MarkerDisk) openSpellingRoot(ctx context.Context, root, filesystemID string) (directory, error) {
	if filesystemID == "" {
		return OpenSearchDirectory(ctx, root)
	}
	disk = disk.withDefaultLocate()

	opened, top, err := disk.open(ctx, root)
	if errors.Is(err, mounts.ErrNoLookup) {
		return OpenSearchDirectory(ctx, root)
	}
	if err != nil {
		return nil, err
	}
	if top.Top() {
		top = readMarkerAt(opened, top)
	}
	if !top.Top() || top.State != storage.MarkerNamed || top.ID != filesystemID {
		opened.Close()
		return nil, errNotTheFilesystem
	}

	return opened, nil
}

// errNotTheFilesystem is a root whose marker does not name the Filesystem
// being spelled.
var errNotTheFilesystem = errors.New("localfs: the folder is not the top of that Filesystem")

// inspection is what inspectPath does with each component it reaches.
type inspection int

const (
	// lookBeforeWrite spells each component as the disk does and refuses
	// a symbolic link (LookAtPath).
	lookBeforeWrite inspection = iota + 1
	// checkFolder refuses a component that is not a folder on the root's
	// device (CheckRefreshFolder).
	checkFolder
	// spellForRead spells each component as the disk does and stops at a
	// symbolic link after spelling it (SpellPath).
	spellForRead
)

func lookAtPath(ctx context.Context, operations lookOperations, root, path string) (string, error) {
	return inspectPath(ctx, operations, root, path, lookBeforeWrite)
}

func inspectPath(ctx context.Context, operations lookOperations, root, path string, kind inspection) (string, error) {
	opened, err := operations.openSearchRoot(ctx, root)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return path, nil
	}
	defer opened.Close()

	return inspectFrom(ctx, operations, opened, path, kind)
}

// inspectFrom is inspectPath from root, a folder already open for search,
// which the caller keeps and closes.
func inspectFrom(ctx context.Context, operations lookOperations, root directory, path string, kind inspection) (string, error) {
	current := root
	defer func() {
		if current != root {
			current.Close()
		}
	}()
	rootInfo, err := operations.stat(current)
	if err != nil {
		return path, nil
	}

	findSpelling := kind != checkFolder
	parts := strings.Split(path, "/")
	for index, part := range parts {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		info, err := operations.statAt(current, part)
		if err != nil {
			break
		}
		if info.Mode == modeSymlink && kind != spellForRead {
			return "", symbolicLinkInPath(path, strings.Join(parts[:index+1], "/"))
		}
		if kind == checkFolder && (info.Mode != modeDirectory || info.Device != rootInfo.Device) {
			return strings.Join(parts[:index+1], "/"), apierr.New(apierr.CodeInvalidRequest, "--refresh needs a folder on this Filesystem", nil)
		}
		if info.Device != rootInfo.Device {
			break
		}
		if findSpelling {
			parts[index] = operations.diskSpelling(ctx, current, part, info)
		}
		if index == len(parts)-1 || info.Mode != modeDirectory {
			break
		}

		next, err := openOnDevice(operations, current, part, rootInfo.Device)
		if err != nil {
			break
		}
		if current != root {
			current.Close()
		}
		current = next
	}

	return strings.Join(parts, "/"), nil
}

// openOnDevice opens name in folder for search and keeps it only when the
// open descriptor is on device, so that the look reads nothing on a mount
// that took its place after the stat.
func openOnDevice(operations lookOperations, folder directory, name string, device uint64) (directory, error) {
	opened, err := operations.openSearch(folder, name)
	if err != nil {
		return nil, err
	}
	info, err := operations.stat(opened)
	if err == nil && info.Device != device {
		err = errors.New("localfs: folder is on another device")
	}
	if err != nil {
		opened.Close()
		return nil, err
	}

	return opened, nil
}

// spellingOperations supports case checks on platforms that recover spelling
// by listing the parent folder.
type spellingOperations interface {
	statAt(directory, string) (fileMetadata, error)
	// eachName gives the folder's names to yield, a few at a time, until
	// yield returns false or the names end.
	eachName(ctx context.Context, folder directory, yield func(string) bool) error
}

// maxSpellingNames bounds how many names of one folder diskSpelling reads;
// a folder with more keeps the spelling as given.
const maxSpellingNames = 100_000

// diskSpelling is the name the folder holds for part, whose stat is info.
// Only a disk that answers part with its case swapped with the same entry
// ignores case, and only there are the folder's names read. A name exactly
// part is kept, and an entry whose identity the platform does not report
// keeps the spelling as given.
func diskSpelling(ctx context.Context, operations spellingOperations, folder directory, part string, info fileMetadata) string {
	swapped := swapCase(part)
	if swapped == part {
		return part
	}
	other, err := operations.statAt(folder, swapped)
	if err != nil || !sameEntry(info, other) {
		return part
	}

	return entryName(ctx, operations, folder, part, info)
}

// entryName is the name the folder resolves to the entry info is, which is
// the disk's answer and not Go's case rules. The names are read as a
// stream, which ends early at a name exactly part, kept as given. Names Go
// equates with part come first, and the first that is the entry is its
// name. Another name, such as Straße for STRASSE on a disk that folds case
// fully, is the entry's name only when no other name is that entry: two
// names of one entry are hard links, and part is kept as given. Whichever
// name is found, part must still resolve to the entry once the names are
// read, so that a hard link left behind by a removed entry is never taken
// for its name. A folder that cannot be read in full within
// maxSpellingNames, or before ctx ends, keeps part as given.
func entryName(ctx context.Context, operations spellingOperations, folder directory, part string, info fileMetadata) string {
	isEntry := func(name string) bool {
		found, err := operations.statAt(folder, name)
		return err == nil && sameEntry(info, found)
	}

	var exact, tooMany bool
	var folded, other string
	others := 0
	read := 0
	err := operations.eachName(ctx, folder, func(name string) bool {
		read++
		switch {
		case read > maxSpellingNames || ctx.Err() != nil:
			tooMany = true
			return false
		case name == part:
			exact = true
			return false
		case strings.EqualFold(name, part):
			if folded == "" && isEntry(name) {
				folded = name
			}
		case folded == "" && others < 2 && isEntry(name):
			other = name
			others++
		}
		return true
	})
	if err != nil || exact || tooMany {
		return part
	}

	spelling := folded
	if spelling == "" && others == 1 {
		spelling = other
	}
	if spelling == "" || !isEntry(part) || !isEntry(spelling) {
		return part
	}

	return spelling
}

func sameEntry(left, right fileMetadata) bool {
	return left.Inode != 0 && left.Device == right.Device && left.Inode == right.Inode
}

func swapCase(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsUpper(r) {
			return unicode.ToLower(r)
		}
		return unicode.ToUpper(r)
	}, name)
}

func symbolicLinkInPath(path, link string) error {
	message := fmt.Sprintf(`"%s" is a symbolic link, which is never registered or followed`, path)
	if link != path {
		message = fmt.Sprintf(`"%s" has a symbolic link at "%s", which is never followed`, path, link)
	}

	return apierr.New(apierr.CodeInvalidPath, message, map[string]any{"path": path})
}
