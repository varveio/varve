// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"unicode/utf8"
)

const (
	surrogateMin = rune(0xD800)
	surrogateMax = rune(0xDFFF)
)

// UnicodePrefixSuccessor returns the tightest valid UTF-8 exclusive upper bound
// for bytewise ("C" / BINARY) prefix range scans (value >= prefix AND value < upper).
//
// It drops trailing U+10FFFF runes, increments the last remaining Unicode scalar
// value (skipping the surrogate range U+D800..U+DFFF to U+E000), and returns
// ("", false) when prefix is empty, invalid UTF-8, or consists solely of U+10FFFF
// runes (where value >= prefix alone is exact with no upper bound).
func UnicodePrefixSuccessor(prefix string) (string, bool) {
	if prefix == "" || !utf8.ValidString(prefix) {
		return "", false
	}

	end := len(prefix)
	for end > 0 {
		r, size := utf8.DecodeLastRuneInString(prefix[:end])
		end -= size
		if r == utf8.MaxRune {
			continue
		}
		next := r + 1
		if next >= surrogateMin && next <= surrogateMax {
			next = surrogateMax + 1
		}
		return prefix[:end] + string(next), true
	}

	return "", false
}
