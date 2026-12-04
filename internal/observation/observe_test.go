// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"testing"
	"time"
)

func TestObserveManyPassesPathOnlyTargetAndPreservesResultOrder(t *testing.T) {
	now := time.Date(2026, 8, 14, 1, 2, 3, 0, time.UTC)
	paths := []string{"nested/", "nested/child/"}
	source := multiSourceFunc(func(_ context.Context, target Target, gotPaths []string, _ Limits) ([]TargetResult, error) {
		if target.Path != "nested/" {
			t.Fatalf("target = %#v", target)
		}
		if len(gotPaths) != 2 || gotPaths[0] != paths[0] || gotPaths[1] != paths[1] {
			t.Fatalf("paths = %#v", gotPaths)
		}

		return []TargetResult{
			{Path: paths[0], Meaningful: true, Result: validResult(now)},
			{Path: paths[1]},
		}, nil
	})

	results, err := ObserveMany(context.Background(), source, Target{Path: "nested/"}, paths, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Path != paths[0] || results[1].Path != paths[1] || !results[0].Meaningful || results[1].Meaningful {
		t.Fatalf("results = %#v", results)
	}
}

func TestObserveManyRejectsIncompleteAndUnorderedResults(t *testing.T) {
	paths := []string{"", "nested/"}
	for name, results := range map[string][]TargetResult{
		"incomplete": {{Path: ""}},
		"unordered":  {{Path: "nested/"}, {Path: ""}},
	} {
		t.Run(name, func(t *testing.T) {
			source := multiSourceFunc(func(context.Context, Target, []string, Limits) ([]TargetResult, error) {
				return results, nil
			})
			if _, err := ObserveMany(context.Background(), source, Target{}, paths, Limits{}); err == nil {
				t.Fatal("invalid result set accepted")
			}
		})
	}
}

func TestObserveManyRejectsIncompleteProvenance(t *testing.T) {
	for _, missing := range []string{"producer", "version"} {
		t.Run(missing, func(t *testing.T) {
			result := validResult(time.Now())
			if missing == "producer" {
				result.Producer = ""
			} else {
				result.ProducerVersion = ""
			}
			source := multiSourceFunc(func(context.Context, Target, []string, Limits) ([]TargetResult, error) {
				return []TargetResult{{Path: "", Meaningful: true, Result: result}}, nil
			})

			results, err := ObserveMany(context.Background(), source, Target{}, []string{""}, Limits{})
			if err == nil || len(results) != 0 {
				t.Fatalf("missing %s: got %d results and error %v, want no results and an error", missing, len(results), err)
			}
		})
	}
}

// TestObserveManyRejectsNegativeSizesAndCounts refuses a result with a
// negative length or exclusion count before anything writes it.
func TestObserveManyRejectsNegativeSizesAndCounts(t *testing.T) {
	below := int64(-1)
	cases := map[string]func(*Result){
		"stats length": func(result *Result) { result.Stats.SizeBytes = &below },
		"exact length": func(result *Result) {
			result.Kind, result.Stats, result.Exact = KindFile, nil, &Exact{SizeBytes: &below}
		},
		"permission denied": func(result *Result) { result.Exclusions.PermissionDenied = below },
		"nested mount":      func(result *Result) { result.Exclusions.NestedMount = below },
		"symlink":           func(result *Result) { result.Exclusions.Symlink = below },
		"budget":            func(result *Result) { result.Exclusions.Budget = below },
		"io error":          func(result *Result) { result.Exclusions.IOError = below },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			result := validResult(time.Now())
			change(&result)
			source := multiSourceFunc(func(context.Context, Target, []string, Limits) ([]TargetResult, error) {
				return []TargetResult{{Path: "", Meaningful: true, Result: result}}, nil
			})

			results, err := ObserveMany(context.Background(), source, Target{}, []string{""}, Limits{})
			if err == nil || len(results) != 0 {
				t.Fatalf("got %d results and error %v, want no results and an error", len(results), err)
			}
		})
	}
}

func validResult(now time.Time) Result {
	return Result{
		Kind:            KindDirectory,
		Coverage:        CoverageFull,
		Consistency:     ConsistencyBestEffort,
		Stats:           &Stats{},
		StartedAt:       now,
		ObservedAt:      now,
		Producer:        "test",
		ProducerVersion: "1",
	}
}

type multiSourceFunc func(context.Context, Target, []string, Limits) ([]TargetResult, error)

func (source multiSourceFunc) ObserveMany(ctx context.Context, target Target, paths []string, limits Limits) ([]TargetResult, error) {
	return source(ctx, target, paths, limits)
}
