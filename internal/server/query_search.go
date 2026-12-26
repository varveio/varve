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

// readQuery reads filter.query into the filter the record applies: the
// members it lowers to, and a condition for what they cannot express.
func (result *pathFilter) readQuery(wire apiv1.PathFilter, now time.Time) error {
	if wire.Query == nil {
		return nil
	}

	const member = "filter.query"
	query, err := readQueryText(member, *wire.Query, now, pathquery.Parse)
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
	result.filter.Automatic = query.Automatic
	result.filter.RegistrationMethods = query.RegistrationMethods
	if query.ReadsAutomatic {
		result.filter.LeaveOutAutomatic = false
	}
	result.filter.ShownBytes = query.Size
	result.filter.SizeBytes = query.FileSize
	result.filter.AllocatedBytes = query.OnDisk
	result.filter.FileCount = query.Files
	result.filter.ModifiedAt = query.Modified
	result.filter.RegisteredAt = query.Registered
	result.filter.ObservedAt = query.Refreshed
	normalized, emptyTime := result.filter.NormalizeTimeBounds()
	result.filter = normalized
	result.matchesNothing = query.MatchesNothing || emptyTime
	result.readsNow = query.ReadsNow
	// A nil *Condition in the interface would not be nil.
	if query.Condition != nil {
		result.filter.Condition = query.Condition
	}

	return nil
}

// readQueryText reads text, the value of member, with read: a paths
// query or a usage report's. Text out of the bounds of a query is refused,
// and a query read refuses is refused as the API states it, at its
// position in characters.
func readQueryText[Query any](member, text string, now time.Time, read func(string, time.Time) (Query, error)) (Query, error) {
	var none Query
	if text == "" || utf8.RuneCountInString(text) > pathquery.MaxLength || !utf8.ValidString(text) {
		return none, invalidQueryMember(member, fmt.Sprintf("query is 1 to %d characters of UTF-8", pathquery.MaxLength))
	}
	query, err := read(text, now)
	var invalid *pathquery.Error
	if errors.As(err, &invalid) {
		return none, invalid.Refused(member, text)
	}

	return query, err
}

// sortRefusal refuses a sort its closed list does not take: a response's
// name for a figure with the word to write, where the list takes that
// word, and any other text as fallback says.
func sortRefusal[Sort interface {
	~string
	Valid() bool
}](text Sort, fallback string) error {
	if word := pathquery.SortWord(string(text)); word != "" && Sort(word).Valid() {
		return invalidParameter("sort", fmt.Sprintf("sort: %s is the response's name; write %s", text, word))
	}

	return invalidParameter("sort", fallback)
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
