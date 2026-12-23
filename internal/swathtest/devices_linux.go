// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package swathtest

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// SplitDeviceOverlay mounts an overlayfs whose upper layer is a tmpfs and
// whose lower layer is the test's own disk, without the inode numbering
// that hides the layers. A file made in it reports the tmpfs device,
// while every directory reports the overlay's own. The test is skipped
// where the host cannot mount one or reports one device for both.
func SplitDeviceOverlay(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	layers, lower, merged := filepath.Join(base, "layers"), filepath.Join(base, "lower"), filepath.Join(base, "merged")
	for _, directory := range []string{layers, lower, merged} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := unix.Mount("tmpfs", layers, "tmpfs", 0, "size=16m"); err != nil {
		t.Skipf("test host cannot mount a tmpfs: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(layers, 0); err != nil {
			t.Errorf("unmount the overlay's layers: %v", err)
		}
	})
	upper, work := filepath.Join(layers, "upper"), filepath.Join(layers, "work")
	for _, directory := range []string{upper, work} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	options := "lowerdir=" + lower + ",upperdir=" + upper + ",workdir=" + work + ",xino=off"
	if err := unix.Mount("overlay", merged, "overlay", 0, options); err != nil {
		t.Skipf("test host cannot mount an overlayfs: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(merged, 0); err != nil {
			t.Errorf("unmount the overlay: %v", err)
		}
	})

	probe := filepath.Join(merged, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !OtherDevices(t, merged, probe) {
		t.Skip("a file in this overlayfs reports its directory's device")
	}
	return merged
}
