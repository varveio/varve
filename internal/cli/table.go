// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// column is one column of a list (cli.yaml, a command's `columns`). text
// is its cell in table and wide, written as a person reads it and escaped
// where it is printed; tsv is its value or values in tsv, one for each of
// tsvNames, each made by tsvValue. fit marks a column of paths or names, which a
// table on a terminal cuts in the middle to fit its width (fitTable).
type column[T any] struct {
	header   string
	tsvNames []string
	show     columnShow
	fit      bool
	text     func(T) string
	tsv      func(T) []string
}

// columnShow says in which formats a column is printed.
type columnShow int

const (
	// everywhere is table, wide and tsv.
	everywhere columnShow = iota
	// wideOnly is wide and tsv, the columns a command's entry marks wide.
	wideOnly
	// tsvOnly is tsv alone.
	tsvOnly
	// wideTyped is wide alone, and only when a row has a cell in it: the
	// column of the form to type (typeAsColumn).
	wideTyped
)

type columnNumber int

const (
	textNumber columnNumber = iota
	countNumber
	otherNumber
)

// numberColumn classifies the numeric headers named in the CLI contract.
func numberColumn(header string) columnNumber {
	switch header {
	case "FILES", "PATHS", "VALUES", "FILESYSTEMS", "BUCKETS", "UNREFRESHED", "TRUNCATED", "UNCOSTED":
		return countNumber
	case "SIZE", "ON DISK", "ALLOCATED", "FREE", "COST/MO":
		return otherNumber
	default:
		return textNumber
	}
}

// listOptions are the global flags and the terminal that shape a list.
// width is the terminal's to fit a table to, 0 for none; counts is where
// the count of a table's rows is written, nil for nowhere; rowsPrinted,
// when set, is told that a table's rows were written.
type listOptions struct {
	noHeader    bool
	width       int
	counts      io.Writer
	rowsPrinted func()
}

// wideStringColumn prints optional text in wide and TSV.
func wideStringColumn[T any](header, name string, value func(T) *string) column[T] {
	return textColumn(header, name, wideOnly, func(item T) string {
		if text := value(item); text != nil {
			return *text
		}
		return unknownCell
	}, func(item T) any { return value(item) })
}

// writeList writes items as a list in format, which is table, wide or
// tsv. With table and wide a list with no item prints nothing, not even
// the header; tsv prints its header row with no row under it.
func writeList[T any](writer io.Writer, format outputFormat, options listOptions, columns []column[T], items []T) error {
	if format == formatTSV {
		return writeTSV(writer, options, columns, items)
	}

	if len(items) == 0 {
		return nil
	}

	var shown []column[T]
	var fit []bool
	var numbers []columnNumber
	for _, c := range columns {
		if c.show == everywhere || (c.show == wideOnly && format == formatWide) ||
			(c.show == wideTyped && format == formatWide && anyCell(c, items)) {
			shown = append(shown, c)
			fit = append(fit, c.fit)
			numbers = append(numbers, numberColumn(c.header))
		}
	}

	rows := make([][]string, 0, len(items)+1)
	if !options.noHeader {
		header := make([]string, len(shown))
		for i, c := range shown {
			header[i] = c.header
		}
		rows = append(rows, header)
	}
	for _, item := range items {
		row := make([]string, len(shown))
		for i, c := range shown {
			value := c.text(item)
			if numbers[i] == countNumber {
				value = formatCountCell(value)
			}
			row[i] = printable(value)
		}
		rows = append(rows, row)
	}

	header := 0
	if !options.noHeader {
		header = 1
	}
	if options.width > 0 {
		fitTable(rows, header, fit, options.width)
	}
	if err := writeTableRows(writer, rows, numbers); err != nil {
		return err
	}
	if options.rowsPrinted != nil {
		options.rowsPrinted()
	}

	if options.counts != nil {
		note := "1 row"
		if len(items) > 1 {
			note = FormatCount(int64(len(items))) + " rows"
		}
		writeMessage(options.counts, "note", note, nil)
	}

	return nil
}

// anyCell reports whether a column has a cell that is not empty.
func anyCell[T any](c column[T], items []T) bool {
	for _, item := range items {
		if c.text(item) != "" {
			return true
		}
	}

	return false
}

// writeAligned writes a table of left-aligned text columns.
func writeAligned(writer io.Writer, rows [][]string) error {
	return writeTableRows(writer, rows, nil)
}

// writeTableRows pads cells to their column width with two spaces between
// columns. Numeric columns pad on the left, including the final column.
func writeTableRows(writer io.Writer, rows [][]string, numbers []columnNumber) error {
	if len(rows) == 0 {
		return nil
	}

	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for i, cell := range row {
			widths[i] = max(widths[i], cells(cell))
		}
	}

	var out bytes.Buffer
	for _, row := range rows {
		for i, cell := range row {
			if i > 0 {
				out.WriteString("  ")
			}
			padding := widths[i] - cells(cell)
			right := numbers != nil && numbers[i] != textNumber
			if right {
				out.WriteString(strings.Repeat(" ", padding))
			}
			out.WriteString(cell)
			if !right && i < len(row)-1 {
				out.WriteString(strings.Repeat(" ", padding))
			}
		}
		out.WriteByte('\n')
	}

	_, err := writer.Write(out.Bytes())
	return err
}

func writeTSV[T any](writer io.Writer, options listOptions, columns []column[T], items []T) error {
	var out bytes.Buffer
	if !options.noHeader {
		var names []string
		for _, c := range columns {
			names = append(names, c.tsvNames...)
		}
		out.WriteString(strings.Join(names, "\t"))
		out.WriteByte('\n')
	}

	for _, item := range items {
		var values []string
		for _, c := range columns {
			values = append(values, c.tsv(item)...)
		}
		out.WriteString(strings.Join(values, "\t"))
		out.WriteByte('\n')
	}

	_, err := writer.Write(out.Bytes())
	return err
}

// tsvNull is null in tsv.
const tsvNull = `\N`

// tsvValue writes one value as tsv has it: a value as JSON has it, a
// string without its quotes, an object as JSON on one line with its keys in
// order and no space; null as \N; a tab, a newline, a carriage return and a
// backslash as their short escapes; other control characters as \u{HEX}.
func tsvValue(value any) string {
	switch value := value.(type) {
	case nil:
		return tsvNull
	case string:
		return tsvEscape(value)
	case *string:
		if value == nil {
			return tsvNull
		}
		return tsvEscape(*value)
	case int64:
		return strconv.FormatInt(value, 10)
	case *int64:
		if value == nil {
			return tsvNull
		}
		return strconv.FormatInt(*value, 10)
	case bool:
		return strconv.FormatBool(value)
	default:
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err != nil {
			return tsvEscape(fmt.Sprint(value))
		}
		text := strings.TrimSuffix(out.String(), "\n")
		if text == "null" {
			return tsvNull
		}
		if unquoted, err := strconv.Unquote(text); err == nil && strings.HasPrefix(text, `"`) {
			return tsvEscape(unquoted)
		}
		return tsvEscape(text)
	}
}

func tsvEscape(text string) string {
	var escaped strings.Builder
	for len(text) > 0 {
		character, size := utf8.DecodeRuneInString(text)
		switch character {
		case '\\':
			escaped.WriteString(`\\`)
		case '\t':
			escaped.WriteString(`\t`)
		case '\n':
			escaped.WriteString(`\n`)
		case '\r':
			escaped.WriteString(`\r`)
		default:
			if unicode.IsControl(character) {
				fmt.Fprintf(&escaped, `\u{%X}`, character)
			} else {
				escaped.WriteString(text[:size])
			}
		}
		text = text[size:]
	}
	return escaped.String()
}

// writeJSON writes a response body as the server sent it, indented by two
// spaces and ending in a newline, with each C1 control escaped (escapeC1).
func writeJSON(writer io.Writer, body []byte) error {
	var indented bytes.Buffer
	if err := json.Indent(&indented, bytes.TrimSpace(body), "", "  "); err != nil {
		return fmt.Errorf("the server's answer is not JSON: %w", err)
	}
	indented.WriteByte('\n')

	_, err := writer.Write(escapeC1(indented.Bytes()))
	return err
}

// escapeC1 writes each C1 control (U+0080 to U+009F) in valid JSON text as
// its \u00XX escape, as encoding/json writes a C0 control, so that no
// untrusted string carries one to a terminal. The text decodes to the same
// values: outside a string, JSON holds no character above U+007F. Every
// other byte is kept.
func escapeC1(text []byte) []byte {
	var escaped bytes.Buffer
	for len(text) > 0 {
		character, size := utf8.DecodeRune(text)
		if character >= 0x80 && character <= 0x9f {
			fmt.Fprintf(&escaped, `\u%04x`, character)
		} else {
			escaped.Write(text[:size])
		}
		text = text[size:]
	}
	return escaped.Bytes()
}

// writeValueJSON writes a value the command line made, such as a joined
// page, as writeJSON writes an answer.
func writeValueJSON(writer io.Writer, value any) error {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return err
	}

	_, err := writer.Write(escapeC1(out.Bytes()))
	return err
}

// valueColumn is a column whose cell is one value of the item, printed as
// it is in a table and by tsvValue in tsv; a null cell is unknownCell.
func valueColumn[T any](header, name string, value func(T) any) column[T] {
	return column[T]{
		header:   header,
		tsvNames: []string{name},
		text: func(item T) string {
			switch v := value(item).(type) {
			case nil:
				return unknownCell
			case string:
				return v
			default:
				return tsvValue(v)
			}
		},
		tsv: func(item T) []string {
			return []string{tsvValue(value(item))}
		},
	}
}
