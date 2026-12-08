// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"maps"
	"slices"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// Query is a query lowered to the filter members it means, which all
// hold together. A condition the members cannot express is Condition.
type Query struct {
	// Terms are the free text, as the filter's terms.
	Terms []string
	// Tags are effective tags, each key holding one of its values.
	Tags map[string][]string
	// Direct are tags set on the path itself, each key holding one of its
	// values.
	Direct map[string][]string
	// Missing are keys with no effective value.
	Missing []string
	// Refresh are the refresh states one of which the path is in.
	Refresh []storage.ObservedState
	// Size, FileSize and OnDisk are ranges of the figure a path is shown
	// by, its sum of lengths and its space on disk; Files of its files.
	Size, FileSize, OnDisk, Files storage.ByteRange
	// Modified, Registered and Refreshed are ranges of the path's
	// last_modified_at, registered_at and observed_at.
	Modified, Registered, Refreshed storage.TimeRange
	// MatchesNothing is set when the conditions cannot all hold, as
	// env:prod env:dev. Condition then holds for no path either, by a
	// term on the field whose terms cannot all hold, so that a key's
	// group under group_unfiltered_keys can leave its own out.
	MatchesNothing bool
	// Condition is the rest, or nil.
	Condition *Condition
	// ReadsNow is set when a time is written relative to now, which a
	// later page must read the same.
	ReadsNow bool
}

// ParseQuery reads a query, with now as the time that now means in it.
// An error is an *Error.
func Parse(text string, now time.Time) (Query, error) {
	top, err := parse(text)
	if err != nil {
		return Query{}, err
	}

	lw := &lowering{now: now}
	var nodes []node
	if top.or {
		condition, err := lw.condition(top)
		if err != nil {
			return Query{}, err
		}
		nodes = append(nodes, condition)
	} else {
		for _, it := range top.items {
			condition, err := lw.member(it)
			if err != nil {
				return Query{}, err
			}
			if condition != nil {
				nodes = append(nodes, condition)
			}
		}
	}
	// A term on each such field that no path meets says so in the
	// condition too.
	for _, f := range lw.nothing {
		nodes = append(nodes, &oneOf{f, nil})
	}
	if len(nodes) > 0 {
		lw.query.Condition = newCondition(nodes)
	}
	if keys := lw.query.keys(); keys > maxKeys {
		return Query{}, noPosition("a query names at most %d keys, not %d", maxKeys, keys)
	}

	return lw.query, nil
}

// keys is how many keys the query names: each once as an effective tag,
// once as a tag set on the path and once as an attribute.
func (query *Query) keys() int {
	tags := slices.Concat(slices.Collect(maps.Keys(query.Tags)), query.Missing)
	direct := slices.Collect(maps.Keys(query.Direct))
	var attributes []string
	if condition := query.Condition; condition != nil {
		tags = append(tags, condition.keys.tags...)
		direct = append(direct, condition.keys.direct...)
		attributes = condition.keys.attributes
	}
	slices.Sort(tags)
	slices.Sort(direct)

	return len(slices.Compact(tags)) + len(slices.Compact(direct)) + len(attributes)
}

type lowering struct {
	now   time.Time
	query Query
	// nothing are the fields whose terms at the top level cannot all
	// hold.
	nothing []field
}

// matchNothing notes that the terms on f at the top level cannot all
// hold.
func (lw *lowering) matchNothing(f field) {
	lw.query.MatchesNothing = true
	if !slices.Contains(lw.nothing, f) {
		lw.nothing = append(lw.nothing, f)
	}
}

// member lowers an item of the top level: to a filter member where one
// expresses it, and otherwise to a condition, which it returns.
func (lw *lowering) member(it item) (node, error) {
	switch it := it.(type) {
	case *wordNode:
		lw.query.Terms = append(lw.query.Terms, it.text)
		return nil, nil
	case *termNode:
		switch {
		case it.negated:
			if it.kind == fieldTag && len(it.values) == 1 && it.values[0].star() {
				if !slices.Contains(lw.query.Missing, it.key) {
					lw.query.Missing = append(lw.query.Missing, it.key)
				}
				return nil, nil
			}
		case it.kind.isSize() || it.kind.isTime():
			return nil, lw.narrowRange(it)
		case it.kind == fieldRefresh:
			states, err := refreshStates(it)
			if err != nil {
				return nil, err
			}
			var held bool
			if lw.query.Refresh, held = both(lw.query.Refresh, states, lw.query.Refresh != nil); !held {
				lw.matchNothing(field{kind: fieldRefresh, key: it.key})
			}
			return nil, nil
		case it.kind == fieldTag && plainValues(it):
			lw.query.Tags = lw.tags(lw.query.Tags, it)
			return nil, nil
		case it.kind == fieldDirectTag && plainValues(it):
			lw.query.Direct = lw.tags(lw.query.Direct, it)
			return nil, nil
		}
	}

	return lw.condition(it)
}

// plainValues reports whether a tag term is one or more values with no
// wildcard, as effective_tags matches them.
func plainValues(term *termNode) bool {
	if term.ordered() {
		return false
	}
	for _, v := range term.values {
		if v.wild() {
			return false
		}
	}

	return true
}

// tags adds a tag term to tags, effective or direct; a key given twice
// keeps the values both allow.
func (lw *lowering) tags(tags map[string][]string, term *termNode) map[string][]string {
	var values []string
	for _, v := range term.values {
		if !slices.Contains(values, v.text()) {
			values = append(values, v.text())
		}
	}
	if tags == nil {
		tags = map[string][]string{}
	}
	before, given := tags[term.key]
	var held bool
	if tags[term.key], held = both(before, values, given); !held {
		lw.matchNothing(field{kind: term.kind, key: term.key})
	}

	return tags
}

// both is the values before and values allow: values when before was not
// given. held is false when none is left, and before stays.
func both[T comparable](before, values []T, given bool) (_ []T, held bool) {
	if !given {
		return values, true
	}
	values = slices.DeleteFunc(slices.Clone(values), func(value T) bool { return !slices.Contains(before, value) })
	if len(values) == 0 {
		return before, false
	}

	return values, true
}

// refreshStates are the states a refresh term names, each once.
func refreshStates(term *termNode) ([]storage.ObservedState, error) {
	const takes = refreshTakes
	if term.ordered() {
		if _, _, _, err := timeInterval(time.Time{}, term.values[0]); err == nil {
			return nil, queryError(term.start, term.end, "%s; for the time of the last refresh write refreshed:%s", takes, term.match)
		}
		return nil, queryError(term.start, term.end, "%s, not a comparison or a range", takes)
	}

	var states []storage.ObservedState
	for _, v := range term.values {
		state := storage.ObservedState(v.text())
		if v.wild() || !slices.Contains(refreshWords, state) {
			return nil, orTag(term, v, queryError(v.start, v.end, "%s; for any of them leave it out", takes))
		}
		if !slices.Contains(states, state) {
			states = append(states, state)
		}
	}

	return states, nil
}

// refreshTakes is what a refresh term takes.
const refreshTakes = "refresh: takes never, absent, truncated or full"

// refreshWords are the refresh states, as a query names them.
var refreshWords = []storage.ObservedState{storage.ObservedNever, storage.ObservedAbsent, storage.ObservedTruncated, storage.ObservedFull}
