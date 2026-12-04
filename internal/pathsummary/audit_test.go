// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"fmt"
	"strings"
	"sync"
)

type measuredScan func(func(int, string, Measure) error) error

func measuresEqual(a, b Measure) bool {
	return !a.bad && !b.bad && a.Count == b.Count && a.Size == b.Size && a.Unsized == b.Unsized && a.Length == b.Length && a.Unlengthed == b.Unlengthed
}

// Recheck each eligible record against every published predicate, including
// singletons and class guards. A record belongs to the first path in claim
// order that matches it, of a shown row or of a hidden rule, which leaves it
// outside. This extra read is diagnostic, outside timing.
func (s Summary) audit(scan measuredScan) error {
	predicates := make([]*Predicate, 0, len(s.Top)+len(s.hidden))
	for _, row := range s.Top {
		predicates = append(predicates, row.Rule)
	}
	predicates = append(predicates, s.hidden...)
	claims := claimOrder(predicates)
	return s.checkAudit(scan, func(k string) (int, error) {
		ps := splitPath(k)
		raw := strings.Split(k, "/")
		for _, c := range claims {
			if _, ok := predicates[c.index].matchPath(c.path, ps, raw); ok {
				if c.index >= len(s.Top) {
					return -1, nil
				}
				return c.index, nil
			}
		}
		return -1, nil
	})
}

func (s Summary) checkAudit(scan measuredScan, match func(string) (int, error)) error {
	totals := make([]Measure, len(s.Top))
	var loose, total Measure
	branches := map[string]*BranchHint{}
	for _, hint := range s.UncoveredBranches {
		branches[hint.Name] = new(BranchHint)
	}
	standalone := s.StandaloneFamily()
	var mu sync.Mutex
	err := scan(func(_ int, k string, m Measure) error {
		found := -1
		size := m.Size
		if m.Partial() {
			size = -1
		}
		if _, ok := eligible(k, size); ok {
			var err error
			found, err = match(k)
			if err != nil {
				return err
			}
		}
		mu.Lock()
		defer mu.Unlock()
		addM(&total, m)
		if len(branches) > 0 {
			if child, _, ok := strings.Cut(k, "/"); ok {
				if b := branches[child]; b != nil {
					addM(&b.Total, m)
					if found >= 0 && (!s.Abstain || found == standalone) {
						addM(&b.Covered, m)
					}
				}
			}
		}
		if found < 0 {
			addM(&loose, m)
		} else {
			addM(&totals[found], m)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, hint := range s.UncoveredBranches {
		b := branches[hint.Name]
		if b.Total.Size-b.Covered.Size != hint.UnexplainedBytes || !measuresEqual(b.Total, hint.Total) || !measuresEqual(b.Covered, hint.Covered) || hint.ByteShare != float64(b.Covered.Size)/float64(b.Total.Size) {
			return fmt.Errorf("audit child coverage differs for %q", hint.Name)
		}
	}
	if !measuresEqual(total, s.Total) {
		return fmt.Errorf("audit source totals differ")
	}
	for i, m := range totals {
		if !measuresEqual(s.Top[i].Measure, m) {
			return fmt.Errorf("audit %q reported %d/%d, rematched %d/%d", s.Top[i].Template, s.Top[i].Measure.Count, s.Top[i].Measure.Size, m.Count, m.Size)
		}
	}
	if !measuresEqual(loose, s.Loose.Measure) {
		return fmt.Errorf("audit loose reported %d/%d, rematched %d/%d", s.Loose.Measure.Count, s.Loose.Measure.Size, loose.Count, loose.Size)
	}
	return nil
}

// AuditBucket replays a bucket listing and checks every published predicate and the complement.
func (s Summary) AuditBucket(scan Scan) error {
	return s.audit(func(y func(int, string, Measure) error) error {
		return scan(func(k string, n int64) error { return y(0, k, Measure{Count: 1, Size: n}) })
	})
}
