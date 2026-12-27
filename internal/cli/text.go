// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/varveio/varve/internal/apiv1"
)

// field is one labeled line of a detail view.
type field struct {
	label string
	value string
}

// writeFields writes fields as "Label:" and the value, the values aligned
// two spaces after the longest label. A value of several lines continues
// under the first, indented to the same column. Each line of a value is
// written as printable makes it, so no value reaches a terminal raw; a
// value that is one server text passes through printable before it is a
// field, so that a newline in it is escaped and starts no line.
func writeFields(writer io.Writer, fields []field) error {
	width := 0
	for _, line := range fields {
		width = max(width, len(line.label)+1)
	}

	for _, line := range fields {
		lines := strings.Split(line.value, "\n")
		if _, err := fmt.Fprintf(writer, "%-*s  %s\n", width, line.label+":", printable(lines[0])); err != nil {
			return err
		}
		for _, more := range lines[1:] {
			if _, err := fmt.Fprintf(writer, "%*s  %s\n", width, "", printable(more)); err != nil {
				return err
			}
		}
	}

	return nil
}

// printable is text from the record, the storage or the server made safe
// for a terminal (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*): each control
// character, each Unicode format character, and U+2028 and U+2029 is written
// as \u{HEX}, the code point in capital hexadecimal without leading zeros. A
// backslash is written as it is.
func printable(text string) string {
	if !strings.ContainsFunc(text, hostile) {
		return text
	}

	var escaped strings.Builder
	escaped.Grow(len(text) + 8)
	for _, character := range text {
		if hostile(character) {
			fmt.Fprintf(&escaped, `\u{%X}`, character)
			continue
		}
		escaped.WriteRune(character)
	}

	return escaped.String()
}

// spaceEscape is how printablePath writes a space it replaces.
const spaceEscape = `\u{20}`

// printablePath is a path, or a part of one, made safe for a terminal as
// printable makes text, and with a space that is the first or the last
// character of a component written as \u{20}, since a table fills a cell
// with spaces and the end of a line shows none
// (api/v1/spec/cli/output-names.md#hostile-names, *Hostile names*). Every other space is
// written as it is.
func printablePath(path string) string {
	components := strings.Split(path, "/")
	for i, component := range components {
		component = printable(component)
		if strings.HasPrefix(component, " ") {
			component = spaceEscape + component[1:]
		}
		if strings.HasSuffix(component, " ") {
			component = component[:len(component)-1] + spaceEscape
		}
		components[i] = component
	}

	return strings.Join(components, "/")
}

// printableTarget is a TARGET made safe for a terminal: its slug as
// printable writes it and its path as printablePath does.
func printableTarget(target string) string {
	slug, path := splitTarget(target)

	return printable(slug) + printablePath(path)
}

// splitTarget splits a TARGET into its slug with the colon after it and
// its path. A text whose first colon follows a slash has no slug and is
// all path, as a slug holds no slash.
func splitTarget(target string) (slug, path string) {
	colon := strings.IndexByte(target, ':')
	if colon < 0 || strings.Contains(target[:colon], "/") {
		return "", target
	}

	return target[:colon+1], target[colon+1:]
}

// componentEndSpace reports whether a space is the first or the last
// character of a component of path, which printablePath replaces.
func componentEndSpace(path string) bool {
	for _, component := range strings.Split(path, "/") {
		if strings.HasPrefix(component, " ") || strings.HasSuffix(component, " ") {
			return true
		}
	}

	return false
}

// hostile reports whether a character needs an escape in human output.
func hostile(character rune) bool {
	return unicode.IsControl(character) || unicode.Is(unicode.Cf, character) ||
		character == '\u2028' || character == '\u2029'
}

// attributeText writes an attribute's JSON value as a person reads it: a
// scalar string without quotes, a string array as a compact JSON array,
// numbers and booleans in canonical form.
func attributeText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64)
	case json.Number:
		return string(value)
	case []string, []any:
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(value); err == nil {
			return strings.TrimSuffix(out.String(), "\n")
		}
		return fmt.Sprint(value)
	case nil:
		return "null"
	default:
		return fmt.Sprint(value)
	}
}

// lineTime writes a time in a labeled line: minutes, always UTC.
func lineTime(at apiv1.Timestamp) string {
	return at.Time.UTC().Format("2006-01-02 15:04") + " UTC"
}

// inventorySourceLine is the first line of a table whose figures are read
// from an inventory (api/v1/spec/cli/output-terminal.md#source-lines, *Text for people*): when
// its listing ended, and, when newer, that a shown row draws on a later
// read.
func inventorySourceLine(now time.Time, listed apiv1.Timestamp, newer bool) string {
	line := "Inventory as of " + lineTime(listed) + " · " + age(now, listed)
	if newer {
		line += " (some rows are newer)"
	}

	return line
}

// writeGroupSource writes the source line that find --group-by prints
// when every group adds up the inventory of one storage (partition) and
// every value printed is dated one time, when its listing ended. A value
// with no date leaves the line out. Groups of other storage keep their
// lines (writeGroupBases).
func writeGroupSource(writer io.Writer, now time.Time, keys []string, groups map[string]apiv1.PathGroup) error {
	var storage apiv1.StorageID
	var listed *apiv1.Timestamp
	for _, key := range keys {
		group := groups[key]
		for _, used := range group.Storages {
			if used.Basis != apiv1.PathGroupStorageBasisPartition || (storage != "" && used.StorageID != storage) {
				return nil
			}
			storage = used.StorageID
		}
		for _, value := range group.Values {
			for _, at := range []*apiv1.Timestamp{value.OldestObservedAt, value.NewestObservedAt} {
				if at == nil || listed != nil && !at.Equal(listed.Time) {
					return nil
				}
				listed = at
			}
		}
	}
	if listed == nil {
		return nil
	}
	_, err := fmt.Fprintln(writer, inventorySourceLine(now, *listed, false))

	return err
}

// wireTime writes a time as the wire does, for TSV.
func wireTime(at apiv1.Timestamp) string {
	text, err := at.MarshalText()
	if err != nil {
		return at.String()
	}

	return string(text)
}

// age writes how long ago a time was, for a cell: seconds, minutes, hours
// or days, rounded down. A time in the future is "0s ago".
func age(now time.Time, at apiv1.Timestamp) string {
	elapsed := max(now.Sub(at.Time), 0)

	switch {
	case elapsed < time.Minute:
		return fmt.Sprintf("%ds ago", int64(elapsed/time.Second))
	case elapsed < time.Hour:
		return fmt.Sprintf("%dm ago", int64(elapsed/time.Minute))
	case elapsed < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int64(elapsed/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int64(elapsed/(24*time.Hour)))
	}
}

// formatBytes writes a size in powers of 1024, rounding fractional units
// to one decimal and promoting sizes that round up to the next unit.
func formatBytes(size int64) string {
	const unit = 1024
	const prefixes = "KMGTPE"
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}

	value, exponent := float64(size)/unit, 0
	for value >= unit && exponent < len(prefixes)-1 {
		value /= unit
		exponent++
	}
	value = math.Round(value*10) / 10
	if value == unit && exponent < len(prefixes)-1 {
		value = 1
		exponent++
	}

	return fmt.Sprintf("%.1f %ciB", value, prefixes[exponent])
}

// plural writes a count and its noun, the noun with an s unless the count
// is one.
func plural(count int64, noun string) string {
	if count == 1 {
		return "1 " + noun
	}

	return FormatCount(count) + " " + noun + "s"
}

// lowerBound writes a count or size that may be a lower bound: "at least"
// before it in a line when truncated.
func lowerBound(text string, truncated bool) string {
	if truncated {
		return "at least " + text
	}

	return text
}

// cellBound is lowerBound for a cell: "≥" before it.
func cellBound(text string, truncated bool) string {
	if truncated {
		return "≥" + text
	}

	return text
}

// unknownCell is what a cell prints for a value that is unknown.
const unknownCell = "—"
