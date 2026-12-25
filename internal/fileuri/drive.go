// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"strings"
)

// IsDriveLetter reports whether letter can name a Windows drive: an ASCII
// letter in either case.
func IsDriveLetter(letter byte) bool {
	return letter >= 'A' && letter <= 'Z' || letter >= 'a' && letter <= 'z'
}

// IsWindowsSeparator reports whether r separates Windows path components.
// Win32 accepts both slashes.
func IsWindowsSeparator(r rune) bool {
	return r == '/' || r == '\\'
}

// HasWindowsDrive reports whether path begins with a drive designator.
func HasWindowsDrive(path string) bool {
	return len(path) >= 2 && IsDriveLetter(path[0]) && path[1] == ':'
}

// IsWindowsDrivePath reports whether a slash-separated path starts at a drive root.
func IsWindowsDrivePath(path string) bool {
	return len(path) >= 3 && HasWindowsDrive(path) && path[2] == '/'
}

// WindowsDrivePath decodes the path of a parsed drive file URI into a
// backslash-separated Windows path on any host. Callers validate the scheme
// and query according to their contract.
func WindowsDrivePath(u *url.URL) (string, bool) {
	if u.Host != "" || u.User != nil || strings.ContainsAny(u.Path, "\\\x00") ||
		strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return "", false
	}

	path, ok := strings.CutPrefix(u.Path, "/")
	if !ok || !IsWindowsDrivePath(path) || !ValidWindowsComponents(path[3:]) {
		return "", false
	}

	return BackslashPath(path), true
}

// IsWindowsAbsoluteDrive reports whether path begins at a Windows drive root.
func IsWindowsAbsoluteDrive(path string) bool {
	return len(path) >= 3 && HasWindowsDrive(path) && IsWindowsSeparator(rune(path[2]))
}

// BackslashPath spells Windows path separators as backslashes.
func BackslashPath(path string) string {
	return strings.ReplaceAll(path, "/", "\\")
}

// FromPOSIXPath encodes an absolute POSIX path as a file URI. A first
// component that is a drive designator, as in /C:/x, has its colon escaped:
// file:///C:/x is the Windows path C:\x.
func FromPOSIXPath(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	if first, ok := strings.CutPrefix(path, "/"); ok && HasWindowsDrive(first) && (len(first) == 2 || first[2] == '/') {
		u.RawPath = "/" + first[:1] + "%3A" + (&url.URL{Path: first[2:]}).EscapedPath()
	}

	return u.String()
}
