// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import "testing"

func TestWindowsSetupSuggestion(t *testing.T) {
	// Win32 GetDriveType values, available here even on non-Windows hosts.
	const (
		driveRemovable = 2
		driveRemote    = 4
		driveCDROM     = 5
		driveRAMDisk   = 6
	)

	tests := []struct {
		name      string
		driveType uint32
		want      Suggestion
	}{
		{"C: fixed drive", driveFixed, Ticked},
		{"D: fixed drive", driveFixed, Ticked},
		{"E: removable drive", driveRemovable, Unticked},
		{"Z: network drive", driveRemote, Unticked},
		{"CD-ROM drive", driveCDROM, Unticked},
		{"RAM drive", driveRAMDisk, Unticked},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := windowsSetupSuggestion(test.driveType); got != test.want {
				t.Fatalf("suggestion = %s, want %s", got, test.want)
			}
		})
	}
}
