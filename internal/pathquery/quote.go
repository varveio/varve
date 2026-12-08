// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"strconv"
	"strings"
)

// QuoteValue writes value to be read to the letter, as one value of a
// term: in double quotes, with " and \ escaped.
func QuoteValue(value string) string {
	return `"` + valueQuoter.Replace(value) + `"`
}

var valueQuoter = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// TagField is how a query names a tag key: as itself, or in quotes when
// it is a reserved word.
func TagField(key string) string {
	if _, reserved := builtins[key]; reserved {
		return strconv.Quote(key)
	}

	return key
}

// And joins two queries so that both hold. A query whose top level is
// joined by OR goes in parentheses first, since OR is not mixed with
// conditions side by side. An empty query leaves the other as it is. A
// query that cannot be split, as one that ends in \ or an open quote, goes
// last, where it cannot take in the other and is still refused.
func And(query, term string) string {
	query, term = strings.TrimSpace(query), strings.TrimSpace(term)
	switch {
	case query == "":
		return term
	case term == "":
		return query
	}
	if _, err := lex(query); err != nil {
		query, term = term, query
	}

	return grouped(query) + " " + grouped(term)
}

// grouped is query in parentheses when its top level is joined by OR. A
// query that cannot be split is left as it is, for the server to refuse.
func grouped(query string) string {
	tokens, err := lex(query)
	if err != nil {
		return query
	}
	depth := 0
	for _, tok := range tokens {
		switch tok.kind {
		case tokenOpen, tokenNotOpen:
			depth++
		case tokenClose:
			depth--
		case tokenOr:
			if depth == 0 {
				return "(" + query + ")"
			}
		}
	}

	return query
}
