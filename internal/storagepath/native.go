// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package storagepath

// NativeWindows reports whether local machine paths use Windows grammar.
const NativeWindows = false

// LocatorNativePath is the absolute path a file: locator names as its
// machine spells it, as filesystem.path shows it.
func LocatorNativePath(locator string) (string, bool) {
	return LocatorMachinePath(locator)
}

// NativeMachinePath returns the spelling used for a native path in a machine scope.
func NativeMachinePath(path string) string {
	return path
}
