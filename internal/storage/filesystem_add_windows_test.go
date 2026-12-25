// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build windows

package storage

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/mounts"
)

func TestMountedFolderLooksUpLowercaseDriveRoot(t *testing.T) {
	const requestedRoot = `c:\`
	const resolvedRoot = `C:\`
	var lookupRoot string
	service := &Service{
		files:   driveRootInspector{},
		markers: struct{ MarkerDisk }{},
		locateMount: func(_ context.Context, root string) (mounts.Location, error) {
			lookupRoot = root
			return mounts.Location{Point: root}, nil
		},
	}

	_, err := service.mountedFolder(t.Context(), requestedRoot, "filesystem.path")
	if lookupRoot != resolvedRoot {
		t.Fatalf("mount lookup for %q received %q, want %q (mountedFolder error: %v)", requestedRoot, lookupRoot, resolvedRoot, err)
	}
	if err != nil {
		t.Fatalf("mountedFolder(%q): %v", requestedRoot, err)
	}
}

type driveRootInspector struct {
	FilesystemInspector
}

func (driveRootInspector) InspectFilesystem(locator string) (FilesystemRegistration, error) {
	// Windows EvalSymlinks returns the drive letter in uppercase.
	return FilesystemRegistration{DeclaredLocator: locator, CurrentLocator: "file:///C:/"}, nil
}
