// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"errors"
	"strings"
	"time"
)

// refusal is why a usage report's query refuses the term a hint would
// suggest, read and lowered as the query is, so the hint never offers
// it; nil when the query takes the term, and in a paths query. Its
// offsets are in the suggestion.
func (reader *parser) refusal(suggestion string) *Error {
	if reader.table != filesTable {
		return nil
	}
	var invalid *Error
	if _, err := lower(suggestion, time.Now(), reader.table); errors.As(err, &invalid) {
		return invalid
	}

	return nil
}

// refusedHint is the refusal, at start..end, of the term a hint would
// suggest when a usage report's query refuses that term too; nil when
// the query takes it, and in a paths query.
func (reader *parser) refusedHint(suggestion string, start, end int) error {
	if invalid := reader.refusal(suggestion); invalid != nil {
		return queryError(start, end, "%s", invalid.message)
	}

	return nil
}

// commaValues writes the values in the parentheses that open at
// tokens[at] as a field takes them, joined by commas, for a query written
// as another language writes one: (prod OR dev) and (prod, dev) are both
// prod,dev. It is "" when the parentheses hold anything but values, as a
// term is not one; end is the offset after them.
func (reader *parser) commaValues(at int) (values string, end int) {
	var parts []string
	for _, tok := range reader.tokens[at+1:] {
		switch tok.kind {
		case tokenItem:
			part := strings.Trim(reader.text[tok.start:tok.end], ",")
			if upperHead.MatchString(part) || quotedTermHead.MatchString(part) {
				return "", 0
			}
			if part != "" {
				parts = append(parts, part)
			}
		case tokenOr:
		case tokenClose:
			return strings.Join(parts, ","), tok.end
		default:
			return "", 0
		}
	}

	return "", 0
}

// condition is the text of the condition that starts at tokens[at], an
// item or one in parentheses, and the offset after it; "" when there is
// none.
func (reader *parser) condition(at int) (text string, end int) {
	if at >= len(reader.tokens) {
		return "", 0
	}
	switch first := reader.tokens[at]; first.kind {
	case tokenItem:
		return reader.text[first.start:first.end], first.end
	case tokenOpen:
		depth := 0
		for _, tok := range reader.tokens[at:] {
			switch tok.kind {
			case tokenOpen, tokenNotOpen:
				depth++
			case tokenClose:
				if depth--; depth == 0 {
					return reader.text[first.start:tok.end], tok.end
				}
			}
		}
	}

	return "", 0
}

// luceneRange writes a range given as Lucene writes one, [LOW TO HIGH],
// {LOW TO HIGH} or one of each, the term at tokens[at] with head, as
// -@key:, and match, as [LOW, and the two items after it. [ and ] include
// their end, { and } do not, and * is an open end. It is "" when the term
// and the items after it are not such a range; end is the offset after
// it.
func (reader *parser) luceneRange(head, match string) (rewritten string, end int) {
	if len(match) < 2 || (match[0] != '[' && match[0] != '{') || reader.at+2 >= len(reader.tokens) {
		return "", 0
	}
	to, last := reader.tokens[reader.at+1], reader.tokens[reader.at+2]
	high := reader.text[last.start:last.end]
	if to.kind != tokenItem || last.kind != tokenItem || !strings.EqualFold(reader.text[to.start:to.end], "TO") ||
		len(high) < 2 || (!strings.HasSuffix(high, "]") && !strings.HasSuffix(high, "}")) {
		return "", 0
	}

	field := strings.TrimPrefix(head, "-")
	low, lowIncluded := match[1:], match[0] == '['
	high, highIncluded := high[:len(high)-1], strings.HasSuffix(high, "]")
	var terms []string
	switch {
	case lowIncluded && highIncluded && low != "*" && high != "*":
		terms = append(terms, field+low+".."+high)
	default:
		if low != "*" {
			terms = append(terms, field+bound(">", lowIncluded)+low)
		}
		if high != "*" {
			terms = append(terms, field+bound("<", highIncluded)+high)
		}
	}
	rewritten = strings.Join(terms, " ")
	switch {
	case len(terms) == 0:
		rewritten = field + "*"
	case len(terms) > 1 && head != field:
		rewritten = "(" + rewritten + ")"
	}
	if head != field {
		rewritten = "-" + rewritten
	}

	return rewritten, last.end
}

// bound is operator, > or <, with = when the end is included.
func bound(operator string, included bool) string {
	if included {
		return operator + "="
	}

	return operator
}
