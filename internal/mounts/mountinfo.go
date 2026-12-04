// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ParseMountinfo parses the text of a Linux /proc/PID/mountinfo file, as
// proc(5) describes it, decoding the octal escapes the kernel writes for
// space, tab, newline and backslash.
func ParseMountinfo(data string) ([]Mount, error) {
	var table []Mount
	for number, line := range strings.Split(data, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		mount, err := parseMountinfoLine(line)
		if err != nil {
			return nil, fmt.Errorf("mountinfo line %d: %w", number+1, err)
		}
		table = append(table, mount)
	}

	return table, nil
}

// parseMountinfoLine reads one line: six fixed fields, the sixth the mount's
// own options, optional fields, a "-" separator, then the type, the source
// and the superblock options.
// Fields are separated by the ASCII space only; the kernel leaves other
// whitespace in a path literal.
func parseMountinfoLine(line string) (Mount, error) {
	fields := strings.FieldsFunc(line, func(character rune) bool {
		return character == ' '
	})
	separator := -1
	for index := 6; index < len(fields); index++ {
		if fields[index] == "-" {
			separator = index
			break
		}
	}
	if separator < 0 || separator+2 >= len(fields) {
		return Mount{}, errors.New("malformed entry")
	}
	id, idErr := strconv.Atoi(fields[0])
	parentID, parentErr := strconv.Atoi(fields[1])
	if idErr != nil || parentErr != nil {
		return Mount{}, errors.New("malformed mount ID")
	}

	mount := Mount{
		ID:       id,
		ParentID: parentID,
		Point:    unescapeOctal(fields[4]),
		Root:     unescapeOctal(fields[3]),
		Device:   fields[2],
		Type:     unescapeOctal(fields[separator+1]),
		Source:   unescapeOctal(fields[separator+2]),
	}
	if separator+3 < len(fields) {
		mount.Options = unescapeOctal(fields[separator+3])
	}
	mount.ReadOnly = hasOption(fields[5], "ro") || hasOption(mount.Options, "ro")

	return mount, nil
}

// hasOption reports whether a comma-separated option list holds option.
func hasOption(options, option string) bool {
	for item := range strings.SplitSeq(options, ",") {
		if item == option {
			return true
		}
	}

	return false
}

// unescapeOctal decodes each backslash followed by three octal digits.
func unescapeOctal(field string) string {
	if !strings.Contains(field, `\`) {
		return field
	}

	var result strings.Builder
	for index := 0; index < len(field); index++ {
		if value, ok := octalByte(field[index:]); ok {
			result.WriteByte(value)
			index += 3
			continue
		}
		result.WriteByte(field[index])
	}

	return result.String()
}

// octalByte reads an escape such as \040 at the start of text.
func octalByte(text string) (byte, bool) {
	if len(text) < 4 || text[0] != '\\' {
		return 0, false
	}

	value := 0
	for _, digit := range []byte(text[1:4]) {
		if digit < '0' || digit > '7' {
			return 0, false
		}
		value = value*8 + int(digit-'0')
	}
	if value > 0xff {
		return 0, false
	}

	return byte(value), true
}
