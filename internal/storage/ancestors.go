// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "strings"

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
