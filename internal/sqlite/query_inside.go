// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// insideRule says which registered paths that a query's filter does not
// match are inside a path it does, on the partition basis: a path counts
// once, in the summary and its group, whatever paths it lies under, and a
// path it does not match adds its own figures as the matching path it is
// inside would, unless one of the filter's tag conditions fails on its
// tags (inside). One rule reads one storage.
type insideRule struct {
	resource  selectedStorage
	tags      *storageTags
	filter    groupTagFilter
	direct    effectiveTagFilter
	condition storage.PathCondition
	keys      []string
	// attributes are the attribute keys whose figures the groups give.
	attributes []string
	// members are the matching paths: the group each counts in alone
	// (only, "" for every one) and the row the condition read.
	members map[string]insideMember
	// request is the query's filter: the place of its rows and how they
	// were registered.
	request storage.PathFilter
	// automatic are the storage's automatic registrations, each true when
	// a manual registration above it is in the query's place, and
	// unlisted says the list leaves them out (deferred).
	automatic map[string]bool
	unlisted  bool
}

type insideMember struct {
	only string
	row  storage.ConditionRow
}

func newInsideRule(resource selectedStorage, tags *storageTags, filter groupTagFilter, request storage.PathQuery) *insideRule {
	return &insideRule{
		resource:   resource,
		tags:       tags,
		filter:     filter,
		direct:     newEffectiveTagFilter(request.Filter.DirectTags),
		condition:  goCondition(request.Filter.Condition),
		keys:       request.GroupKeys,
		attributes: request.GroupAttributes,
		members:    map[string]insideMember{},
		request:    request.Filter,
	}
}

// readAutomatic reads the automatic registrations of the rule's Bucket and
// which of them have a manual registration above them in the query's
// place.
func (rule *insideRule) readAutomatic(ctx context.Context, queries *sqlcgen.Queries) error {
	rows, err := queries.ListAutomaticPaths(ctx, rule.resource.StoragePK)
	if err != nil {
		return classify(err)
	}
	rule.automatic = make(map[string]bool, len(rows))
	for _, row := range rows {
		rule.automatic[row.Path] = false
	}
	if len(rows) == 0 {
		return nil
	}

	paths, err := queries.ListStoragePaths(ctx, rule.resource.StoragePK)
	if err != nil {
		return classify(err)
	}
	registered := make(map[string]bool, len(paths))
	for _, path := range paths {
		registered[path] = true
	}
	for path := range rule.automatic {
		above := storage.AncestorsFor(extid.Bucket, path)
		above.Next() // the path itself
		for ancestor, ok := above.Next(); ok; ancestor, ok = above.Next() {
			if _, automatic := rule.automatic[ancestor]; registered[ancestor] && !automatic {
				rule.automatic[path] = rule.inPlace(ancestor)
				break
			}
		}
	}
	return nil
}

// deferred reports whether path, which the filter matches, is an
// automatic registration whose objects count where they did before it was
// registered: where the nearest manual registration above it, in the
// query's place, counts them. It is then no match of the figures, unless
// the filter matches it only for how it was registered (row is the one
// the condition read, in the group of only), and is a path inside a match
// like any other (insidePaths), or inside none.
func (rule *insideRule) deferred(path string, row storage.ConditionRow, only string) bool {
	if !rule.automatic[path] {
		return false
	}
	if automatic := rule.request.Automatic; automatic != nil && *automatic {
		return false
	}
	if methods := rule.request.RegistrationMethods; len(methods) > 0 && !slices.Contains(methods, storage.RegisteredManually) {
		return false
	}
	if rule.condition == nil || row.Facts == nil {
		return true
	}
	facts := *row.Facts
	facts.RegistrationMethod = storage.RegisteredManually
	row.Facts = &facts
	_, manual := rule.filter.admits(rule.condition, row, only)
	return manual
}

// inside reports whether path, which the filter does not match, is inside
// ancestor, the nearest path above it that it matches, and the group it
// then counts in alone, "" for every one. The filter is read with path's
// tags and ancestor's every other fact: its effective tags, and of a tag
// the filter reads where it is set, the value set nearest it from it up to
// ancestor. Its attributes, path, text, figures, times and registration
// method are ancestor's, so no condition on them leaves it out, negated
// or not: an attribute describes the path it is set on alone. A path
// outside the query's scope, or in Varve's own folders, is in no match.
func (rule *insideRule) inside(path, ancestor string) (string, bool) {
	member, matched := rule.members[ancestor]
	if !matched || !rule.inScope(path) {
		return "", false
	}

	only := member.only
	mismatch := func(key string) bool {
		if only != "" {
			return only == key
		}
		if !slices.Contains(rule.filter.unfiltered, key) {
			return false
		}
		only = key
		return true
	}
	for _, condition := range rule.filter.effective {
		if !condition.holds(path, rule.tags) && !mismatch(condition.Key) {
			return "", false
		}
	}
	for _, condition := range rule.direct {
		if !condition.meets(rule.set(path, ancestor, condition.Key)) && !mismatch(condition.Key) {
			return "", false
		}
	}
	if rule.condition == nil {
		return only, true
	}

	row := member.row
	row.Tags = make(map[string]string, len(rule.condition.TagKeys()))
	for _, key := range rule.condition.TagKeys() {
		if value, found := rule.tags.value(path, key); found {
			row.Tags[key] = value
		}
	}
	row.DirectTags = make(map[string]string, len(rule.condition.DirectTagKeys()))
	for _, key := range rule.condition.DirectTagKeys() {
		if value, found := rule.set(path, ancestor, key); found {
			row.DirectTags[key] = value
		}
	}
	return rule.filter.admits(rule.condition, row, only)
}

// set is the value of key set nearest path, from path up to ancestor, as
// the condition on a tag set on the path reads it for a path inside
// ancestor.
func (rule *insideRule) set(path, ancestor, key string) (string, bool) {
	above := storage.AncestorsFor(rule.resource.ID.Type, path)
	for at, ok := above.Next(); ok; at, ok = above.Next() {
		if value, set := rule.tags.direct[at][key]; set {
			return value, true
		}
		if at == ancestor {
			break
		}
	}
	return "", false
}

// inScope reports whether path is in the resource's scope and outside
// Varve's own folders the query leaves out.
func (rule *insideRule) inScope(path string) bool {
	id := rule.resource.ID
	for _, own := range rule.resource.Own {
		if storage.AtOrUnder(id, own, path) {
			return false
		}
	}
	if len(rule.resource.Scope) == 0 {
		return true
	}
	for _, subtree := range rule.resource.Scope {
		if storage.AtOrUnder(id, subtree.Path, path) && !slices.ContainsFunc(subtree.Excluding, func(excluded string) bool { return storage.AtOrUnder(id, excluded, path) }) {
			return true
		}
	}
	return false
}

// inPlace reports whether path is in the query's scope (inScope) and at
// or under the filter's ancestor, or under it alone when the filter is
// strictly under it, as appendFilterAncestor keeps a row.
func (rule *insideRule) inPlace(path string) bool {
	if !rule.inScope(path) {
		return false
	}
	ancestor := rule.request.Ancestor
	if ancestor == nil {
		return true
	}
	if !storage.AtOrUnder(rule.resource.ID, *ancestor, path) {
		return false
	}
	if !rule.request.StrictlyUnder {
		return true
	}
	// A Bucket ancestor named without its trailing / names that prefix too.
	prefix := rule.resource.ID.Type == extid.Bucket && *ancestor != "" && !strings.HasSuffix(*ancestor, "/")
	return path != *ancestor && (!prefix || path != *ancestor+"/")
}

// values are path's effective values of the group keys.
func (rule *insideRule) values(path string) []*string {
	values := make([]*string, len(rule.keys))
	for index, key := range rule.keys {
		if value, found := rule.tags.value(path, key); found {
			values[index] = &value
		}
	}
	return values
}

// insidePaths are, of the registered paths of one storage, those that no
// set of sets matches but that are inside a path it does (insideRule),
// each with the sets it is inside: the summary's, "", and the set of each
// unfiltered key whose group it counts in.
func insidePaths(kind extid.Type, registered []string, sets map[string][]string, rule *insideRule) map[string][]string {
	inside := map[string][]string{}
	for _, key := range slices.Sorted(maps.Keys(sets)) {
		matched := make(map[string]bool, len(sets[key]))
		for _, path := range sets[key] {
			matched[path] = true
		}
		for _, path := range registered {
			if matched[path] {
				continue
			}
			above := storage.AncestorsFor(kind, path)
			above.Next() // the path itself
			for ancestor, ok := above.Next(); ok; ancestor, ok = above.Next() {
				if !matched[ancestor] {
					continue
				}
				if only, ok := rule.inside(path, ancestor); ok && (only == "" || only == key) {
					inside[path] = append(inside[path], key)
				}
				break
			}
		}
	}
	return inside
}
