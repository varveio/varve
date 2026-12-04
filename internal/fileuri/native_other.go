// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package fileuri

import "net/url"

// FromPath encodes an absolute native path as a file URI.
func FromPath(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	return u.String()
}

// NativePath decodes the path and authority of a parsed file URI. Callers
// validate the scheme and any other URL components according to their contract.
func NativePath(u *url.URL) (string, bool) {
	return u.Path, u.Host == ""
}

// LocatorPath decodes a stored file locator, preserving the existing POSIX
// treatment of its authority.
func LocatorPath(u *url.URL) (string, bool) {
	return u.Path, true
}
