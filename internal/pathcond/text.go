// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import "strings"

// CleanText is a tag value or a description as a write stores it
// (api/v1/spec/api/tags-and-descriptions.md, *Text*): each CRLF as a line
// break, and no leading or trailing white space.
func CleanText(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
}

// TagValuesMeant are the values a filter means by value: value as given,
// which an earlier version may have stored, and the value a write of it
// stores, when that is another and not empty.
func TagValuesMeant(value string) []string {
	if clean := CleanText(value); clean != value && clean != "" {
		return []string{value, clean}
	}

	return []string{value}
}
