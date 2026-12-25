// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

// NativeWindows reports whether local machine paths use Windows grammar.
const NativeWindows = true

// NativeMachinePath returns the spelling used for a native drive or share
// path in a machine scope.
func NativeMachinePath(path string) string {
	return MachinePath(path, NativeWindows)
}
