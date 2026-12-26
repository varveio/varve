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

// IsKeyPrefix reports whether a Bucket path or listing scope names a prefix
// (the root "" or a path ending in "/"), rather than a single object key. It
// applies only to Bucket key syntax, not Filesystem directory paths.
func IsKeyPrefix(path string) bool {
	return path == "" || strings.HasSuffix(path, "/")
}

// IsBucketObject reports whether path names a single Bucket object key rather
// than the root, a Bucket prefix ending in "/", or a Filesystem path.
func IsBucketObject(kind extid.Type, path string) bool {
	return kind == extid.Bucket && !IsKeyPrefix(path)
}

// IsBucketPrefix reports whether path is a Bucket root or key prefix ending
// in "/".
func IsBucketPrefix(kind extid.Type, path string) bool {
	return kind == extid.Bucket && IsKeyPrefix(path)
}

// ChildPrefix returns the key prefix shared by canonical paths strictly under
// path in a storage of type kind, and whether path can hold children. The root
// "" has prefix "" for both Filesystem and Bucket; a non-root Filesystem path
// has prefix path + "/"; a non-root Bucket prefix ending in "/" has prefix
// path (callers that need strict descendants must exclude path itself); a
// Bucket object key or an unknown storage kind returns ("", false).
func ChildPrefix(kind extid.Type, path string) (prefix string, ok bool) {
	switch kind {
	case extid.Filesystem:
		if path == "" {
			return "", true
		}
		return path + "/", true
	case extid.Bucket:
		if IsKeyPrefix(path) {
			return path, true
		}
		return "", false
	default:
		return "", false
	}
}
