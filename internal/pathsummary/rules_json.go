// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/usage"
)

// RulesFormat is the version of the encoding of Rules. A change to the
// encoding, or to what a count makes of the same rules, takes another.
const RulesFormat = 3

// frozenAlgorithm names the way rules are learned and counted: the
// algorithm_version of a count's answer and of stored rules, which load
// only where it is this one. Another name is due for any change to what a
// count makes of the same stored rules, since rules of the old name would
// load and count otherwise: a change to how the scan reads a name (a UUID
// inside a folder name), to how a rule reads a segment (the id reading of
// file and folder names, tokenReader.fit and folderPart), to claimOrder,
// or to the type or evidence of a field (a field of hex ids).
const frozenAlgorithm = "sample-frozen-10"

// rulesJSON is the encoding of Rules: what a count needs of them, and
// nothing of the sample they were learned from.
type rulesJSON struct {
	Format    int    `json:"format"`
	Algorithm string `json:"algorithm_version"`
	Prefix    string `json:"prefix"`

	// Rows are the rows counted; Baseline, where not null, the rows of
	// file names alone counted beside them.
	Rows     []ruleJSON  `json:"rows"`
	Baseline *[]ruleJSON `json:"baseline"`

	Reasons      []string `json:"cap_reasons"`
	LeafReasons  []string `json:"baseline_cap_reasons"`
	Distinct     int      `json:"distinct"`
	LeafDistinct int      `json:"baseline_distinct"`
	Sampled      int64    `json:"sample_size"`
	Eligible     int64    `json:"eligible_file_count"`
}

// ruleJSON is one row: its predicate and the name of each capture, which
// decides with the predicate whether two rows of one template merge.
type ruleJSON struct {
	Rule     *Predicate `json:"rule"`
	Captures []*string  `json:"captures"`
}

// MarshalJSON encodes the rules in the stable form of RulesFormat, from
// which UnmarshalJSON gives rules that count as these do.
func (r *Rules) MarshalJSON() ([]byte, error) {
	rows := func(models []*model) ([]ruleJSON, error) {
		out := make([]ruleJSON, len(models))
		for i, m := range models {
			if !slices.Equal(m.path, modelPath(m.row.Rule)) ||
				len(m.alternatives) != len(m.row.Rule.Alternatives) {
				return nil, fmt.Errorf("rule %d does not follow from its predicate", i)
			}
			out[i] = ruleJSON{Rule: m.row.Rule, Captures: make([]*string, len(m.guards))}
			for j, g := range m.guards {
				out[i].Captures[j] = g.Name
			}
		}
		return out, nil
	}
	x := rulesJSON{
		Format:       RulesFormat,
		Algorithm:    frozenAlgorithm,
		Prefix:       r.prefix,
		Reasons:      sortedKeys(r.reasons),
		LeafReasons:  sortedKeys(r.leafReasons),
		Distinct:     r.distinct,
		LeafDistinct: r.leafDistinct,
		Sampled:      r.sampled,
		Eligible:     r.eligible,
	}
	var err error
	if x.Rows, err = rows(r.models); err != nil {
		return nil, err
	}
	if r.baseline != nil {
		baseline, err := rows(r.baseline)
		if err != nil {
			return nil, err
		}
		x.Baseline = &baseline
	}
	return json.Marshal(x)
}

// UnmarshalJSON loads rules that MarshalJSON encoded. Loaded rules count
// a listing (Recount) and summarize no sample.
func (r *Rules) UnmarshalJSON(data []byte) error {
	var x rulesJSON
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	if x.Format != RulesFormat || x.Algorithm != frozenAlgorithm {
		return fmt.Errorf("rules of format %d and algorithm %q, not %d and %s", x.Format, x.Algorithm, RulesFormat, frozenAlgorithm)
	}
	if x.Prefix != "" && !strings.HasSuffix(x.Prefix, "/") {
		return fmt.Errorf("scope %q is not a folder", x.Prefix)
	}
	models := func(rows []ruleJSON) ([]*model, error) {
		out := make([]*model, len(rows))
		for i, row := range rows {
			p := row.Rule
			if p == nil || len(p.Fixed) != len(row.Captures) || !p.wellFormed() {
				return nil, fmt.Errorf("rule %d is malformed", i)
			}
			m := &model{path: modelPath(p), alternatives: slices.Clone(p.Alternatives), folder: p.Folder, guards: make([]Evidence, len(row.Captures))}
			for j, name := range row.Captures {
				m.guards[j].Name = name
			}
			m.row.Rule = p
			out[i] = m
		}
		return out, nil
	}
	loaded := Rules{
		prefix:       x.Prefix,
		reasons:      setOf(x.Reasons),
		leafReasons:  setOf(x.LeafReasons),
		distinct:     x.Distinct,
		leafDistinct: x.LeafDistinct,
		sampled:      x.Sampled,
		eligible:     x.Eligible,
	}
	var err error
	if loaded.models, err = models(x.Rows); err != nil {
		return err
	}
	if x.Baseline != nil {
		if loaded.baseline, err = models(*x.Baseline); err != nil {
			return err
		}
	}
	if err := loaded.wellFormed(); err != nil {
		return err
	}
	*r = loaded
	return nil
}

// wellFormed reports how loaded rules break the layout that learn gives
// them, or nil: at most FrozenRouteLimit rows and baseline rows, the rows
// of repeated folders first, where the count looks for them, none of them
// in the baseline, a baseline of rows wherever they stand beside rows of
// file names, and none where there are no repeated-folder rows, whose
// answer would otherwise fall back to it. (Where a sample leaves no row of
// file names, learn keeps no baseline.)
func (r *Rules) wellFormed() error {
	folders := 0
	for folders < len(r.models) && r.models[folders].folder != nil {
		folders++
	}
	switch {
	case len(r.models) > FrozenRouteLimit || len(r.baseline) > FrozenRouteLimit:
		return errors.New("rules hold more rows than a count keeps")
	case slices.ContainsFunc(r.models[folders:], func(m *model) bool { return m.folder != nil }):
		return errors.New("rules hold a repeated-folder row after a row of file names")
	case slices.ContainsFunc(r.baseline, func(m *model) bool { return m.folder != nil }):
		return errors.New("rules hold a repeated-folder row in their baseline")
	case folders > 0 && folders < len(r.models) && len(r.baseline) == 0:
		return errors.New("rules with repeated-folder rows hold no baseline")
	case folders == 0 && r.baseline != nil:
		return errors.New("rules with no repeated-folder row hold a baseline")
	}
	return nil
}

// Equal reports whether r and other count alike: the same scope and the
// same rows, whatever samples they were learned from.
func (r *Rules) Equal(other *Rules) bool {
	if r.prefix != other.prefix || (r.baseline == nil) != (other.baseline == nil) {
		return false
	}
	rows := func(models []*model) string {
		encoded := make([]ruleJSON, len(models))
		for i, m := range models {
			encoded[i] = ruleJSON{Rule: m.row.Rule, Captures: make([]*string, len(m.guards))}
			for j, g := range m.guards {
				encoded[i].Captures[j] = g.Name
			}
		}
		data, _ := json.Marshal(encoded)
		return string(data)
	}
	return rows(r.models) == rows(other.models) && rows(r.baseline) == rows(other.baseline)
}

// modelPath is the path of a row's predicate: its segments, or a repeated
// folder's own.
func modelPath(p *Predicate) []SegmentRule {
	if p.Folder != nil {
		return p.Folder.path()
	}
	return p.Segments
}

func sortedKeys(set map[string]bool) []string {
	return append([]string{}, slices.Sorted(maps.Keys(set))...)
}

func setOf(list []string) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, s := range list {
		set[s] = true
	}
	return set
}

// Recount counts every file of a Bucket's listing that scan replays, in
// key order, against the rules: the exact count, as Compute's second pass
// makes it. Scan gives whole keys, each in the rules' scope, and sizes
// nonnegative or UnknownLength: at most files of them, a bound such as the
// files of the whole listing (Rules.Count). Rules learned here or loaded
// count alike.
func (r *Rules) Recount(ctx context.Context, scan Scan, files int64) (Summary, error) {
	if scan == nil {
		return Summary{}, errors.New("missing inventory scan")
	}
	return r.recount(ctx, func(tally *usage.Tally, emit func(string, int64, int64) error) error {
		return scan(func(key string, size int64) error {
			key, ok := strings.CutPrefix(key, r.prefix)
			if !ok {
				return fmt.Errorf("key %q is outside the scope %q", key, r.prefix)
			}
			if tally != nil {
				if err := tally.AddObject([]byte(key), size); err != nil {
					return err
				}
			}
			return emit(key, size, 0)
		})
	}, false, nil, uint64(max(files, 0)))
}
