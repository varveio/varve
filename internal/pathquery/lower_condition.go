// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"cmp"
	"math/big"
	"slices"
	"strings"
	"unicode"

	"github.com/varveio/varve/internal/pathcond"
)

// condition lowers a term or a group to a condition. A field a path
// lacks meets no term on it, so a negated term keeps the path.
func (lw *lowering) condition(it item) (node, error) {
	switch it := it.(type) {
	case *wordNode:
		return nil, queryError(it.start, it.end, "free text goes outside parentheses and OR; to match the path, write path:*%s*", it.text)
	case *groupNode:
		var nodes []node
		for _, inner := range it.items {
			condition, err := lw.condition(inner)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, condition)
		}
		return negated(it.negated, joined(it.or, nodes)), nil
	}

	term := it.(*termNode)
	f := field{kind: term.kind, key: term.key}
	var condition node
	var err error
	switch {
	case term.kind.isTag():
		condition, err = tagCondition(f, term)
	case term.kind == fieldAttribute:
		condition, err = attributeCondition(f, term)
	case term.kind == fieldPath || term.kind == fieldExt:
		condition, err = patternCondition(f, term)
	default:
		condition, err = lw.factCondition(f, term)
	}
	if err != nil {
		return nil, err
	}

	return negated(term.negated, condition), nil
}

// negated is condition, or its negation when the item is negated.
func negated(isNegated bool, condition node) node {
	if isNegated {
		return &negation{condition}
	}

	return condition
}

// tagCondition is a tag's value, effective or direct, being one of the
// term's values, or comparing to its bound: a number when the bound reads
// as one, and text otherwise.
func tagCondition(f field, term *termNode) (node, error) {
	if term.ordered() {
		return orderedCondition(f, term)
	}

	return textCondition(f, term), nil
}

// patternCondition is the path or an extension being one of the term's
// values, each text or a glob.
func patternCondition(f field, term *termNode) (node, error) {
	if term.ordered() {
		return nil, queryError(term.start, term.end, "%s takes text or a pattern, not a comparison", term.key)
	}

	return textCondition(f, term), nil
}

// textCondition is a tag, the path or an extension being one of the
// term's values, each text or a glob; * alone is the field being present. A
// tag also meets the form in which a write stores the value.
func textCondition(f field, term *termNode) node {
	if len(term.values) == 1 && term.values[0].star() {
		return &presence{f}
	}

	values := make([]any, 0, len(term.values))
	for _, v := range term.values {
		switch {
		case v.wild():
			values = append(values, newGlob(v.parts))
			if f.kind.isTag() {
				if parts := cleanParts(v.parts); parts != nil {
					values = append(values, newGlob(parts))
				}
			}
		case f.kind.isTag():
			for _, text := range pathcond.TagValuesMeant(v.text()) {
				values = append(values, text)
			}
		default:
			values = append(values, v.text())
		}
	}

	return &oneOf{f, values}
}

// cleanParts is pathcond.CleanText of a wildcard value's parts: white space
// beside a star stays, since it is inside the value. It is nil when that
// changes nothing, and when it leaves only stars, which any value meets.
func cleanParts(parts []string) []string {
	clean := make([]string, len(parts))
	for index, part := range parts {
		clean[index] = strings.ReplaceAll(part, "\r\n", "\n")
	}
	last := len(clean) - 1
	clean[0] = strings.TrimLeftFunc(clean[0], unicode.IsSpace)
	clean[last] = strings.TrimRightFunc(clean[last], unicode.IsSpace)
	if slices.Equal(clean, parts) || !slices.ContainsFunc(clean, func(part string) bool { return part != "" }) {
		return nil
	}

	return clean
}

// orderedCondition is a comparison, or a range with both ends included,
// of numbers when its values are numbers and of text otherwise.
func orderedCondition(f field, term *termNode) (node, error) {
	if term.operator != "" {
		return &comparison{f, term.operator, boundValue(f, term.values[0])}, nil
	}

	low, high := term.values[0], term.values[1]
	_, lowNumber := number(low)
	_, highNumber := number(high)
	if lowNumber != highNumber {
		return nil, queryError(term.start, term.end, "both ends of a range are numbers, or both are text")
	}

	return &between{field: f, low: boundValue(f, low), high: boundValue(f, high)}, nil
}

func attributeCondition(f field, term *termNode) (node, error) {
	switch {
	case term.ordered():
		return orderedCondition(f, term)
	case slices.ContainsFunc(term.values, value.star):
		// One value that is * alone allows any value: the key is present.
		return &presence{f}, nil
	}

	// An unquoted value is each type it reads as, a number or true or
	// false, and text; a wildcard matches text only.
	var values []any
	for _, v := range term.values {
		switch {
		case v.wild():
			values = append(values, newGlob(v.parts))
		case v.quoted:
			values = append(values, v.text())
		default:
			if n, isNumber := number(v); isNumber {
				values = append(values, n)
			} else if v.text() == "true" || v.text() == "false" {
				values = append(values, v.text() == "true")
			}
			values = append(values, v.text())
		}
	}

	return &oneOf{f, values}, nil
}

// factCondition is a condition on a built-in figure, time or refresh
// state, cut at the same bounds as the member the term lowers to at the
// top level.
func (lw *lowering) factCondition(f field, term *termNode) (node, error) {
	if term.kind == fieldRegistrationMethod {
		methods, err := lw.registrationMethods(term)
		if err != nil {
			return nil, err
		}
		wanted := make([]any, len(methods))
		for index, method := range methods {
			wanted[index] = string(method)
		}
		return &oneOf{f, wanted}, nil
	}
	if term.kind == fieldAutomatic {
		values, err := lw.automaticValues(term)
		if err != nil {
			return nil, err
		}
		wanted := make([]any, len(values))
		for index, value := range values {
			wanted[index] = value
		}
		return &oneOf{f, wanted}, nil
	}
	if term.kind == fieldRefresh {
		states, err := refreshStates(term)
		if err != nil {
			return nil, err
		}
		values := make([]any, len(states))
		for index, state := range states {
			values[index] = string(state)
		}
		return &oneOf{f, values}, nil
	}
	if err := oneValue(term); err != nil {
		return nil, err
	}
	if term.values[0].star() {
		return &presence{f}, nil
	}

	if term.kind.isSize() {
		gte, lt, nothing, err := sizeBounds(term)
		if err != nil {
			return nil, err
		}
		if nothing {
			return &oneOf{f, nil}, nil
		}
		return rangeNode(f, gte, lt), nil
	}
	gte, lt, nothing, err := lw.timeBounds(term)
	if err != nil {
		return nil, err
	}
	if nothing {
		return &oneOf{f, nil}, nil
	}

	return rangeNode(f, gte, lt), nil
}

// rangeNode is the field being in [gte, lt), a nil bound open; with both
// open, the field being present.
func rangeNode[T any](f field, gte, lt *T) node {
	var nodes []node
	if gte != nil {
		nodes = append(nodes, &comparison{f, ">=", *gte})
	}
	if lt != nil {
		nodes = append(nodes, &comparison{f, "<", *lt})
	}
	if len(nodes) == 0 {
		return &presence{f}
	}

	return all(nodes)
}

// boundValue is v as a number when it reads as one and is not quoted, and as
// text otherwise; a value of the other type does not compare with it. A
// tag's text is the bound as a write stores it, unless that is empty. A
// tag's number is exact, as its values are compared; an attribute's is
// the float64 its values are.
func boundValue(f field, v value) any {
	exact, isNumber := exactNumber(v)
	switch {
	case !isNumber && f.kind.isTag():
		return cmp.Or(pathcond.CleanText(v.text()), v.text())
	case !isNumber:
		return v.text()
	case f.kind.isTag():
		return exact
	}
	n, _ := exact.Float64()

	return n
}

// number returns v as a number when it is an unquoted, finite number.
func number(v value) (float64, bool) {
	exact, isNumber := exactNumber(v)
	if !isNumber {
		return 0, false
	}
	n, _ := exact.Float64()

	return n, true
}

// exactNumber is number, exactly.
func exactNumber(v value) (*big.Rat, bool) {
	if v.quoted || v.wild() {
		return nil, false
	}

	return pathcond.TextNumber(v.text())
}
