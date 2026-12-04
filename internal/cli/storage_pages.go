// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"maps"
	"slices"
	"strings"
)

// textColumn is a valueColumn shown where show says, whose cell in table
// and wide is text rather than the value as it is.
func textColumn[T any](header, name string, show columnShow, text func(T) string, value func(T) any) column[T] {
	c := valueColumn(header, name, value)
	c.show = show
	c.text = text

	return c
}

// tagCell is tags in a cell: key=value in key order, separated by a space.
func tagCell(tags map[string]string) string {
	items := make([]string, 0, len(tags))
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		items = append(items, key+"="+tags[key])
	}

	return strings.Join(items, " ")
}

// tagLines are tags in a detail view: key=value in key order, one a line.
func tagLines(tags map[string]string) string {
	items := make([]string, 0, len(tags))
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		items = append(items, printable(key+"="+tags[key]))
	}

	return strings.Join(items, "\n")
}

// tagFields is the Tags line of a detail view, left out when there is no
// tag.
func tagFields(tags map[string]string) []field {
	if len(tags) == 0 {
		return nil
	}

	return []field{{"Tags", tagLines(tags)}}
}

// cellText is an optional text in a cell, empty when null.
func cellText(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}
