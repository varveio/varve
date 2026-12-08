// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import "strings"

// glob is a value with wildcards: its text between the stars, at least
// two parts, with no empty part but the first and the last.
type glob []string

// newGlob is the glob of a wildcard value's parts, dropping the empty
// parts between two stars, so a**b is a*b.
func newGlob(parts []string) glob {
	pattern := glob{parts[0]}
	for _, part := range parts[1 : len(parts)-1] {
		if part != "" {
			pattern = append(pattern, part)
		}
	}

	return append(pattern, parts[len(parts)-1])
}

// matches reports whether text is the pattern's parts in order, with any
// characters, / included, where a star stood. Each part after the first
// is found at its leftmost place in what the parts before it left, which
// is exact when * is the only operator, and keeps the cost linear in the
// text.
func (pattern glob) matches(text string) bool {
	first, last := pattern[0], pattern[len(pattern)-1]
	if len(text) < len(first)+len(last) || !strings.HasPrefix(text, first) || !strings.HasSuffix(text, last) {
		return false
	}
	text = text[len(first) : len(text)-len(last)]
	for _, part := range pattern[1 : len(pattern)-1] {
		at := strings.Index(text, part)
		if at < 0 {
			return false
		}
		text = text[at+len(part):]
	}

	return true
}
