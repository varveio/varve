// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIdentityInRowAndRemainder(t *testing.T) {
	// Two run names are selected and README is outside. A linked README
	// leaves two distinct files in the scope, an independent README three.
	for _, shared := range []bool{true, false} {
		total := int64(3)
		if shared {
			total = 2
		}
		state := lane(0)
		state.loose.m = Measure{Count: 1, Size: 10}
		matched := Measure{Count: 2, Size: 20}
		r := Summary{Top: []Row{{Measure: matched}}, Total: Measure{Count: total, Size: 10 * total}}
		finishSummary(&r, state, matched, nil)
		if r.SharedIdentities != shared || r.Matched.Count != 2 || r.Outside.Measure.Count != 1 {
			t.Fatalf("shared %v, matched %d, remainder %d", r.SharedIdentities, r.Matched.Count, r.Outside.Measure.Count)
		}

		wire, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(wire), `"shared_file_identities"`) != shared {
			t.Fatalf("unexpected overlap in the answer: %s", wire)
		}
	}
}
