// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package localfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

type ignoringCaseLook struct{ nativeLook }

func (look ignoringCaseLook) folded(folder directory, part string) string {
	names, err := look.names(folder)
	if err != nil {
		return part
	}
	for _, name := range names {
		if name == part {
			return part
		}
	}
	for _, name := range names {
		if strings.EqualFold(name, part) {
			return name
		}
	}
	return part
}

func (look ignoringCaseLook) statAt(folder directory, part string) (fileMetadata, error) {
	return look.nativeLook.statAt(folder, look.folded(folder, part))
}

func (look ignoringCaseLook) openSearch(folder directory, part string) (directory, error) {
	return look.nativeLook.openSearch(folder, look.folded(folder, part))
}

func (look ignoringCaseLook) diskSpelling(_ context.Context, folder directory, part string, _ fileMetadata) string {
	return look.folded(folder, part)
}

// TestSpellTopWalksTheDiskItAccepted spells a path by the disk whose top
// accept took, and by no disk put at its path after: the real walk starts
// from the folder accept judged. The disk holds no marker, as a Filesystem
// that requires none may, so nothing the walk could read again tells the
// two disks apart.
func TestSpellTopWalksTheDiskItAccepted(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "disk")
	if err := os.MkdirAll(filepath.Join(root, "lAb"), 0o755); err != nil {
		t.Fatal(err)
	}
	disk := MarkerDisk{Locate: PathMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory, Mount: "disk"}, nil
	})}

	accept := func(top storage.TopMarker) bool {
		if !top.Top() || top.State != storage.MarkerAbsent {
			t.Errorf("accept was given %+v, want the top of a mount with no marker", top)
		}
		if err := os.Rename(root, root+".old"); err != nil {
			t.Error(err)
		}
		if err := os.MkdirAll(filepath.Join(root, "Lab"), 0o755); err != nil {
			t.Error(err)
		}
		return true
	}
	if got := disk.spellTopWith(t.Context(), ignoringCaseLook{}, root, accept, "LAB"); got != "lAb" {
		t.Errorf("SpellTop(LAB) with another disk at its path after accept = %q, want lAb, as the disk accepted holds it", got)
	}
}
