// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package storagepath owns resource-aware validation of canonical storage paths
// and the resolution of paths on a machine to Filesystem rows.
package storagepath

import (
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/extid"
)

// Valid reports whether value is a canonical storage path for the resource type.
func Valid(id extid.StorageID, value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	if id.Type == extid.Bucket {
		return !strings.ContainsRune(value, '\x00')
	}

	return id.Type == extid.Filesystem && ValidFilesystemBytes(value)
}

// ValidFilesystemBytes reports whether value has the Filesystem component
// grammar, whatever its encoding: the path of an inventory entry whose name
// is not UTF-8, which can be listed but holds no registration state.
func ValidFilesystemBytes(value string) bool {
	if strings.ContainsRune(value, '\x00') || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return false
	}
	if value == "" {
		return true
	}

	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}

	return true
}
