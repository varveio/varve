// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"maps"
	"regexp"
	"slices"
	"time"

	"github.com/varveio/varve/internal/pathcond"
)

// MaxLength is the most characters a query's text holds, filter.query's
// and a usage report's query alike.
const MaxLength = 4096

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
	Refresh []pathcond.ObservedState
	// Automatic is whether the path is an automatic registration, nil for
	// either; RegistrationMethods the registration methods one of which it
	// was registered by, none for any. ReadsAutomatic is set when any term
	// reads either, at any depth.
	Automatic           *bool
	RegistrationMethods []pathcond.RegistrationMethod
	ReadsAutomatic      bool
	// Size, FileSize and OnDisk are ranges of the figure a path is shown
	// by, its sum of lengths and its space on disk; Files of its files.
	Size, FileSize, OnDisk, Files pathcond.ByteRange
	// Modified, Registered and Refreshed are ranges of the path's
	// last_modified_at, registered_at and observed_at.
	Modified, Registered, Refreshed pathcond.TimeRange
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

// Parse reads a paths query, with now as the time that now means in it.
// An error is an *Error.
func Parse(text string, now time.Time) (Query, error) {
	lw, err := lower(text, now, pathsTable)
	if err != nil {
		return Query{}, err
	}

	return lw.query, nil
}

// FileQuery is a usage report's query lowered as Query is, for one file
// of a listing: the members it means, which all hold together, and a
// condition for the rest. A file's tags are the effective tags of the
// nearest registered path at or above it.
type FileQuery struct {
	// Tags are effective tags, each key holding one of its values.
	Tags map[string][]string
	// Missing are keys with no effective value.
	Missing []string
	// Size, FileSize and OnDisk are ranges of the figure a file is shown
	// by, its length and its space on disk.
	Size, FileSize, OnDisk pathcond.ByteRange
	// Modified is a range of the file's modification time.
	Modified pathcond.TimeRange
	// Ext are the extensions one of which the file has, in lower case;
	// "" is none.
	Ext []string
	// MatchesNothing is set when the conditions cannot all hold.
	MatchesNothing bool
	// Condition is the rest, or nil.
	Condition *Condition
	// ReadsNow is set when a time is written relative to now.
	ReadsNow bool
}

// ParseFiles reads a usage report's query, which takes the syntax of a
// paths query with the fields of a file, with now as the time that now
// means in it. An error is an *Error.
func ParseFiles(text string, now time.Time) (FileQuery, error) {
	lw, err := lower(text, now, filesTable)
	if err != nil {
		return FileQuery{}, err
	}

	query := lw.query
	return FileQuery{
		Tags:           query.Tags,
		Missing:        query.Missing,
		Size:           query.Size,
		FileSize:       query.FileSize,
		OnDisk:         query.OnDisk,
		Modified:       query.Modified,
		Ext:            lw.ext,
		MatchesNothing: query.MatchesNothing,
		Condition:      query.Condition,
		ReadsNow:       query.ReadsNow,
	}, nil
}

// lower reads text, a query of the table, and lowers it.
func lower(text string, now time.Time, in table) (*lowering, error) {
	top, err := parse(text, in)
	if err != nil {
		return nil, err
	}

	lw := &lowering{now: now}
	var nodes []node
	if top.or {
		condition, err := lw.condition(top)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, condition)
	} else {
		for _, it := range top.items {
			condition, err := lw.member(it)
			if err != nil {
				return nil, err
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
		return nil, noPosition("a query names at most %d keys, not %d", maxKeys, keys)
	}

	return lw, nil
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
	// ext is a usage report's FileQuery.Ext.
	ext []string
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
			switch {
			case len(it.values) != 1 || !it.values[0].star():
			case it.kind == fieldTag:
				if !slices.Contains(lw.query.Missing, it.key) {
					lw.query.Missing = append(lw.query.Missing, it.key)
				}
				return nil, nil
			case it.kind == fieldExt:
				lw.ext = lw.extensions(it, []string{""})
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
		case it.kind == fieldRegistrationMethod:
			methods, err := lw.registrationMethods(it)
			if err != nil {
				return nil, err
			}
			var held bool
			if lw.query.RegistrationMethods, held = both(lw.query.RegistrationMethods, methods, lw.query.RegistrationMethods != nil); !held {
				lw.matchNothing(field{kind: fieldRegistrationMethod, key: it.key})
			}
			return nil, nil
		case it.kind == fieldAutomatic:
			values, err := lw.automaticValues(it)
			if err != nil {
				return nil, err
			}
			var held bool
			var before []bool
			if lw.query.Automatic != nil {
				before = []bool{*lw.query.Automatic}
			}
			if values, held = both(before, values, before != nil); !held {
				lw.matchNothing(field{kind: fieldAutomatic, key: it.key})
			} else if len(values) == 1 {
				lw.query.Automatic = &values[0]
			}
			return nil, nil
		case it.kind == fieldTag && plainValues(it):
			lw.query.Tags = lw.tags(lw.query.Tags, it)
			return nil, nil
		case it.kind == fieldDirectTag && plainValues(it):
			lw.query.Direct = lw.tags(lw.query.Direct, it)
			return nil, nil
		case it.kind == fieldExt && plainValues(it):
			// No file has the extension "", as in a condition: -ext:* asks
			// for a file with none.
			values := slices.DeleteFunc(distinct(it), func(value string) bool { return value == "" })
			if len(values) == 0 {
				lw.matchNothing(field{kind: fieldExt, key: it.key})
				return nil, nil
			}
			lw.ext = lw.extensions(it, values)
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
	if tags == nil {
		tags = map[string][]string{}
	}
	before, given := tags[term.key]
	var held bool
	if tags[term.key], held = both(before, distinct(term), given); !held {
		lw.matchNothing(field{kind: term.kind, key: term.key})
	}

	return tags
}

// extensions are the extensions an ext term allows beside those before
// it: "" for none.
func (lw *lowering) extensions(term *termNode, values []string) []string {
	ext, held := both(lw.ext, values, lw.ext != nil)
	if !held {
		lw.matchNothing(field{kind: fieldExt, key: term.key})
	}

	return ext
}

// distinct are the texts of a term's values, each once, and for a tag all
// that a value means (pathcond.TagValuesMeant).
func distinct(term *termNode) []string {
	var values []string
	for _, v := range term.values {
		texts := []string{v.text()}
		if term.kind.isTag() {
			texts = pathcond.TagValuesMeant(v.text())
		}
		for _, text := range texts {
			if !slices.Contains(values, text) {
				values = append(values, text)
			}
		}
	}

	return values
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
func refreshStates(term *termNode) ([]pathcond.ObservedState, error) {
	const takes = refreshTakes
	if term.ordered() {
		if _, _, _, err := timeInterval(time.Time{}, term.values[0]); err == nil {
			return nil, queryError(term.start, term.end, "%s; for the time of the last refresh write refreshed:%s", takes, term.match)
		}
		return nil, queryError(term.start, term.end, "%s, not a comparison or a range", takes)
	}

	var states []pathcond.ObservedState
	for _, v := range term.values {
		state := pathcond.ObservedState(v.text())
		if v.wild() || !slices.Contains(refreshWords, state) {
			return nil, orTag(term, v, queryError(v.start, v.end, "%s; for any of them leave it out", takes))
		}
		if !slices.Contains(states, state) {
			states = append(states, state)
		}
	}

	return states, nil
}

// automaticValues are the values an automatic term names, each once, and
// notes that the query reads the field.
func (lw *lowering) automaticValues(term *termNode) ([]bool, error) {
	lw.query.ReadsAutomatic = true
	if term.ordered() {
		return nil, queryError(term.start, term.end, "%s, not a comparison or a range", automaticTakes)
	}

	var values []bool
	for _, v := range term.values {
		if v.wild() || v.text() != "true" && v.text() != "false" {
			return nil, orTag(term, v, queryError(v.start, v.end, "%s; for either, automatic:true,false", automaticTakes))
		}
		if value := v.text() == "true"; !slices.Contains(values, value) {
			values = append(values, value)
		}
	}

	return values, nil
}

// registrationMethods are the methods a registration_method term names,
// each once, and notes that the query reads registrations by method. A
// method is a word, one the record knows or not.
func (lw *lowering) registrationMethods(term *termNode) ([]pathcond.RegistrationMethod, error) {
	lw.query.ReadsAutomatic = true
	if term.ordered() {
		return nil, queryError(term.start, term.end, "%s, not a comparison or a range", registrationMethodTakes)
	}

	var methods []pathcond.RegistrationMethod
	for _, v := range term.values {
		if v.wild() || !methodPattern.MatchString(v.text()) {
			return nil, orTag(term, v, queryError(v.start, v.end, "%s; for any of them, list them, as registration_method:manual,object_count,parent", registrationMethodTakes))
		}
		if method := pathcond.RegistrationMethod(v.text()); !slices.Contains(methods, method) {
			methods = append(methods, method)
		}
	}

	return methods, nil
}

// registrationMethodTakes is what a registration_method term takes.
const registrationMethodTakes = "registration_method: takes a method, as manual, object_count or parent"

// methodPattern is a registration method as the API names one.
var methodPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// automaticTakes is what an automatic term takes.
const automaticTakes = "automatic: takes true or false"

// refreshTakes is what a refresh term takes.
const refreshTakes = "refresh: takes never, absent, truncated or full"

// refreshWords are the refresh states, as a query names them.
var refreshWords = []pathcond.ObservedState{pathcond.ObservedNever, pathcond.ObservedAbsent, pathcond.ObservedTruncated, pathcond.ObservedFull}
