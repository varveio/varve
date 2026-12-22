// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// TestEffectiveTagValuePage counts the members of a group by their
// effective value of its second key: alpha set on one path and inherited
// by two, beta on two, a member the key does not apply to counted nowhere
// and an unlisted member in no count. Values come in byte order, a page
// holds at most the limit and starts after the cursor's value, and Total
// counts every page.
func TestEffectiveTagValuePage(t *testing.T) {
	member := func(project string, unlisted bool) storage.GroupMember {
		var value *string
		if project != "" {
			value = &project
		}
		team := "core"
		return storage.GroupMember{Values: []*string{&team, value}, Unlisted: unlisted}
	}
	members := []storage.GroupMember{
		member("alpha", false), member("alpha", false), member("alpha", false),
		member("beta", false), member("beta", false),
		member("Zeta", false),
		member("", false),
		member("gamma", true), member("beta", true),
	}
	after := func(value string) *string { return &value }
	for _, test := range []struct {
		name  string
		query storage.TagListQuery
		want  storage.TagValuePage
	}{
		{"Every", storage.TagListQuery{Limit: 10}, storage.TagValuePage{Items: []storage.TagValueCount{{Value: "Zeta", PathCount: 1}, {Value: "alpha", PathCount: 3}, {Value: "beta", PathCount: 2}}, Total: 3}},
		{"FirstPage", storage.TagListQuery{Limit: 2}, storage.TagValuePage{Items: []storage.TagValueCount{{Value: "Zeta", PathCount: 1}, {Value: "alpha", PathCount: 3}}, Total: 3, HasMore: true}},
		{"AfterAValue", storage.TagListQuery{Limit: 2, After: after("alpha")}, storage.TagValuePage{Items: []storage.TagValueCount{{Value: "beta", PathCount: 2}}, Total: 3}},
		{"AfterNoValue", storage.TagListQuery{Limit: 1, After: after("b")}, storage.TagValuePage{Items: []storage.TagValueCount{{Value: "beta", PathCount: 2}}, Total: 3}},
		{"PastTheLast", storage.TagListQuery{Limit: 2, After: after("zzz")}, storage.TagValuePage{Items: []storage.TagValueCount{}, Total: 3}},
	} {
		if got := storage.EffectiveTagValuePage(members, 1, test.query); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: page = %+v, want %+v", test.name, got, test.want)
		}
	}
}
