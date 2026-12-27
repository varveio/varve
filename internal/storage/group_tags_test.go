// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"reflect"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

func TestTagConditions(t *testing.T) {
	conditions := TagConditions(map[string][]string{"team": {"a", "b"}, "env": {"prod"}}, []string{"owner"})
	if len(conditions) != 3 || conditions[0].Key != "env" || conditions[1].Key != "team" || conditions[2].Key != "owner" {
		t.Fatalf("conditions %v", conditions)
	}
	for _, test := range []struct {
		condition TagCondition
		value     string
		found     bool
		want      bool
	}{
		{conditions[1], "b", true, true},
		{conditions[1], "c", true, false},
		{conditions[1], "", false, false},
		{conditions[2], "", false, true},
		{conditions[2], "", true, false},
	} {
		if got := test.condition.Meets(test.value, test.found); got != test.want {
			t.Errorf("%q meets %+v: %t", test.value, test.condition, got)
		}
	}
}

func TestGroupTagFilterMatch(t *testing.T) {
	filter := GroupTagFilter{
		Effective:  TagConditions(map[string][]string{"env": {"prod"}, "team": {"a"}}, []string{"owner"}),
		Direct:     TagConditions(map[string][]string{"env": {"prod"}, "tier": {"1"}}, nil),
		Unfiltered: []string{"env", "team"},
	}
	type tags = map[string]string
	for _, test := range []struct {
		name              string
		only              string
		effective, direct tags
		want              string
		ok                bool
	}{
		{"every condition", "", tags{"env": "prod", "team": "a"}, tags{"env": "prod", "tier": "1"}, "", true},
		{"one unfiltered key, twice", "", tags{"env": "dev", "team": "a"}, tags{"tier": "1"}, "env", true},
		{"two unfiltered keys", "", tags{"env": "dev"}, tags{"tier": "1"}, "", false},
		{"a filtered key", "", tags{"env": "prod", "team": "a", "owner": "x"}, tags{"env": "prod", "tier": "1"}, "", false},
		{"a filtered direct key", "", tags{"env": "prod", "team": "a"}, tags{"env": "prod"}, "", false},
		{"another key than the one known", "team", tags{"env": "dev", "team": "a"}, tags{"tier": "1"}, "", false},
		{"the one known", "team", tags{"env": "prod"}, tags{"env": "prod", "tier": "1"}, "team", true},
	} {
		value := func(of tags) func(string) (string, bool) {
			return func(key string) (string, bool) { value, found := of[key]; return value, found }
		}
		got, ok := filter.Match(test.only, value(test.effective), value(test.direct))
		if got != test.want || ok != test.ok {
			t.Errorf("%s: %q, %t; want %q, %t", test.name, got, ok, test.want, test.ok)
		}
	}
}

type stubPathCondition struct {
	tagKeys       []string
	directTagKeys []string
	attributeKeys []string
	readsFacts    bool
	conjuncts     []AttributeTerm
	whole         bool
	matches       func(row ConditionRow) bool
	without       func(row ConditionRow, key string) bool
}

func (c stubPathCondition) TagKeys() []string                           { return c.tagKeys }
func (c stubPathCondition) DirectTagKeys() []string                     { return c.directTagKeys }
func (c stubPathCondition) AttributeKeys() []string                     { return c.attributeKeys }
func (c stubPathCondition) ReadsFacts() bool                            { return c.readsFacts }
func (c stubPathCondition) AttributeConjuncts() ([]AttributeTerm, bool) { return c.conjuncts, c.whole }
func (c stubPathCondition) Matches(row ConditionRow) bool {
	if c.matches == nil {
		return true
	}
	return c.matches(row)
}
func (c stubPathCondition) MatchesWithout(row ConditionRow, key string) bool {
	if c.without == nil {
		return c.Matches(row)
	}
	return c.without(row, key)
}

func TestGroupTagFilterAdmitsCondition(t *testing.T) {
	// Condition requires effective env=="prod", team=="a", and owner=="x".
	cond := stubPathCondition{
		tagKeys: []string{"env", "team", "owner"},
		matches: func(row ConditionRow) bool {
			return row.Tags["env"] == "prod" && row.Tags["team"] == "a" && row.Tags["owner"] == "x"
		},
		without: func(row ConditionRow, key string) bool {
			return (key == "env" || row.Tags["env"] == "prod") &&
				(key == "team" || row.Tags["team"] == "a") &&
				(key == "owner" || row.Tags["owner"] == "x")
		},
	}
	filter := GroupTagFilter{Unfiltered: []string{"env", "team"}}

	for _, test := range []struct {
		name string
		cond PathCondition
		only string
		tags map[string]string
		want string
		ok   bool
	}{
		{"nil condition keeps only", nil, "env", nil, "env", true},
		{"matches whole", cond, "", map[string]string{"env": "prod", "team": "a", "owner": "x"}, "", true},
		{"fails one unfiltered key", cond, "", map[string]string{"env": "dev", "team": "a", "owner": "x"}, "env", true},
		{"fails two unfiltered keys", cond, "", map[string]string{"env": "dev", "team": "b", "owner": "x"}, "", false},
		{"fails filtered key", cond, "", map[string]string{"env": "prod", "team": "a", "owner": "y"}, "", false},
		{"existing only matches without it", cond, "team", map[string]string{"env": "prod", "team": "b", "owner": "x"}, "team", true},
		{"existing only fails another key", cond, "team", map[string]string{"env": "dev", "team": "b", "owner": "x"}, "", false},
	} {
		got, ok := filter.AdmitsCondition(test.cond, ConditionRow{Tags: test.tags}, test.only)
		if got != test.want || ok != test.ok {
			t.Errorf("%s: (%q, %t), want (%q, %t)", test.name, got, ok, test.want, test.ok)
		}
	}
}

func TestGroupTagFilterDeferAutomatic(t *testing.T) {
	onlyAuto := stubPathCondition{
		readsFacts: true,
		matches: func(row ConditionRow) bool {
			return row.Facts != nil && row.Facts.RegistrationMethod != RegisteredManually
		},
	}
	alwaysTrue := stubPathCondition{
		readsFacts: true,
		matches:    func(ConditionRow) bool { return true },
	}
	autoTrue := true
	autoFalse := false
	filter := GroupTagFilter{Unfiltered: []string{"env"}}
	autoRow := ConditionRow{Facts: &PathFacts{RegistrationMethod: RegisteredByObjectCount}}

	for _, test := range []struct {
		name    string
		request PathFilter
		cond    PathCondition
		row     ConditionRow
		want    bool
	}{
		{"default defers", PathFilter{}, nil, ConditionRow{}, true},
		{"automatic true does not defer", PathFilter{Automatic: &autoTrue}, nil, ConditionRow{}, false},
		{"automatic false still defers", PathFilter{Automatic: &autoFalse}, nil, ConditionRow{}, true},
		{"registration methods without manual", PathFilter{RegistrationMethods: []RegistrationMethod{RegisteredByObjectCount}}, nil, ConditionRow{}, false},
		{"registration methods including manual", PathFilter{RegistrationMethods: []RegistrationMethod{RegisteredManually, RegisteredByObjectCount}}, nil, ConditionRow{}, true},
		{"condition requiring automatic does not defer", PathFilter{}, onlyAuto, autoRow, false},
		{"condition accepting manual defers", PathFilter{}, alwaysTrue, autoRow, true},
		{"nil facts defers", PathFilter{}, onlyAuto, ConditionRow{}, true},
	} {
		if got := filter.DeferAutomatic(test.request, test.cond, test.row, ""); got != test.want {
			t.Errorf("%s: DeferAutomatic = %t, want %t", test.name, got, test.want)
		}
	}
}

func TestGroupInsideFilter(t *testing.T) {
	// Condition requires ancestor's attribute "score" >= 10, path's effective
	// tag "env" == "prod", and path-to-ancestor direct tag "tier" == "1".
	cond := stubPathCondition{
		tagKeys:       []string{"env"},
		directTagKeys: []string{"tier"},
		attributeKeys: []string{"score"},
		matches: func(row ConditionRow) bool {
			score, _ := row.Attributes["score"].(float64)
			return score >= 10 && row.Tags["env"] == "prod" && row.DirectTags["tier"] == "1"
		},
		without: func(row ConditionRow, key string) bool {
			score, _ := row.Attributes["score"].(float64)
			return score >= 10 &&
				(key == "env" || row.Tags["env"] == "prod") &&
				(key == "tier" || row.DirectTags["tier"] == "1")
		},
	}
	request := PathQuery{
		Tags: map[string][]string{"team": {"core"}},
		Filter: PathFilter{
			TagsMissing: []string{"archive"},
			DirectTags:  map[string][]string{"stage": {"live"}},
			Condition:   cond,
		},
		GroupUnfilteredKeys: []string{"env", "team"},
	}
	inside := NewGroupInsideFilter(request)

	wantKeys := []string{"archive", "env", "stage", "team", "tier"}
	if got := inside.TagKeys(); !slices.Equal(got, wantKeys) {
		t.Fatalf("TagKeys = %q, want %q", got, wantKeys)
	}

	direct := map[string]map[string]string{
		"":             {"team": "core", "env": "prod", "stage": "live", "tier": "1"},
		"a":            {"stage": "live", "tier": "1"},
		"a/b":          {},
		"a/b/c":        {"env": "dev"},
		"a/b/override": {"tier": "2"},
		"p/":           {"stage": "live", "tier": "1"},
		"p/q/":         {},
	}
	directAt := func(at, key string) (string, bool) {
		v, ok := direct[at][key]
		return v, ok
	}
	effectiveOf := func(kind extid.Type, path string) func(string) (string, bool) {
		return func(key string) (string, bool) {
			above := AncestorsFor(kind, path)
			for at, ok := above.Next(); ok; at, ok = above.Next() {
				if v, set := directAt(at, key); set {
					return v, true
				}
			}
			return "", false
		}
	}
	ancestorRow := ConditionRow{Path: "a", Attributes: map[string]any{"score": float64(20)}}

	for _, test := range []struct {
		name     string
		kind     extid.Type
		path     string
		ancestor string
		only     string
		want     string
		ok       bool
	}{
		{"filesystem inside inherits direct from ancestor", extid.Filesystem, "a/b", "a", "", "", true},
		{"filesystem overrides unfiltered env", extid.Filesystem, "a/b/c", "a", "", "env", true},
		{"filesystem overrides filtered direct tier", extid.Filesystem, "a/b/override", "a", "", "", false},
		{"direct tag above ancestor does not satisfy direct condition", extid.Filesystem, "a/b", "a/b", "", "", false},
		{"bucket prefix inside inherits direct from ancestor", extid.Bucket, "p/q/", "p/", "", "", true},
		{"existing only key fails different unfiltered key", extid.Filesystem, "a/b/c", "a", "team", "", false},
	} {
		got, ok := inside.Inside(test.kind, test.path, test.ancestor, test.only, ancestorRow, effectiveOf(test.kind, test.path), directAt)
		if got != test.want || ok != test.ok {
			t.Errorf("%s: Inside = (%q, %t), want (%q, %t)", test.name, got, ok, test.want, test.ok)
		}
	}
}

func TestInsideCandidates(t *testing.T) {
	registered := []string{"a", "a/b", "a/b/c", "x"}
	sets := map[string][]string{
		"":     {"a"},
		"env":  {"a", "a/b"},
		"team": {"a"},
	}
	// a/b is inside a for every set (only == ""); a/b/c is inside its nearest
	// ancestor only for the "env" set (only == "env").
	inside := func(path, ancestor string) (string, bool) {
		switch {
		case path == "a/b" && ancestor == "a":
			return "", true
		case path == "a/b/c" && ancestor == "a/b":
			return "env", true
		case path == "a/b/c" && ancestor == "a":
			return "env", true
		default:
			return "", false
		}
	}
	got := InsideCandidates(extid.Filesystem, registered, sets, inside)
	want := map[string][]string{
		"a/b":   {"", "team"},
		"a/b/c": {"env"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("InsideCandidates = %#v, want %#v", got, want)
	}
}

func TestPathFilterNeedsOwnMetadata(t *testing.T) {
	for _, test := range []struct {
		name   string
		filter PathFilter
		want   bool
	}{
		{"empty", PathFilter{}, false},
		{"direct user tag", PathFilter{DirectTags: map[string][]string{"team": {"a"}}}, true},
		{"direct reserved tag", PathFilter{DirectTags: map[string][]string{ReservedKeyPrefix + "source": {"x"}}}, false},
		{"direct mixed tags", PathFilter{DirectTags: map[string][]string{ReservedKeyPrefix + "source": {"x"}, "team": {"a"}}}, true},
		{"attribute conjunct user key", PathFilter{Condition: stubPathCondition{conjuncts: []AttributeTerm{{Key: "runs"}}}}, true},
		{"negated attribute conjunct user key", PathFilter{Condition: stubPathCondition{conjuncts: []AttributeTerm{{Key: "runs", Negated: true}}}}, false},
		{"attribute conjunct reserved key", PathFilter{Condition: stubPathCondition{conjuncts: []AttributeTerm{{Key: ReservedKeyPrefix + "inventory_id"}}}}, false},
		{"condition without attribute conjuncts", PathFilter{Condition: stubPathCondition{}}, false},
	} {
		if got := test.filter.NeedsOwnMetadata(); got != test.want {
			t.Errorf("%s: NeedsOwnMetadata() = %t, want %t", test.name, got, test.want)
		}
	}
}
