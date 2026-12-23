// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// TestImportCoverageUsesWindowsRootVolume checks the device evidence used for import coverage.
func TestImportCoverageUsesWindowsRootVolume(t *testing.T) {
	root := t.TempDir()
	file, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &info); err != nil {
		t.Fatal(err)
	}
	got := openedRootDevice(t.Context(), root)
	if got == nil || *got != uint64(info.VolumeSerialNumber) {
		t.Fatalf("openedRootDevice = %v, want volume serial %d", got, info.VolumeSerialNumber)
	}
}
