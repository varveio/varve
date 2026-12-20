// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Numeric and hex observations share a route. Field evidence retains their
// original scanner classes until the widening lattice is applied. A commit
// in a folder name ('g') keeps a route of its own, so that one commit beside
// a family of numbered folders does not turn their numbers into hex.
func routeKind(c byte) byte {
	switch c {
	case 'i', oneDigit, 'n', 'y', 'D', 'h':
		return 'q'
	case prefixCode, upperCode:
		return 'c'
	}
	return c
}

// Compare against the published shape without materializing one string per finalist.
func matchesRoute(shape, rule string) bool {
	if len(shape) != len(rule) {
		return false
	}
	for {
		i := strings.IndexByte(shape, 0)
		if i < 0 || i+1 == len(shape) {
			return shape == rule
		}
		if shape[:i+1] != rule[:i+1] || routeKind(shape[i+1]) != rule[i+1] {
			return false
		}
		shape, rule = shape[i+2:], rule[i+2:]
	}
}

func routeShape(s string) string {
	var b []byte
	for i := 0; i < len(s)-1; i++ {
		if s[i] != 0 {
			continue
		}
		i++
		if k := routeKind(s[i]); k != s[i] {
			if b == nil {
				b = []byte(s)
			}
			b[i] = k
		}
	}
	if b != nil {
		return string(b)
	}
	return s
}

// ISO log timestamps sort by instant; spelling breaks ties between offsets.
// Checking fixed delimiter positions rejects single-digit hours that Go's
// time.RFC3339Nano accepts at lengths >= 20 (e.g. "2024-01-01T1:00:00.5Z").
func timestampSpelling(s string) bool {
	return len(s) >= 20 && s[4] == '-' && s[7] == '-' && s[10] == 'T' && s[13] == ':' && s[16] == ':' ||
		(len(s) == 14 || len(s) == 16) && s[8] == 'T' ||
		len(s) == 15 && s[8] == '-'
}

func parsedTimestamp(s string) (time.Time, bool) {
	// Each layout begins with a year, which time.Parse reads as four
	// characters: a digit or a sign, then three digits. A string that does
	// not begin so is refused before parsing, whose error allocates; an id
	// compared as a value (lessValue) seldom does.
	if len(s) < 4 || !digit(s[0]) && s[0] != '+' && s[0] != '-' || !digits(s[1:4]) {
		return time.Time{}, false
	}
	layout := time.RFC3339Nano
	if len(s) == 14 {
		layout = "20060102T1504Z"
	}
	if len(s) == 15 {
		layout = "20060102-150405"
	}
	if len(s) == 16 {
		layout = "20060102T150405Z"
	}
	t, err := time.Parse(layout, s)
	return t, err == nil
}

type valueKind uint8

const (
	valueNumber valueKind = iota
	valueTimestamp
	valueText
)

func spelledTimestamp(s string) (time.Time, bool) {
	if !timestampSpelling(s) {
		return time.Time{}, false
	}
	return parsedTimestamp(s)
}

func classOf(s string) valueKind {
	if digits(s) {
		return valueNumber
	}
	if _, ok := spelledTimestamp(s); ok {
		return valueTimestamp
	}
	return valueText
}

// mixedValues reports whether first and last fall in different value classes,
// so a field spanning them must fall back to byte order across all its values.
func mixedValues(first, last string) bool {
	return classOf(first) != classOf(last)
}

// lessValue defines a strict total order on field values: numbers before
// timestamps, and timestamps before raw text, with byte order breaking ties.
func lessValue(a, b string) bool {
	an, bn := digits(a), digits(b)
	if an != bn {
		return an
	}
	if an {
		av, bv := strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		if len(av) != len(bv) {
			return len(av) < len(bv)
		}
		if av != bv {
			return av < bv
		}
		return a < b
	}
	ta, ea := spelledTimestamp(a)
	tb, eb := spelledTimestamp(b)
	if ea != eb {
		return ea
	}
	if ea && !ta.Equal(tb) {
		return ta.Before(tb)
	}
	return a < b
}

// PyPI package paths can shard a digest into short hexadecimal folders.
func shortHex(s string) bool {
	if len(s) == 0 || len(s) > 4 {
		return false
	}
	for i := range len(s) {
		if !hex(s[i]) {
			return false
		}
	}
	return true
}

// letterThenDigits reports whether s is one or more ASCII letters followed
// by two or more ASCII digits, such as plate or grid coordinates (A01, B12,
// AB01). Such folder names carry an embedded counter and keep their scan
// unless sibling names prove the folder is a hex shard.
func letterThenDigits(s string) bool {
	i := 0
	for i < len(s) && letter(s[i]) {
		i++
	}
	return i > 0 && len(s)-i >= 2 && digits(s[i:])
}

// scannedShortHex reports whether a shortHex folder name keeps its numeric
// scan (digits or an embedded letter+digits counter) when its width is not
// a hex shard, rather than falling back to a literal folder name.
func scannedShortHex(s string) bool {
	return digits(s) || letterThenDigits(s)
}

// shortHexRoute reports whether a folder route shape can match a shortHex
// name, either all digits ("\x00q") or one or two hex letters followed by
// digits ("A\x00q", "ab\x00q"). Such rules carry HexMask so they stay
// disjoint from a sibling hex-shard width rule.
func shortHexRoute(shape string) bool {
	if shape == mark+"q" {
		return true
	}
	prefix, ok := strings.CutSuffix(shape, mark+"q")
	if !ok || len(prefix) == 0 || len(prefix) > 2 {
		return false
	}
	for i := range len(prefix) {
		if !hex(prefix[i]) || digit(prefix[i]) {
			return false
		}
	}
	return true
}

func classify(s string) string {
	// Climate variable names and media titles can mix cases, digits and words.
	if len(s) > 0 && letter(s[0]) && strings.IndexFunc(s, func(r rune) bool {
		return r > 127 || !alnum(byte(r)) && r != ' ' && r != '_' && r != '(' && r != ')'
	}) < 0 {
		return "words"
	}
	// For other names preserve punctuation (for example module versions),
	// ignoring the spelling and case of each intervening word.
	var b strings.Builder
	word := false
	for i := range len(s) {
		c := s[i]
		if alnum(c) {
			if !word {
				b.WriteByte('w')
			}
			word = true
		} else {
			b.WriteByte('/')
			b.WriteByte(c)
			word = false
		}
	}
	return b.String()
}

// isFolderMarker reports whether a key/size pair is a 0-byte object-store
// folder marker ("a/").
func isFolderMarker(k string, n int64) bool {
	return n == 0 && len(k) > 0 && k[len(k)-1] == '/'
}

func eligible(k string, n int64) (string, bool) {
	switch {
	case !utf8.ValidString(k) || k == "" || isFolderMarker(k, n):
		return "unnamed", false
	case len(k) > TemplateKeyBytes:
		return "key_length", false
	case strings.Count(k, "/") >= TemplateDepthLimit:
		return "depth_limit", false
	case (strings.IndexByte(k, '{') >= 0 || strings.IndexByte(k, '}') >= 0 || strings.IndexByte(k, 0) >= 0) || strings.HasSuffix(k, "/"):
		return "literal", false
	}
	return "", true
}

func splitPath(k string) []part {
	var p []part
	for {
		s, tail, ok := strings.Cut(k, "/")
		if ok {
			p = append(p, folderSegment(s).scan)
		} else {
			p = append(p, scanSegment(s, false))
		}
		if !ok {
			return p
		}
		k = tail
	}
}
