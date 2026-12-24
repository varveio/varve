// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"strings"

	"github.com/varveio/varve/internal/extid"
)

// AncestorIterator walks one canonical path nearest-first through the
// storage root. Returned paths share the input string's backing storage.
type AncestorIterator struct {
	next   string
	bucket bool
	done   bool
}

// Ancestors returns a nearest-first iterator that includes path and the root.
func Ancestors(path string) AncestorIterator {
	return AncestorIterator{next: path}
}

func bucketAncestors(path string) AncestorIterator {
	return AncestorIterator{next: path, bucket: true}
}

// Next returns the next canonical ancestor, including the exact path and root.
func (iterator *AncestorIterator) Next() (string, bool) {
	if iterator.done {
		return "", false
	}

	current := iterator.next
	if current == "" {
		iterator.done = true
		return current, true
	}

	trimmed := current
	if iterator.bucket {
		trimmed = strings.TrimSuffix(current, "/")
	}
	separator := strings.LastIndexByte(trimmed, '/')
	if separator < 0 {
		iterator.next = ""
	} else if iterator.bucket {
		iterator.next = trimmed[:separator+1]
	} else {
		iterator.next = trimmed[:separator]
	}

	return current, true
}

// NearestAbove is the nearest path strictly above path, in a storage of
// type kind, that in holds, "" the root; false for none.
func NearestAbove(kind extid.Type, path string, in func(above string) bool) (string, bool) {
	above := AncestorsFor(kind, path)
	above.Next() // the path itself
	for ancestor, ok := above.Next(); ok; ancestor, ok = above.Next() {
		if in(ancestor) {
			return ancestor, true
		}
	}
	return "", false
}

// PrefixUnder is what the canonical paths under path begin with, in a storage
// of type kind: those AncestorsFor finds path above. It is path and "/" on a
// Filesystem and a Bucket's path as it is when it ends in "/". The root's is
// "", with which every path begins, the root too. It is nil for any other
// Bucket path, a key, which no path is under.
func PrefixUnder(kind extid.Type, path string) *string {
	switch {
	case path == "":
		return &path
	case kind == extid.Filesystem:
		return new(path + "/")
	case strings.HasSuffix(path, "/"):
		return &path
	}
	return nil
}
