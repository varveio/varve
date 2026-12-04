// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// formsToType says whether text output prints the form to type: not on
// Windows, whose shells have no quoting that carries a control character
// (api/v1/spec/cli/output-names.md#the-form-to-type, *The form to type*).
var formsToType = !hostGrammar().windows

// formToType is the form to type of a TARGET (api/v1/spec/cli/output-names.md#the-form-to-type,
// *The form to type*), or "" when it has none: only a TARGET in which
// printableTarget replaces a character, or which itself holds the
// characters \u{, has one, and a TARGET that holds U+0000 has none, since
// no word of a command line can hold that character. A TARGET in which
// only a space at an end of a component is replaced is written in single
// quotes, the space as it is.
func formToType(target string) string {
	_, path := splitTarget(target)

	switch {
	case strings.ContainsRune(target, 0):
		return ""
	case strings.ContainsFunc(target, hostile):
		return dollarWord(target)
	case strings.Contains(target, `\u{`), componentEndSpace(path):
		return "'" + strings.ReplaceAll(target, "'", `'\''`) + "'"
	default:
		return ""
	}
}

// dollarWord writes text as one $'…' word of a POSIX shell: a backslash,
// a single quote, a line feed, a tab and a carriage return by their short
// escapes, every other character that printable replaces as the octal
// escapes of its UTF-8 bytes, each byte that is not UTF-8 as its own octal
// escape, and every other character as it is.
func dollarWord(text string) string {
	var word strings.Builder
	word.WriteString("$'")
	for len(text) > 0 {
		character, size := utf8.DecodeRuneInString(text)
		switch {
		case character == utf8.RuneError && size == 1:
			fmt.Fprintf(&word, `\%03o`, text[0])
		case character == '\\':
			word.WriteString(`\\`)
		case character == '\'':
			word.WriteString(`\'`)
		case character == '\n':
			word.WriteString(`\n`)
		case character == '\t':
			word.WriteString(`\t`)
		case character == '\r':
			word.WriteString(`\r`)
		case hostile(character):
			for _, b := range []byte(text[:size]) {
				fmt.Fprintf(&word, `\%03o`, b)
			}
		default:
			word.WriteString(text[:size])
		}
		text = text[size:]
	}
	word.WriteByte('\'')

	return word.String()
}

// typeAsColumn is the last column of a wide list of paths, TYPE AS: the
// form to type of each row's TARGET, empty for a row that has none. It is
// printed with wide when a row has one, never with table or tsv, and never
// cut to fit a terminal.
func typeAsColumn[T any](target func(T) string) column[T] {
	return column[T]{
		header: "TYPE AS",
		show:   wideTyped,
		text: func(item T) string {
			if !formsToType {
				return ""
			}
			return formToType(target(item))
		},
		tsv: func(T) []string { return nil },
	}
}

// noteUntyped writes, with table, the note that counts the rows whose
// TARGET cannot be typed as printed, and nothing when there is none.
func noteUntyped[T any](a *app, command *cobra.Command, items []T, target func(T) string) {
	if a.format != formatTable {
		return
	}

	var count int64
	for _, item := range items {
		if formToType(target(item)) != "" {
			count++
		}
	}
	if count == 0 {
		return
	}

	where := "-o wide has the form to type"
	if !formsToType {
		where = "-o json has the exact path"
	}
	noun := "paths"
	if count == 1 {
		noun = "path"
	}
	a.note(command, FormatCount(count)+" "+noun+" cannot be typed as printed; "+where)
}

// rowTarget is the TARGET of a row of registered paths, as its PATH column
// prints it.
func (s *session) rowTarget(ctx context.Context) func(pathRow) string {
	return func(r pathRow) string {
		return s.rowAddress(ctx, r.storageID, r.path)
	}
}

// entryTarget is the TARGET of an entry's path in the storage of at, and
// "" for an entry that has no path.
func entryTarget(at resolved) func(apiv1.Entry) string {
	return func(e apiv1.Entry) string {
		if e.Path == nil {
			return ""
		}
		return at.at(*e.Path)
	}
}
