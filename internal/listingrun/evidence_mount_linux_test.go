// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package listingrun

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestARunFolderOnAnotherDeviceThanItsFilesIsRead reads a listing in its
// run folder on an overlayfs whose files report another device than the
// directories that hold them: it is read back whole, where its folder is.
// Stopping at another device is the rule of a walk of a Filesystem.
func TestARunFolderOnAnotherDeviceThanItsFilesIsRead(t *testing.T) {
	overlay := swathtest.SplitDeviceOverlay(t)
	home := filepath.Join(overlay, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	evidence, binding, folder := runFolderEvidence(t, home)
	if !swathtest.OtherDevices(t, folder, filepath.Join(folder, "manifest.json")) {
		t.Fatal("the manifest reports its folder's device")
	}

	read, err := evidence.ReadListing(t.Context(), binding, nil)
	if err != nil || !read.Full {
		t.Fatalf("the run folder on the overlay = (%+v, %v), want full", read, err)
	}
}
