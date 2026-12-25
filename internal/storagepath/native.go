// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package storagepath

// NativeWindows reports whether local machine paths use Windows grammar.
const NativeWindows = false

// NativeMachinePath returns the spelling used for a native path in a machine scope.
func NativeMachinePath(path string) string {
	return path
}
