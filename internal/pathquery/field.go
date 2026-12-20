// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"strings"

	"github.com/varveio/varve/internal/pathcond"
)

// ParseSort reads a sort, a field as a query names it outside a term: a
// built-in word that orders paths, KEY for a tag, @KEY for an attribute
// or "KEY" for a tag whose key is a reserved word. It returns the
// record's order and, for a tag or an attribute, the key it orders by. A
// word reserved for a later version, one that orders nothing, and direct:
// are refused. An error is an *Error with no position.
func ParseSort(text string) (sort pathcond.PathQuerySortField, key string, err error) {
	sort, key = pathcond.PathQuerySortTag, text
	switch {
	case strings.HasPrefix(text, "@"):
		sort, key = pathcond.PathQuerySortAttribute, text[1:]
	case len(text) >= 2 && strings.HasPrefix(text, `"`) && strings.HasSuffix(text, `"`):
		key = text[1 : len(text)-1]
	case strings.HasPrefix(text, "direct:"):
		return "", "", noPosition("%s: a tag set on the path itself is not a field to order by; name the tag, as %s", text, text[len("direct:"):])
	}
	if pathcond.CheckReadKey(key) != nil {
		return "", "", noPosition(`%s is not a field: a built-in word, KEY, @KEY or "KEY"`, text)
	}
	builtin, reserved := builtins[key]
	switch {
	case !reserved || key != text:
		return sort, key, nil
	case key == "direct":
		return "", "", noPosition(`direct is a reserved word; quote it, as "direct", for the tag`)
	case builtin.instead != "":
		return "", "", noPosition("%s", insteadOf(key, builtin.instead, builtin.dashed))
	case !builtin.ready:
		return "", "", noPosition(`%s is reserved for a later version; quote it, as "%s", for the tag`, key, key)
	case builtin.refusal(pathsTable) != "":
		return "", "", noPosition(`%s is a file's field; quote it, as "%s", to order by the tag`, key, key)
	case builtin.sort == "":
		return "", "", noPosition(`"%s" orders nothing; sort by path, size, file_size, on_disk, files, modified, registered, refreshed, a tag KEY or @KEY`, key)
	}

	return builtin.sort, "", nil
}

// SortWord is the word a closed list of orders (EntrySort, UsageSort)
// takes in place of name, a response's name for a figure, or "" when
// name is none. monthly_usd, the cost's name, is one for a sort alone: a
// query reads it as a tag.
func SortWord(name string) string {
	if name == "monthly_usd" {
		return "cost"
	}
	if word := builtins[name]; !word.dashed {
		return word.instead
	}

	return ""
}
