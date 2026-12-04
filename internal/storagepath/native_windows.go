// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"net/url"
	"path/filepath"

	"github.com/varveio/varve/internal/fileuri"
)

// NativeWindows reports whether local machine paths use Windows grammar.
const NativeWindows = true

// LocatorNativePath is the absolute path a file: locator names as its
// machine spells it, as filesystem.path shows it. A Windows server spells
// a drive or share locator natively, as C:\ or \\server\share\; any other
// locator, and every locator elsewhere, is LocatorMachinePath's
// slash-separated path. It reports false for a locator with no such path.
func LocatorNativePath(locator string) (string, bool) {
	parsed, err := url.Parse(locator)
	if err == nil && parsed.Scheme == "file" && parsed.Opaque == "" && parsed.RawQuery == "" && parsed.Fragment == "" {
		if path, ok := fileuri.NativePath(parsed); ok {
			return filepath.Clean(path), true
		}
	}

	return LocatorMachinePath(locator)
}

// NativeMachinePath returns the spelling used for a native drive or share
// path in a machine scope.
func NativeMachinePath(path string) string {
	return MachinePath(path, NativeWindows)
}
