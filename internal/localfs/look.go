// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/varveio/varve/internal/apierr"
)

// LookAtPath looks at path, relative to the Filesystem root that locator
// names, before a write registers it (storage.PathLook). It walks one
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

	blocked, err := inspectPath(ctx, liveLook{}, root, path, false)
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

func lookAtPath(ctx context.Context, operations lookOperations, root, path string) (string, error) {
	return inspectPath(ctx, operations, root, path, true)
}

func inspectPath(ctx context.Context, operations lookOperations, root, path string, findSpelling bool) (string, error) {
	current, err := operations.openSearchRoot(ctx, root)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return path, nil
	}
	defer func() { current.Close() }()
	rootInfo, err := operations.stat(current)
	if err != nil {
		return path, nil
	}

	parts := strings.Split(path, "/")
	for index, part := range parts {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		info, err := operations.statAt(current, part)
		if err != nil {
			break
		}
		if info.Mode == modeSymlink {
			return "", symbolicLinkInPath(path, strings.Join(parts[:index+1], "/"))
		}
		if !findSpelling && (info.Mode != modeDirectory || info.Device != rootInfo.Device) {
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
		current.Close()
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
	names(directory) ([]string, error)
}

// diskSpelling is the name the folder holds for part, whose stat is info.
// Only a disk that answers part with its case swapped with the same entry
// ignores case, and only there are the folder's names read. A name exactly
// part is kept, and an entry whose identity the platform does not report
// keeps the spelling as given.
func diskSpelling(operations spellingOperations, folder directory, part string, info fileMetadata) string {
	swapped := swapCase(part)
	if swapped == part {
		return part
	}
	other, err := operations.statAt(folder, swapped)
	if err != nil || !sameEntry(info, other) {
		return part
	}

	names, err := operations.names(folder)
	if err != nil || slices.Contains(names, part) {
		return part
	}

	return entryName(operations, folder, part, info, names)
}

// entryName is the name among names that the folder resolves to the entry
// info is, which is the disk's answer and not Go's case rules. Names Go
// equates with part are tried first, and the first that is the entry is
// its name. Another name, such as Straße for STRASSE on a disk that folds
// case fully, is the entry's name only when no other name is that entry:
// two names of one entry are hard links, and part is kept as given. It is
// also kept when part no longer resolves to the entry once the names are
// read, so that a hard link left behind by a removed entry is never taken
// for its name.
func entryName(operations spellingOperations, folder directory, part string, info fileMetadata, names []string) string {
	isEntry := func(name string) bool {
		found, err := operations.statAt(folder, name)
		return err == nil && sameEntry(info, found)
	}

	var others []string
	for _, name := range names {
		if !strings.EqualFold(name, part) {
			others = append(others, name)
			continue
		}
		if isEntry(name) {
			return name
		}
	}

	spelling := ""
	for _, name := range others {
		if !isEntry(name) {
			continue
		}
		if spelling != "" {
			return part
		}
		spelling = name
	}
	if spelling == "" || !isEntry(part) {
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
