// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestPublishedPredicate(t *testing.T) {
	var input []Example
	for _, name := range []string{"10000/10000/x", "10001/10001/x", "2024-01-01/2024-01-01/x", "2024-01-02/2024-01-02/x", "10000/2024-01-01/x", "safe/run-01.csv", "safe/run-02.csv"} {
		input = append(input, Example{Key: name, Size: int64(len(name))})
	}
	s, err := Compute(context.Background(), fromRows(input))
	if err != nil || len(s.Top) != 2 || s.Outside.Measure.Count != 1 || s.AuditBucket(fromRows(input)) != nil {
		t.Fatal(s, err)
	}
	wire, err := json.Marshal(s.Top[0].Rule)
	if err != nil {
		t.Fatal(err)
	}
	var pred Predicate
	if err := json.Unmarshal(wire, &pred); err != nil {
		t.Fatal(err)
	}
	var n, b int64
	for _, x := range input {
		if pred.Matches(x.Key, x.Size) {
			n++
			b += x.Size
		}
	}
	if n != s.Top[0].Measure.Count || b != s.Top[0].Measure.Size {
		t.Fatal(string(wire), n, b)
	}
	s.Top[0].Rule = &pred
	pred.Fixed[0] = "missing"
	if s.AuditBucket(fromRows(input)) == nil {
		t.Fatal("audit ignored the modified published rule")
	}
}

func TestAbstainsWithoutRepetition(t *testing.T) {
	var input []Example
	for i := range 15 {
		input = append(input, Example{Key: fmt.Sprintf("region=EU/%c.csv", 'a'+i), Size: 1})
	}
	s, err := Compute(context.Background(), fromRows(input))
	if err != nil || len(s.Top) != 15 || !s.Abstain {
		t.Fatal(s, err)
	}
	key := "foo-" + strings.Repeat("1", 129) + ".bin"
	s, err = Compute(context.Background(), fromRows([]Example{{Key: key, Size: 1}}))
	if err != nil || len(s.Top) != 0 || !s.Abstain {
		t.Fatal(s, err)
	}
}

func TestLargestOmittedNames(t *testing.T) {
	input := []Example{{Key: "x10", Size: 1}, {Key: strings.Repeat("a", 1025), Size: 10000}, {Key: strings.Repeat("b", 1025), Size: 9999}}
	s, err := Compute(context.Background(), fromRows(input))
	if err != nil || len(s.Largest) != 3 || s.Largest[0].Size != 10000 || s.Largest[1].Size != 9999 || s.Largest[0].Key != "" {
		t.Fatal(s, err)
	}
	b, _ := json.Marshal(s.Largest[0])
	if !strings.Contains(string(b), `"key":null`) || !strings.Contains(string(b), `"name_omitted":true`) {
		t.Fatal(string(b))
	}
}
