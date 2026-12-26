// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"slices"
	"testing"
)

// CoreSize is the number of rules in the core.
var CoreSize = len(coreOf(rules))

// The changes RunChanged makes to the suite's rules.
const (
	// SkipCoreRule makes Machines/ReadsOfNone need NoQueryByPath.
	SkipCoreRule = "SkipCoreRule"
	// SkipCorePart makes a part of Machines/ReadsOfNone need it.
	SkipCorePart = "SkipCorePart"
	// SilentCoreRule makes Machines/ReadsOfNone skip itself, naming no lack.
	SilentCoreRule = "SilentCoreRule"
	// UnlistedNonCoreRule registers a rule outside the core that is not in skippableWhole.
	UnlistedNonCoreRule = "UnlistedNonCoreRule"
)

// RunChanged is Run with one change to the rules of Machines, which a
// change of the suite could make by mistake.
func RunChanged(t *testing.T, change string, open Open, lacks ...Lack) Result {
	t.Helper()
	readsOfNoneCore := core
	if change == UnlistedNonCoreRule {
		readsOfNoneCore = skippable
	}
	machines := []rule{
		{"ReadsOfNone", func(t *testing.T, s *suite) {
			if change == SkipCoreRule {
				s.needs(t, NoQueryByPath)
			}
			if change == SilentCoreRule {
				t.Skip()
			}
			s.skipPart(t, "Part", NoQueryByPath)
		}, readsOfNoneCore},
		{"OwnMachineCreated", testOwnMachineCreated, skippable},
		{"ReadsAgree", testMachineReadsAgree, core},
		{"Update", testMachineUpdate, core},
	}
	changed := slices.Clone(rules)
	changed[0].rules = machines
	return runRules(t, changed, open, lacks)
}
