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

// skippableWhole are the whole rules outside the core that a lack may skip.
var skippableWhole = []string{
	"Machines/OwnMachineCreated",
	"Metadata/Machine",
	"Queries/Path",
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

// checkCore fails t unless the suite's core is closed: every non-core rule
// in groups must be listed in skippableWhole, every name in skippableWhole
// must be registered as a non-core rule, and every name in leftOut must be a
// proper subtest of a core rule in groups.
func (s *suite) checkCore(t *testing.T, groups []group) {
	t.Helper()
	nonCore := make(map[string]bool, len(skippableWhole))
	seen := make(map[string]bool)
	for _, group := range groups {
		for _, rule := range group.rules {
			name := group.name + "/" + rule.name
			if seen[name] {
				t.Fatalf("%s is registered more than once in the suite", name)
			}
			seen[name] = true
			if !rule.core {
				if !slices.Contains(skippableWhole, name) {
					t.Fatalf("%s is outside the suite's core, which only the known skippable rules may be", name)
				}
				nonCore[name] = true
			}
		}
	}
	for _, name := range skippableWhole {
		if !nonCore[name] {
			t.Fatalf("%s is listed as skippable outside the core but is not registered as a skippable rule", name)
		}
	}
	for _, part := range leftOut {
		if !slices.ContainsFunc(s.core, func(rule string) bool {
			return part != rule && within(part, rule)
		}) {
			t.Fatalf("%s is listed in leftOut but is not a subtest of a core rule", part)
		}
	}
}

// skipsCore reports whether skipping name is disallowed: only the whole
// skippable rules (skippableWhole) and the named parts of core rules
// (leftOut) may be skipped for a lack. Any core rule, other subtest, group,
// or unknown name is rejected.
func (s *suite) skipsCore(name string) bool {
	if slices.Contains(leftOut, name) {
		return !slices.ContainsFunc(s.core, func(rule string) bool {
			return name != rule && within(name, rule)
		})
	}
	if slices.Contains(skippableWhole, name) {
		return slices.Contains(s.core, name)
	}
	return true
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
