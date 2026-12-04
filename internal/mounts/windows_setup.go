// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

// driveFixed is the Win32 GetDriveType value DRIVE_FIXED.
const driveFixed = 3

func windowsSetupSuggestion(driveType uint32) Suggestion {
	if driveType == driveFixed {
		return Ticked
	}
	return Unticked
}
