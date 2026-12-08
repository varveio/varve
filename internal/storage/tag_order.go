// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// numberPattern is the text that reads as a number: digits with an
// optional sign, fraction and exponent of at most four digits.
var numberPattern = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]{1,4})?$`)

// TextNumber returns text as the exact number it reads as, when it reads
// as one within the range of a float64, as a tag's value does in a
// comparison and in a sort.
func TextNumber(text string) (*big.Rat, bool) {
	if !numberPattern.MatchString(text) {
		return nil, false
	}
	if n, err := strconv.ParseFloat(text, 64); err != nil || math.IsInf(n, 0) {
		return nil, false
	}

	return new(big.Rat).SetString(text)
}

// TagOrder is a tag value as a sort by tag orders it, read once: its text
// and the exact number it reads as, if it reads as one.
type TagOrder struct {
	Text   string
	number *big.Rat
}

// NewTagOrder reads a tag value for ordering.
func NewTagOrder(text string) TagOrder {
	number, _ := TextNumber(text)
	return TagOrder{Text: text, number: number}
}

// Compare orders two tag values as a sort by tag does: values that read
// as a number first, by their exact value, and two equal as numbers, such
// as 1 and 1.0, by bytes; then the rest, by bytes.
func (a TagOrder) Compare(b TagOrder) int {
	switch {
	case a.number != nil && b.number != nil:
		if order := a.number.Cmp(b.number); order != 0 {
			return order
		}
	case a.number != nil:
		return -1
	case b.number != nil:
		return 1
	}

	return strings.Compare(a.Text, b.Text)
}

// CompareTagValues orders two tag values as TagOrder.Compare does.
func CompareTagValues(a, b string) int {
	return NewTagOrder(a).Compare(NewTagOrder(b))
}
