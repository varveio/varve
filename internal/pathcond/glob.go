// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathcond

import (
	"strings"
	"unicode/utf8"
)

// GlobKind classifies a parsed attribute glob pattern (literal parts joined by
// wildcards) for SQL predicate emission across SQLite and PostgreSQL stores.
type GlobKind uint8

const (
	// GlobImpossible matches no stored string attribute (empty pattern,
	// invalid UTF-8, or embedded U+0000).
	GlobImpossible GlobKind = iota
	// GlobAny matches every stored string attribute (all wildcard, e.g. "*").
	GlobAny
	// GlobPrefix matches strings starting with Prefix (bounded by exclusive
	// Upper when Bounded is true).
	GlobPrefix
	// GlobAnchored matches strings starting with Prefix (bounded by exclusive
	// Upper when Bounded is true) that also match Parts.
	GlobAnchored
	// GlobGeneral matches strings by Parts without a leading literal prefix.
	GlobGeneral
)

// NormalizedGlob is the store-independent classification of one attribute
// glob's literal parts.
type NormalizedGlob struct {
	Kind    GlobKind
	Prefix  string
	Upper   string
	Bounded bool
	Parts   []string
}

// NormalizeAttributeGlob classifies parts (literal segments separated by
// wildcards) for SQL predicate compilation. Stored string attributes are always
// valid UTF-8 without U+0000, so any glob containing invalid UTF-8 or U+0000
// classifies as GlobImpossible.
func NormalizeAttributeGlob(parts []string) NormalizedGlob {
	if len(parts) == 0 {
		return NormalizedGlob{Kind: GlobImpossible}
	}
	allEmpty := true
	for _, part := range parts {
		if !utf8.ValidString(part) || strings.ContainsRune(part, '\x00') {
			return NormalizedGlob{Kind: GlobImpossible}
		}
		if part != "" {
			allEmpty = false
		}
	}
	if len(parts) >= 2 && allEmpty {
		return NormalizedGlob{Kind: GlobAny}
	}
	if len(parts) == 2 && parts[0] != "" && parts[1] == "" {
		upper, bounded := UnicodePrefixSuccessor(parts[0])
		return NormalizedGlob{
			Kind:    GlobPrefix,
			Prefix:  parts[0],
			Upper:   upper,
			Bounded: bounded,
		}
	}
	if len(parts) >= 2 && parts[0] != "" {
		upper, bounded := UnicodePrefixSuccessor(parts[0])
		return NormalizedGlob{
			Kind:    GlobAnchored,
			Prefix:  parts[0],
			Upper:   upper,
			Bounded: bounded,
			Parts:   parts,
		}
	}
	return NormalizedGlob{
		Kind:  GlobGeneral,
		Parts: parts,
	}
}
