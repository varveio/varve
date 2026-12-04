// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"errors"
	"strings"
)

// Location is where a directory is: the mount the reading process reaches
// for it, and the directory's path within that mount.
type Location struct {
	// Point is the absolute mount point.
	Point string

	// Path is the directory's slash-separated path within the mount, empty
	// when the directory is the mount's top.
	Path string

	// Mount identifies the mount itself, so two mounts at one point differ:
	// the mount ID on Linux, the volume's filesystem ID on macOS.
	Mount string
}

// Top reports whether the directory is the top of its mount.
func (location Location) Top() bool {
	return location.Path == ""
}

// ErrNoLookup reports a platform without a mount lookup. Only the build
// without one returns it; a failed lookup on Linux or macOS never does.
var ErrNoLookup = errors.New("this platform has no mount lookup")

// ErrUnverified reports a directory whose mount, or whose path within it,
// could not be confirmed against the directory the process opened.
var ErrUnverified = errors.New("the mount of the folder could not be verified")

// locateIn returns the mount a path lookup of directory reaches in table, an
// absolute directory with no symlink in it: of the mounts the lookup reaches
// (uncovered), the one with the deepest mount point that contains directory
// by path components, and directory's path within it. It reports false when
// no reached mount contains directory.
func locateIn(table []Mount, directory string) (Mount, string, bool) {
	var found Mount
	ok := false
	for _, mount := range uncovered(table) {
		if !inTree(mount.Point, directory) {
			continue
		}
		if !ok || len(components(mount.Point)) >= len(components(found.Point)) {
			found = mount
			ok = true
		}
	}
	if !ok {
		return Mount{}, "", false
	}

	return found, relativeWithin(found.Point, directory), true
}

// relativeWithin is path's slash-separated path below tree, which contains
// it, empty when path is tree.
func relativeWithin(tree, path string) string {
	if path == tree {
		return ""
	}
	if tree == "/" {
		return strings.TrimPrefix(path, "/")
	}

	return strings.TrimPrefix(path, tree+"/")
}
