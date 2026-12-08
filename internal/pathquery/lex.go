// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import "unicode/utf8"

type tokenKind int

const (
	tokenItem    tokenKind = iota
	tokenOpen              // (
	tokenNotOpen           // -(
	tokenClose             // )
	tokenOr                // OR
	tokenAnd               // AND
)

type token struct {
	kind       tokenKind
	start, end int
}

// lex splits text into tokens: spaces separate items, parentheses are
// tokens of their own, and a quoted run or a character after \ is part of
// its item whatever it holds.
func lex(text string) ([]token, error) {
	var tokens []token
	for at := 0; at < len(text); {
		switch character := text[at]; {
		case isSpace(character):
			at++
		case character == '(':
			tokens = append(tokens, token{kind: tokenOpen, start: at, end: at + 1})
			at++
		case character == ')':
			tokens = append(tokens, token{kind: tokenClose, start: at, end: at + 1})
			at++
		case character == '-' && at+1 < len(text) && text[at+1] == '(':
			tokens = append(tokens, token{kind: tokenNotOpen, start: at, end: at + 2})
			at += 2
		default:
			start := at
			for at < len(text) && !boundary(text[at]) {
				switch text[at] {
				case '\\':
					if at+1 == len(text) {
						return nil, queryError(at, at+1, `a \ escapes the character after it, and none follows`)
					}
					_, size := utf8.DecodeRuneInString(text[at+1:])
					at += 1 + size
				case '"':
					end, err := quoteEnd(text, at)
					if err != nil {
						return nil, err
					}
					at = end
				default:
					at++
				}
			}
			kind := tokenItem
			switch text[start:at] {
			case "OR":
				kind = tokenOr
			case "AND":
				kind = tokenAnd
			}
			tokens = append(tokens, token{kind: kind, start: start, end: at})
		}
	}

	return tokens, nil
}

// boundary reports whether character ends an item.
func boundary(character byte) bool {
	return isSpace(character) || character == '(' || character == ')'
}

// isSpace reports whether character separates items.
func isSpace(character byte) bool {
	return character == ' ' || character == '\t' || character == '\n' || character == '\r'
}

// quoteEnd returns the offset after the quote that closes the one at
// start.
func quoteEnd(text string, start int) (int, error) {
	for at := start + 1; at < len(text); at++ {
		switch text[at] {
		case '\\':
			at++
		case '"':
			return at + 1, nil
		}
	}

	return 0, queryError(start, len(text), "a quote is not closed")
}
