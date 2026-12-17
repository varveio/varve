// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// awkwardScope is a folder below the root whose files are judged
// differently as whole keys and relative to it: its own key with bytes, a
// marker, files directly in it, keys too long or too deep as whole keys
// but not below it, a literal, and largest files of one size, one of them
// with a name too long to show.
func awkwardScope() (string, []file) {
	scope := strings.Repeat("deep/", 10) + strings.Repeat("q", 400) + "/"
	files := []file{
		{scope, 10},
		{scope + "README.md", 7},
		{scope + "notes.txt", 3},
		{scope + "a{b}.txt", 5},
		{scope + "runs/", 0},
		{scope + strings.Repeat("r", 1100) + ".bin", 900},
		{scope + strings.Repeat("s/", 25) + "x.bin", 2},
	}
	for i := range 4 {
		files = append(files, file{fmt.Sprintf("%sbig/%c.bin", scope, 'a'+i), 900})
	}
	for i := range 40 {
		files = append(files, file{fmt.Sprintf("%sruns/run-%02d/part-%d.csv", scope, i, i%3), int64(100 + i)})
	}
	files = append(files, file{"elsewhere/x.bin", 1})
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.key, b.key) })
	return scope, files
}

// A scope below the root that its Sampler holds whole summarizes as
// Compute does, whichever of its keys are eligible only relative to it.
func TestExactScopeBelowRoot(t *testing.T) {
	scope, files := awkwardScope()
	s := NewSampler(InferenceSampleK)
	for _, f := range files {
		if strings.HasPrefix(f.key, scope) {
			if err := s.Add(f.key, f.size); err != nil {
				t.Fatal(err)
			}
		}
	}
	rules, err := Learn(context.Background(), s, scope)
	if err != nil {
		t.Fatal(err)
	}
	got, err := rules.Summarize(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Compute(context.Background(), scopeScan(files, scope))
	if err != nil {
		t.Fatal(err)
	}
	if got.Inference.Estimate != nil || encode(t, got) != encode(t, want) {
		t.Fatalf("differs from Compute:\n%s\n%s", encode(t, got), encode(t, want))
	}
}

// Learn takes only a folder or the root, and Summarize only the Sampler
// the rules were learned from, unchanged since.
func TestRulesBelongToTheirSample(t *testing.T) {
	ctx := context.Background()
	s := NewSampler(64)
	other := NewSampler(64)
	for i := range 10 {
		if err := s.Add(fmt.Sprintf("a/%d.bin", i), 10); err != nil {
			t.Fatal(err)
		}
		if err := other.Add(fmt.Sprintf("b/%d.bin", i), 10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Learn(ctx, s, "a"); err == nil {
		t.Fatal("a scope that is no folder was taken")
	}
	if _, err := Learn(ctx, s, "b/"); err == nil {
		t.Fatal("a sample outside the scope was taken")
	}
	rules, err := Learn(ctx, s, "a/")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Summarize(ctx, other); err == nil {
		t.Fatal("another sample of the same size was taken")
	}
	if err := s.Add("a/10.bin", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := rules.Summarize(ctx, s); err == nil {
		t.Fatal("a sample changed since learning was taken")
	}
}
