// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"cmp"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/usage"
)

// maxKeys is the most distinct tag and attribute keys one query may
// name, counted together: a key once as an effective tag, once as a tag
// set on the path and once as an attribute.
const maxKeys = 32

// Condition is what a query's terms mean for one row beyond the filter's
// other members: a path of a paths query, or a file of a usage report's.
// It is safe for concurrent use and implements pathcond.PathCondition and
// usage.FileCondition.
type Condition struct {
	root node
	// parts are the conditions root joins by and, its groups by and
	// opened, and owners the tag key each reads alone, effective or set
	// on the path, or "".
	parts     []node
	owners    []string
	keys      keySet // each list sorted, distinct
	conjuncts []pathcond.AttributeTerm
	whole     bool
}

// keySet is what a condition reads of a row: the keys of its effective
// tags, of the tags set on it and of its attributes, and whether it reads
// its facts or its path.
type keySet struct {
	tags, direct, attributes []string
	facts, path              bool
}

// newCondition joins parts by and and collects their keys.
func newCondition(parts []node) *Condition {
	condition := &Condition{root: all(parts)}
	// A group joined by and, in parentheses at any depth, is parts of its
	// own, so that a key's terms are its own however they are grouped.
	condition.parts = conjuncts(parts, nil)
	condition.owners = make([]string, len(condition.parts))
	for index, part := range condition.parts {
		var keys keySet
		part.keys(&keys)
		if tags := slices.Compact(slices.Sorted(slices.Values(slices.Concat(keys.tags, keys.direct)))); len(tags) == 1 && len(keys.attributes) == 0 && !keys.facts && !keys.path {
			condition.owners[index] = tags[0]
		}
	}
	condition.root.keys(&condition.keys)
	condition.whole = attributeConjuncts(condition.root, &condition.conjuncts)
	for _, keys := range []*[]string{&condition.keys.tags, &condition.keys.direct, &condition.keys.attributes} {
		slices.Sort(*keys)
		*keys = slices.Compact(*keys)
	}

	return condition
}

// TagKeys are the tag keys whose effective values the condition reads,
// sorted.
func (condition *Condition) TagKeys() []string {
	return condition.keys.tags
}

// DirectTagKeys are the tag keys whose values set on the path itself the
// condition reads, sorted.
func (condition *Condition) DirectTagKeys() []string {
	return condition.keys.direct
}

// AttributeKeys are the attribute keys the condition reads, sorted.
func (condition *Condition) AttributeKeys() []string {
	return condition.keys.attributes
}

// ReadsFacts reports whether the condition reads a built-in field other
// than the path: a figure, a time or the refresh state.
func (condition *Condition) ReadsFacts() bool {
	return condition.keys.facts
}

// Matches reports whether the row meets the condition. A key the row does
// not carry is absent from its maps, and a figure or time it has none of
// is nil; either meets no term on it. Attribute values are as JSON
// decodes them: a string, float64 or bool is matched and compared; null,
// a list or an object meets only a presence term.
func (condition *Condition) Matches(row pathcond.ConditionRow) bool {
	return condition.root.holds((*pathRow)(&row))
}

// MatchesFile reports whether a file meets the condition of a usage
// report's query. A tag the file has no value of is absent from its map,
// and a figure or time it has none of is nil; either meets no term on it.
func (condition *Condition) MatchesFile(row usage.FileRow) bool {
	return condition.root.holds((*fileRow)(&row))
}

// conjuncts adds to to the nodes nodes are an and of, opening each
// junction by and.
func conjuncts(nodes []node, to []node) []node {
	for _, n := range nodes {
		if j, isJunction := n.(*junction); isJunction && !j.or {
			to = conjuncts(j.items, to)
			continue
		}
		to = append(to, n)
	}

	return to
}

// MatchesWithout is Matches without the conditions joined at the top
// level that read the tag key alone, effective or set on the path, however
// they are written: a group's count under group_unfiltered_keys.
func (condition *Condition) MatchesWithout(row pathcond.ConditionRow, key string) bool {
	for index, part := range condition.parts {
		if condition.owners[index] != key && !part.holds((*pathRow)(&row)) {
			return false
		}
	}

	return true
}

// row is what a condition reads: a field's value, and whether the row
// carries it. A tag, the path, an extension and the refresh state are
// strings, a figure an int64 and a time a time.Time.
type row interface {
	value(f field) (any, bool)
}

// pathRow is a paths query's row.
type pathRow pathcond.ConditionRow

// fileRow is a usage report's row.
type fileRow usage.FileRow

// AttributeConjuncts are the tests on attributes the condition's leaves
// joined by its top-level AND make, and whether those leaves are all of
// it.
func (condition *Condition) AttributeConjuncts() ([]pathcond.AttributeTerm, bool) {
	return condition.conjuncts, condition.whole
}

// attributeConjuncts adds to terms the attribute leaves n is an AND of,
// and reports whether n is nothing else.
func attributeConjuncts(n node, terms *[]pathcond.AttributeTerm) bool {
	switch n := n.(type) {
	case *junction:
		if n.or {
			return false
		}
		whole := true
		for _, item := range n.items {
			whole = attributeConjuncts(item, terms) && whole
		}
		return whole
	case *presence:
		return n.field.attributeTerm(terms, pathcond.AttributeTerm{})
	case *comparison:
		return n.field.attributeTerm(terms, pathcond.AttributeTerm{Operator: n.operator, Bound: n.bound})
	case *oneOf:
		var term pathcond.AttributeTerm
		for _, value := range n.values {
			if pattern, isGlob := value.(glob); isGlob {
				term.Globs = append(term.Globs, pattern)
			} else {
				term.Values = append(term.Values, value)
			}
		}
		return len(n.values) > 0 && n.field.attributeTerm(terms, term)
	}

	return false
}

// attributeTerm adds term, on the field's key, to terms when the field is
// an attribute, and reports whether it is one.
func (f field) attributeTerm(terms *[]pathcond.AttributeTerm, term pathcond.AttributeTerm) bool {
	if f.kind != fieldAttribute {
		return false
	}
	term.Key = f.key
	*terms = append(*terms, term)

	return true
}

// node is a part of a condition: a junction, a negation, or a leaf that
// tests one field.
type node interface {
	holds(row row) bool
	keys(to *keySet)
}

// all is nodes joined by and; one node is itself.
func all(nodes []node) node {
	return joined(false, nodes)
}

// joined is nodes joined by and, or by or; one node is itself.
func joined(or bool, nodes []node) node {
	if len(nodes) == 1 {
		return nodes[0]
	}

	return &junction{or: or, items: nodes}
}

// junction holds when all its items hold, or with or when any does.
type junction struct {
	or    bool
	items []node
}

func (j *junction) holds(row row) bool {
	for _, child := range j.items {
		if child.holds(row) == j.or {
			return j.or
		}
	}

	return !j.or
}

func (j *junction) keys(to *keySet) {
	for _, child := range j.items {
		child.keys(to)
	}
}

// negation holds when its node does not.
type negation struct{ of node }

func (n *negation) holds(row row) bool { return !n.of.holds(row) }

func (n *negation) keys(to *keySet) { n.of.keys(to) }

// field is what a leaf reads: a tag's effective value or its value set on
// the path, an attribute, the path, or a built-in figure, time, state or
// extension, whose key is its word.
type field struct {
	kind fieldKind
	key  string
}

func (row *pathRow) value(f field) (any, bool) {
	switch f.kind {
	case fieldTag:
		value, carried := row.Tags[f.key]
		return value, carried
	case fieldDirectTag:
		value, carried := row.DirectTags[f.key]
		return value, carried
	case fieldAttribute:
		value, carried := row.Attributes[f.key]
		return value, carried
	case fieldPath:
		return row.Path, true
	}

	facts := row.Facts
	if facts == nil {
		return nil, false
	}
	switch f.kind {
	case fieldSize:
		return carried(facts.ShownBytes)
	case fieldFileSize:
		return carried(facts.SizeBytes)
	case fieldOnDisk:
		return carried(facts.AllocatedBytes)
	case fieldFiles:
		return carried(facts.FileCount)
	case fieldModified:
		return carried(facts.ModifiedAt)
	case fieldRefreshed:
		return carried(facts.RefreshedAt)
	case fieldRegistered:
		return facts.RegisteredAt, true
	case fieldRefresh:
		return string(facts.Refresh), true
	case fieldAutomatic:
		return facts.RegistrationMethod.Automatic(), true
	case fieldRegistrationMethod:
		return string(facts.RegistrationMethod), true
	}

	return nil, false
}

func (row *fileRow) value(f field) (any, bool) {
	switch f.kind {
	case fieldTag:
		value, carried := row.Tags[f.key]
		return value, carried
	case fieldSize:
		return carried(row.Size)
	case fieldFileSize:
		return carried(row.FileSize)
	case fieldOnDisk:
		return carried(row.OnDisk)
	case fieldModified:
		return carried(row.Modified)
	case fieldExt:
		return row.Ext, row.Ext != ""
	}

	return nil, false
}

// carried is the value a pointer holds, and whether it holds one.
func carried[T any](value *T) (any, bool) {
	if value == nil {
		return nil, false
	}

	return *value, true
}

func (f field) addKey(to *keySet) {
	switch f.kind {
	case fieldTag:
		to.tags = append(to.tags, f.key)
	case fieldDirectTag:
		to.direct = append(to.direct, f.key)
	case fieldAttribute:
		to.attributes = append(to.attributes, f.key)
	case fieldPath:
		to.path = true
	default:
		to.facts = true
	}
}

// presence holds when the row carries the field.
type presence struct{ field field }

func (leaf *presence) holds(row row) bool {
	_, carried := row.value(leaf.field)
	return carried
}

func (leaf *presence) keys(to *keySet) { leaf.field.addKey(to) }

// oneOf holds when the field's value is one of values: a string, float64
// or bool equal to it, or a string a glob matches. A value of another
// type is never equal.
type oneOf struct {
	field  field
	values []any
}

func (leaf *oneOf) holds(row row) bool {
	value, carried := row.value(leaf.field)
	if !carried {
		return false
	}
	for _, wanted := range leaf.values {
		var equal bool
		switch wanted := wanted.(type) {
		case glob:
			text, isText := value.(string)
			equal = isText && wanted.matches(text)
		default:
			// wanted is a string, float64 or bool, so comparing it to a
			// value of another type, even a list, is false, not a panic.
			equal = wanted == value
		}
		if equal {
			return true
		}
	}

	return false
}

func (leaf *oneOf) keys(to *keySet) { leaf.field.addKey(to) }

// comparison holds when the field's value is of the bound's type and
// compares to it by operator: float64 or string for an attribute,
// *big.Rat or string for a tag, int64 for a figure and time.Time for a
// time. Text compares by bytes. A tag's value is text, and meets a
// *big.Rat bound when it reads as a number, compared exactly.
type comparison struct {
	field    field
	operator string // ">", ">=", "<" or "<="
	bound    any
}

func (leaf *comparison) holds(row row) bool {
	value, carried := row.value(leaf.field)
	if !carried {
		return false
	}
	switch bound := leaf.bound.(type) {
	case float64:
		n, isNumber := value.(float64)
		return isNumber && ordered(cmp.Compare(n, bound), leaf.operator)
	case *big.Rat:
		text, isText := value.(string)
		if !isText {
			return false
		}
		n, isNumber := pathcond.TextNumber(text)
		return isNumber && ordered(n.Cmp(bound), leaf.operator)
	case string:
		text, isText := value.(string)
		return isText && ordered(strings.Compare(text, bound), leaf.operator)
	case int64:
		n, isNumber := value.(int64)
		return isNumber && ordered(cmp.Compare(n, bound), leaf.operator)
	case time.Time:
		at, isTime := value.(time.Time)
		return isTime && ordered(at.Compare(bound), leaf.operator)
	}

	return false
}

// ordered reports whether a value compared to a bound, as cmp.Compare
// answers, meets OPERATOR bound.
func ordered(comparison int, operator string) bool {
	switch operator {
	case ">":
		return comparison > 0
	case ">=":
		return comparison >= 0
	case "<":
		return comparison < 0
	case "<=":
		return comparison <= 0
	}

	return false
}

func (leaf *comparison) keys(to *keySet) { leaf.field.addKey(to) }
