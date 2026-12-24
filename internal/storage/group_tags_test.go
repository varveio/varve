// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "testing"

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
