// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/mounts"
)

// Place is where a native path is: the mount point it is on and its path
// within that mount, in the mount's own spelling.
type Place struct {
	// Point is the mount point of the mount the path's deepest existing
	// directory is on.
	Point string
	// Relative is the path within that mount: the directory's verified path
	// joined with the components below it.
	Relative string
	// Mount identifies the mount found, "" where it has none. A later look at
	// the mount's top is of the same mount only when it finds the same.
	Mount string
	// Unreached is the end of the path from the first component that is
	// missing, no directory or a symlink. It is "" when every component was
	// opened.
	Unreached string
	// Located is false where the platform has no mount lookup; Point is then
	// the volume root and Relative is the path within it.
	Located bool
}

// LocatePath finds where an absolute, clean native path is. It opens the
// deepest existing directory of the path from the root, one component at a
// time for search only and without following a symlink, and finds the mount
// that directory is on. The existing part ends before a component that does
// not exist, is not a directory, or is a symlink; on Windows a volume
// mounted in a folder is crossed as a mount is on Unix, and any other
// reparse point ends it. Any other failure to look a component up or open
// it fails, naming the directory, since a directory that cannot be entered
// is not the end of the path.
func LocatePath(ctx context.Context, path string, locate OpenedLocator) (Place, error) {
	root, components, err := splitAbsolutePath(path)
	if err != nil {
		return Place{}, err
	}
	current, err := OpenSearchDirectory(ctx, root)
	if err != nil {
		return Place{}, fmt.Errorf("open %s: %w", root, err)
	}
	defer func() { current.Close() }()

	reached := 0
	directory := root
	for _, component := range components {
		if err := ctx.Err(); err != nil {
			return Place{}, err
		}
		info, err := statFileAt(int(current.Fd()), component)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return Place{}, fmt.Errorf("look up %s in %s: %w", component, directory, err)
		}
		var next *os.File
		switch info.Mode {
		case modeDirectory:
			next, err = openSearchAt(int(current.Fd()), component)
		case modeSymlink:
			next, err = searchMountedVolume(int(current.Fd()), component)
		}
		if err != nil {
			return Place{}, fmt.Errorf("open %s: %w", filepath.Join(directory, component), err)
		}
		if next == nil {
			break
		}
		current.Close()
		current = next
		directory = filepath.Join(directory, component)
		reached++
	}

	below := strings.Join(components[reached:], "/")
	location, err := locate(ctx, current, directory)
	if errors.Is(err, mounts.ErrNoLookup) {
		return Place{Point: root, Relative: strings.Join(components, "/")}, nil
	}
	if err != nil {
		return Place{}, err
	}

	relative := location.Path
	if below != "" {
		if relative == "" {
			relative = below
		} else {
			relative += "/" + below
		}
	}

	return Place{Point: location.Point, Relative: relative, Mount: location.Mount, Unreached: below, Located: true}, nil
}

// splitAbsolutePath separates an operating-system path into its anchor and
// the components to open relative to it.
func splitAbsolutePath(path string) (string, []string, error) {
	if !filepath.IsAbs(path) {
		return "", nil, errors.New("localfs: directory must be absolute")
	}
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	root := volume + string(filepath.Separator)
	tail := strings.Trim(path[len(volume):], string(filepath.Separator))
	if tail == "" {
		return root, nil, nil
	}
	return root, strings.Split(tail, string(filepath.Separator)), nil
}

// DeviceOf is the device of the directory at path. It follows symbolic links,
// as a program that writes there does.
func DeviceOf(path string) (uint64, error) {
	opened, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer opened.Close()

	info, err := statFile(int(opened.Fd()))
	return info.Device, err
}
