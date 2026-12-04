// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"errors"
)

// ObserveMany validates one multi-target source result set. It intentionally
// does not synthesize a fallback by repeatedly walking the source: callers that
// require shared-window aggregates must provide a MultiSource.
func ObserveMany(ctx context.Context, source MultiSource, target Target, paths []string, limits Limits) ([]TargetResult, error) {
	if ctx == nil {
		return nil, errors.New("reconcile: nil context")
	}
	if source == nil {
		return nil, errors.New("reconcile: nil multi-source")
	}
	if limits.MaxEntries < 0 || limits.MaxDuration < 0 {
		return nil, errors.New("reconcile: limits must not be negative")
	}

	results, err := source.ObserveMany(ctx, target, paths, limits)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(results) != len(paths) {
		return nil, errors.New("reconcile: source returned incomplete target results")
	}
	for index, result := range results {
		if result.Path != paths[index] {
			return nil, errors.New("reconcile: source returned unordered target results")
		}
		if result.Meaningful {
			if err := validateResult(result.Result); err != nil {
				return nil, err
			}
		}
	}

	return results, nil
}

func validateResult(result Result) error {
	if !validKind(result.Kind) {
		return errors.New("reconcile: source returned invalid kind")
	}
	if result.Coverage != CoverageFull && result.Coverage != CoverageTruncated {
		return errors.New("reconcile: source returned invalid coverage")
	}
	if result.StartedAt.IsZero() || result.ObservedAt.IsZero() || result.ObservedAt.Before(result.StartedAt) {
		return errors.New("reconcile: source returned invalid observation window")
	}
	if result.Producer == "" || result.ProducerVersion == "" {
		return errors.New("reconcile: source returned empty provenance")
	}
	if result.Exact != nil && (result.Exact.Bytes < 0 || negative(result.Exact.SizeBytes)) {
		return errors.New("reconcile: source returned invalid exact bytes")
	}
	if result.Stats != nil && (result.Stats.Count < 0 || result.Stats.Bytes < 0 || negative(result.Stats.SizeBytes)) {
		return errors.New("reconcile: source returned incoherent aggregate")
	}
	if exclusions := result.Exclusions; exclusions.PermissionDenied < 0 || exclusions.NestedMount < 0 || exclusions.Symlink < 0 || exclusions.Budget < 0 || exclusions.IOError < 0 {
		return errors.New("reconcile: source returned a negative exclusion count")
	}
	if err := validateFactGroups(result.Kind, result.Exact != nil, result.Stats != nil); err != nil {
		return err
	}
	if result.Kind == KindAbsent && result.Coverage != CoverageFull {
		return errors.New("reconcile: absent observation contains aggregate evidence")
	}

	return nil
}

// negative reports whether an optional size is given and below zero.
func negative(size *int64) bool {
	return size != nil && *size < 0
}

func validateFactGroups(kind Kind, exact, stats bool) error {
	wantExact := kind == KindFile || kind == KindObject || kind == KindObjectAndPrefix
	wantStats := kind == KindDirectory || kind == KindPrefix || kind == KindObjectAndPrefix
	if exact != wantExact || stats != wantStats {
		return errors.New("reconcile: source returned fact groups incompatible with kind")
	}

	return nil
}

func validKind(kind Kind) bool {
	switch kind {
	case KindAbsent, KindFile, KindDirectory, KindSymlink, KindOther, KindObject, KindPrefix, KindObjectAndPrefix:
		return true
	default:
		return false
	}
}
