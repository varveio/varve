// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import "testing"

// TestSkipsCoreIsClosed checks that skipsCore only permits the closed list of
// whole skippable rules and named parts of core rules, rejecting every core
// rule, unlisted subtest, group, and unknown name. It calls the unexported
// skipsCore directly because Run rejects unlisted rules at registration time
// before needs can pass an arbitrary name to skipsCore.
func TestSkipsCoreIsClosed(t *testing.T) {
	s := &suite{core: coreOf(rules)}

	for _, name := range leftOut {
		if s.skipsCore(name) {
			t.Errorf("skipsCore(%q) = true, want false for listed core part", name)
		}
	}
	for _, name := range skippableWhole {
		if s.skipsCore(name) {
			t.Errorf("skipsCore(%q) = true, want false for listed skippable rule", name)
		}
	}

	for _, name := range []string{
		"",
		"Machines",
		"Machines/ReadsOfNone",
		"Machines/ReadsOfNone/Part",
		"Machines/OwnMachineCreated/Extra",
		"Filesystems/ReadsAgree/Locators/Extra",
		"Filesystems/ReadsAgree/LocatorsExtra",
		"Unknown/Rule",
		"Nonexistent",
	} {
		if !s.skipsCore(name) {
			t.Errorf("skipsCore(%q) = false, want true", name)
		}
	}

	// A leftOut entry without its parent in core, or a skippableWhole entry
	// that is in core, is also rejected.
	emptyCore := &suite{}
	if !emptyCore.skipsCore(leftOut[0]) {
		t.Errorf("skipsCore(%q) with empty core = false, want true", leftOut[0])
	}
	promoted := &suite{core: []string{skippableWhole[0]}}
	if !promoted.skipsCore(skippableWhole[0]) {
		t.Errorf("skipsCore(%q) when promoted to core = false, want true", skippableWhole[0])
	}
}
