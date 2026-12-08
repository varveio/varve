// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/pathquery"
)

// maxQueryLength is filter.query's bound, in characters.
const maxQueryLength = 4096

// readQuery reads filter.query into the filter the record applies: the
// members it lowers to, and a condition for what they cannot express.
func (result *pathFilter) readQuery(wire apiv1.PathFilter, now time.Time) error {
	if wire.Query == nil {
		return nil
	}

	const member = "filter.query"
	text := *wire.Query
	if text == "" || utf8.RuneCountInString(text) > maxQueryLength || !utf8.ValidString(text) {
		return invalidQueryMember(member, fmt.Sprintf("query is 1 to %d characters of UTF-8", maxQueryLength))
	}
	query, err := pathquery.Parse(text, now)
	var invalid *pathquery.Error
	if errors.As(err, &invalid) {
		return invalid.Refused(member, text)
	}
	if err != nil {
		return err
	}

	if err := result.readTerms(member, query.Terms); err != nil {
		return err
	}
	if len(query.Tags) > 0 {
		result.effectiveTags = query.Tags
	}
	if len(query.Direct) > 0 {
		result.filter.DirectTags = query.Direct
	}
	result.filter.TagsMissing = query.Missing
	result.filter.Observed = query.Refresh
	result.filter.ShownBytes = query.Size
	result.filter.SizeBytes = query.FileSize
	result.filter.AllocatedBytes = query.OnDisk
	result.filter.FileCount = query.Files
	result.filter.ModifiedAt = query.Modified
	result.filter.RegisteredAt = query.Registered
	result.filter.ObservedAt = query.Refreshed
	result.matchesNothing = query.MatchesNothing
	result.readsNow = query.ReadsNow
	// A nil *Condition in the interface would not be nil.
	if query.Condition != nil {
		result.filter.Condition = query.Condition
	}

	return nil
}

// readTerms reads the query's free text, within the bounds of terms. A
// term is taken literally; one that holds U+0000 can be found in nothing
// the record holds, so it matches nothing rather than being cut short
// where the database reads it.
func (result *pathFilter) readTerms(member string, terms []string) error {
	if len(terms) > maxTerms {
		return invalidQueryMember(member, fmt.Sprintf("%s: free text is at most %d words", member, maxTerms))
	}
	for _, term := range terms {
		if utf8.RuneCountInString(term) > maxTermLength {
			return invalidQueryMember(member, fmt.Sprintf("%s: free text is at most %d characters for each word", member, maxTermLength))
		}
		if strings.ContainsRune(term, '\x00') {
			result.filter.MatchNoStorage = true
		}
	}
	result.filter.Terms = terms

	return nil
}
