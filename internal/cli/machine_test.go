// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

func TestParseOperand(t *testing.T) {
	cases := []struct {
		kind operandKind
		word string
		want string
		ok   bool
	}{
		{operandStorage, "work", "work", true},
		{operandStorage, "work:", "work", true},
		{operandMachine, "mch_d6jc2rofctc5g3p2m7f0", "mch_d6jc2rofctc5g3p2m7f0", true},
		{operandStorage, "work:atlas", "", false},
		{operandStorage, "a/b", "", false},
		{operandStorage, ":", "", false},
		{operandCloudAccount, "lab-aws", "lab-aws", true},
		{operandCloudAccount, "lab-aws:", "", false},
	}

	for _, c := range cases {
		got, err := parseOperand(thisHost(), c.kind, c.word)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("parseOperand(%s, %q) = %q, %v; want %q, ok %v", c.kind, c.word, got, err, c.want, c.ok)
		}
	}
}
