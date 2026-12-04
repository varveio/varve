// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package acceptance

import "github.com/rogpeppe/go-internal/testscript"

// allocatedSize writes the allocated bytes of a fixture path to stdout.
func allocatedSize(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: allocated PATH")
	}
	if err := measureAllocation(ts, args[0]); err != nil {
		ts.Fatalf("allocated %q: %v", args[0], err)
	}
}
