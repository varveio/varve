// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"slices"
	"strings"
	"testing"
)

// coreOf is the names of the rules of groups that are of the core: those
// every store runs, whatever it declares. A lack skips none of them, and of
// some only a part that leftOut names. Run fails when one does not run,
// unless go test's flags left it out or it does not apply to this platform.
func coreOf(groups []group) []string {
	var names []string
	for _, group := range groups {
		for _, rule := range group.rules {
			if rule.core {
				names = append(names, group.name+"/"+rule.name)
			}
		}
	}
	return names
}

// leftOut are the parts of core rules a lack leaves out.
var leftOut = []string{
	"Filesystems/ReadsAgree/Locators",
	"Filesystems/Order/Locators",
	"Metadata/TagPages/ListTagKeyPage/LeaveOutOwn",
	"Metadata/TagPages/ListTagValuePage/LeaveOutOwn",
	"Queries/Groups/Filtered",
	"Queries/Groups/UnfilteredCondition",
	"Queries/Groups/UnfilteredTagsAndCondition",
}

// skipsCore reports whether skipping name, a rule, a part of one or a group
// of them, would skip anything of the core.
func (s *suite) skipsCore(name string) bool {
	if slices.Contains(leftOut, name) {
		return false
	}
	return slices.ContainsFunc(s.core, func(rule string) bool {
		return within(name, rule) || within(rule, name)
	})
}

// within reports whether name is parent or a subtest under it.
func within(name, parent string) bool {
	return name == parent || strings.HasPrefix(name, parent+"/")
}

// wantCore fails t for each rule of the core that did not run, unless it is
// excused.
func (s *suite) wantCore(t *testing.T) {
	t.Helper()
	for _, rule := range s.core {
		excused := slices.ContainsFunc(s.excused, func(name string) bool { return within(rule, name) })
		if !slices.Contains(s.ran, rule) && !excused {
			t.Errorf("the run is below the suite's core: %s did not run", rule)
		}
	}
}
