// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

// item is a part of a query's tree: a word, a term or a group.
type item interface{ span() (int, int) }

// wordNode is free text, a filter term.
type wordNode struct {
	text       string
	start, end int
}

// termNode is FIELD:MATCH, perhaps negated.
type termNode struct {
	negated    bool
	kind       fieldKind
	key        string // the key, also of direct:KEY, or the built-in word
	match      string // the text after FIELD:, as written
	operator   string // "", ">", ">=", "<" or "<="
	values     []value
	isRange    bool // values are LOW and HIGH of LOW..HIGH
	start, end int
}

// groupNode is conditions joined by and, or by or.
type groupNode struct {
	negated    bool
	or         bool
	items      []item
	start, end int
}

// ordered reports whether the term compares to its value or is a range,
// rather than matching its values.
func (term *termNode) ordered() bool { return term.operator != "" || term.isRange }

func (word *wordNode) span() (int, int) { return word.start, word.end }

func (term *termNode) span() (int, int) { return term.start, term.end }

func (group *groupNode) span() (int, int) { return group.start, group.end }

// value is one value of a term. parts are its text between the unquoted
// stars, so one part is a value with no wildcard.
type value struct {
	parts      []string
	quoted     bool
	start, end int
}

func (v value) wild() bool { return len(v.parts) > 1 }

func (v value) text() string { return v.parts[0] }

// star reports whether the value is * alone, which means present.
func (v value) star() bool {
	if !v.wild() || v.quoted {
		return false
	}
	for _, part := range v.parts {
		if part != "" {
			return false
		}
	}

	return true
}
