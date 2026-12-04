// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package fileuri

import (
	"net/url"
	"path/filepath"
	"strings"
)

// FromPath encodes an absolute native path as a file URI.
func FromPath(path string) string {
	path = filepath.ToSlash(path)
	u := url.URL{Scheme: "file", Path: "/" + path}
	if unc, ok := strings.CutPrefix(path, "//"); ok {
		host, sharePath, _ := strings.Cut(unc, "/")
		u.Host, u.Path = host, "/"+sharePath
	}
	return u.String()
}

// NativePath decodes the path and authority of a parsed file URI. Callers
// validate the scheme and any other URL components according to their contract.
func NativePath(u *url.URL) (string, bool) {
	if u.Host != "" {
		host, sharePath, ok := DecodeUNC(u)
		if !ok {
			return "", false
		}
		return filepath.FromSlash("//" + host + "/" + sharePath), true
	}

	return WindowsDrivePath(u)
}

// LocatorPath decodes a stored file locator, preserving the existing POSIX
// treatment of its authority.
func LocatorPath(u *url.URL) (string, bool) {
	return NativePath(u)
}
