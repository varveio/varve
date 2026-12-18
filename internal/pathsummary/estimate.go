// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/usage"
)

// Estimate says what a summary estimated from a sample rests on
// (Rules.Summarize). A row's share of the scope's files is its heavy
// files and discovery hits, counted, plus the share of the remaining
// eligible files measured on held-out names. The scope's totals and largest
// files are counted; no byte share is estimated.
type Estimate struct {
	// Eligible counts the scope's files whose names, as fed, take part.
	Eligible int64 `json:"eligible_file_count"`

	// Heavy counts the largest of them, each counted in its row.
	Heavy int64 `json:"largest_file_count"`

	// Uniform counts nonheavy sampled names, including the held-out names.
	Uniform int64 `json:"uniform_sample_size"`

	// Covered is the estimated share of the scope's files in the rows
	// shown, at most 1.
	Covered float64 `json:"covered_file_share"`
}

// Summarize summarizes the scope of r from s, the Sampler r was learned
// from and unchanged since, without reading a listing.
//
// Where s holds every file fed to it, the summary counts them against r:
// it is what Compute gives for the scope when its files are read in key
// order, and Inference.Estimate is nil.
//
// Otherwise the summary is an estimate of the files in rows of file names
// alone: Inference.Method is sample_estimate, Inference.Estimate says what
// it rests on and Version names the estimate. A sample cannot prove which
// files a repeated folder holds, so an estimate has no repeated-folder
// row. It sets Scope, Version, Inference, Total and Largest, which are
// counted; Distinct; Top, each row with its rule, template, group, real
// examples, its fields' position, name and type, and Row.Share, its
// estimated share of the scope's files; and Loose.Unnamed, counted as fed.
// Whether the rows describe the scope is not decided: it weighs bytes,
// which an estimate does not, and files alone can mislead, as a layout of
// small logs holding most files and few bytes would. Abstain is false and
// says nothing. A capture is a literal of the template only where the rule
// fixes it, and rows are grouped on what they show. Every other field is
// zero and is not a figure.
func (r *Rules) Summarize(ctx context.Context, s *Sampler) (Summary, error) {
	switch {
	case r.sampler == 0:
		return Summary{}, errors.New("the rules were not learned from a sample")
	case s.id != r.sampler || s.version != r.version:
		return Summary{}, errors.New("the sample is not the one the rules were learned from, as it was then")
	}
	if s.complete() {
		files, err := r.relative(slices.Concat(s.uniform, s.rest))
		if err != nil {
			return Summary{}, err
		}
		return r.recount(ctx, replay(files, true), false, nil, uint64(r.eligible))
	}
	return r.estimate(ctx, s)
}

// relative returns items with their keys relative to the rules' scope, in
// key order; a key outside the scope is an error.
func (r *Rules) relative(items []sampleItem) ([]sampleItem, error) {
	out := make([]sampleItem, len(items))
	for i, it := range items {
		key, ok := strings.CutPrefix(it.x.Key, r.prefix)
		if !ok {
			return nil, fmt.Errorf("sampled key %q is outside the scope %q", it.x.Key, r.prefix)
		}
		it.x.Key = key
		out[i] = it
	}
	slices.SortFunc(out, func(a, b sampleItem) int { return strings.Compare(a.x.Key, b.x.Key) })
	return out, nil
}

// replay is a scan of a Bucket's files in memory; tallied, it counts them
// in the usage tally it is given.
func replay(items []sampleItem, tallied bool) FilesystemScan {
	return func(tally *usage.Tally, emit func(string, int64, int64) error) error {
		for _, it := range items {
			if tallied && tally != nil {
				if err := tally.AddObject([]byte(it.x.Key), it.x.Size); err != nil {
					return err
				}
			}
			if err := emit(it.x.Key, it.x.Size, 0); err != nil {
				return err
			}
		}
		return nil
	}
}

// split partitions the uniform sample by hash priority, so lane order and
// merges cannot change either set. Heavy files already count in full.
// When every eligible name is present there is no population to estimate.
func (s *Sampler) split() (training, test []sampleItem) {
	heavy := make(map[string]bool, len(s.heavy))
	for _, it := range s.heavy {
		heavy[it.x.Key] = true
	}
	names := make([]sampleItem, 0, len(s.uniform))
	for _, it := range s.uniform {
		if !heavy[it.x.Key] {
			names = append(names, it)
		}
	}
	if s.eligible.Count <= int64(len(s.uniform)) {
		return names, nil
	}
	slices.SortFunc(names, func(a, b sampleItem) int { return cmpBy(sampleLess, a, b) })
	n := len(names) / 2
	return names[:n:n], names[n:]
}

// strata counts discovery names (including the largest files) once.
// Conditional on those names the held-out set is a uniform sample of
// the remaining population. Only its hits can stand for unseen files.
type strata struct {
	training, test []sampleItem
	weight         float64
}

func (r *Rules) strata(s *Sampler) (strata, error) {
	training, test := s.split()
	var group strata
	var err error
	group.training, err = r.relative(slices.Concat(s.heavy, training))
	if err != nil {
		return strata{}, err
	}
	if len(test) > 0 {
		group.test, err = r.relative(test)
		group.weight = float64(s.eligible.Count-int64(len(group.training))) / float64(len(test))
	}
	return group, err
}

func (r *Rules) measure(ctx context.Context, group strata, models []*model, bound uint64) (*laneState, error) {
	state, err := r.count(ctx, replay(group.training, false), nil, models, nil, nil, bound)
	if err != nil {
		return nil, err
	}
	scores, err := r.count(ctx, replay(group.test, false), nil, models, nil, nil, bound)
	if err != nil {
		return nil, err
	}
	for i := range state.models {
		t, score := &state.models[i], &scores.models[i]
		t.files = float64(t.m.Count) + float64(score.m.Count)*group.weight
		if score.m.Count > 0 {
			for j, f := range t.fields {
				kind := widen(f.Type, score.fields[j].Type)
				t.fields[j].typeConflict = score.stats[j].fieldType(kind) != f.Type
			}
		}
	}
	return state, nil
}

// Coverage estimates, from a sample s of the rules' scope that s does not
// hold whole, the share of the scope's files that the rows hold, repeated
// folders included, as an estimate's shares are made, with the names
// sampled from the files that are not heavy. Rules learned from another
// sample, such as those an earlier build stored, are measured on the same
// basis as those learned from s, so that the two compare.
func (r *Rules) Coverage(ctx context.Context, s *Sampler) (share float64, uniform int, err error) {
	group, err := r.strata(s.forPrefix(r.prefix))
	if err != nil {
		return 0, 0, err
	}
	models, _ := r.fresh()
	state, err := r.measure(ctx, group, models, uint64(s.files.Count))
	if err != nil {
		return 0, 0, err
	}
	var files float64
	for i := range state.models {
		files += state.models[i].files
	}
	if s.files.Count == 0 {
		return 0, len(group.test), nil
	}
	return min(files/float64(s.files.Count), 1), len(group.test), nil
}

// estimate selects rows from the discovery names alone. Their estimated
// shares travel with the rows through merges but never decide which win.
func (r *Rules) estimate(ctx context.Context, s *Sampler) (Summary, error) {
	s = s.forPrefix(r.prefix)
	group, err := r.strata(s)
	if err != nil {
		return Summary{}, err
	}
	models, reasons, distinct := r.leaves()
	state, err := r.measure(ctx, group, models, uint64(r.eligible))
	if err != nil {
		return Summary{}, err
	}
	heavy, err := r.relative(s.heavy)
	if err != nil {
		return Summary{}, err
	}
	heavyState, err := r.count(ctx, replay(heavy, false), nil, models, nil, nil, uint64(r.eligible))
	if err != nil {
		return Summary{}, err
	}
	expansion := float64(s.eligible.Count-int64(len(heavy))) / float64(max(1, len(group.training)-len(heavy)))
	for why := range s.reasons {
		state.reasons[why] = true
	}
	for i := range state.models {
		t := &state.models[i]
		if t.m.Count == 0 {
			continue
		}
		// A row holds at least the files sampled in it. Its measure has
		// whole files and no bytes, so that no choice weighs bytes.
		// Keep a lone discovery hit at one: expanding it could fold a
		// singleton into a suffix group, admitting too many groups.
		n := t.m.Count
		if n > 1 {
			h := heavyState.models[i].m.Count
			rank := float64(h) + float64(n-h)*expansion
			n = max(int64(math.Round(rank)), n)
		}
		t.m = Measure{Count: n, Unsized: n}
		// A sample cannot show that a capture the rule leaves free is the
		// same in every file, nor its values.
		fixed := models[i].row.Rule.Fixed
		for j, f := range t.fields {
			if j >= len(fixed) || fixed[j] == "" {
				t.fields[j] = Evidence{Type: t.stats[j].fieldType(f.Type), Name: f.Name, Multiple: true, typeConflict: f.typeConflict}
			}
		}
		t.members, t.stats, t.equal = nil, nil, nil
	}

	frame := r.frame(false)
	frame.Version = estimateVersion
	frame.Inference.Method = "sample_estimate"
	frame.Total = s.files
	summary, err := finish(frame, nil, state, models, reasons, distinct)
	if err != nil {
		return Summary{}, err
	}

	share := func(files float64) float64 {
		if summary.Total.Count == 0 {
			return 0
		}
		return min(files/float64(summary.Total.Count), 1)
	}
	regroupEstimate(summary.Top)
	for _, rows := range [][]Row{summary.Top, summary.Omitted} {
		for i := range rows {
			row := &rows[i]
			row.Share = new(share(row.estimated))
			row.Measure, row.instance = Measure{}, 0
		}
	}
	var covered float64
	for _, row := range summary.Top {
		covered += row.estimated
	}
	summary.Inference.Estimate = &Estimate{
		Eligible: s.eligible.Count,
		Heavy:    int64(len(s.heavy)),
		Uniform:  int64(len(group.training) - len(heavy) + len(group.test)),
		Covered:  share(covered),
	}
	if summary.Largest, err = r.largest(s); err != nil {
		return Summary{}, err
	}
	summary.EntriesRead = 0
	summary.Covered, summary.Matched = Shares{}, Measure{}
	summary.Loose = LooseSummary{Unnamed: s.unnamed}
	summary.Folders, summary.FoldersCapped, summary.FolderLayouts, summary.UncoveredBranches = nil, false, nil, nil
	summary.Descriptors, summary.DescriptorFiles = Measure{}, nil
	summary.SharedIdentities = false
	summary.Abstain = false
	return summary, nil
}

// regroupEstimate lets measurement correct what the winning rows show
// without choosing any rows. A lone discovery hit can turn out to repeat,
// which costs at most its own singleton slot. Widen a disputed field for
// the whole suffix group so the correction cannot split it.
func regroupEstimate(rows []Row) {
	var mixed [TemplateMaxRows + 1][TemplateMaxFields]bool
	changed := false
	for i := range rows {
		row := &rows[i]
		if row.Measure.Count == 1 && row.estimated > 1 {
			row.Measure.Count = int64(math.Round(row.estimated))
			changed = true
		}
		for j, f := range row.Fields {
			if f.typeConflict {
				mixed[row.Group][j] = true
				changed = true
			}
		}
	}
	if !changed {
		return
	}
	for _, row := range rows {
		for j := range row.Fields {
			if mixed[row.Group][j] {
				row.Fields[j].Type = "VAR"
				row.Fields[j].typeConflict = false
			}
		}
	}
	numberGroups(rows)
}

// largest returns the Sampler's largest files with keys relative to the
// scope, as a summary shows them: a key that is empty there, or longer
// than an eligible one, without its name. Among files of one size the
// estimate may show others than a count would where some have no name.
func (r *Rules) largest(s *Sampler) ([]Example, error) {
	out := []Example{}
	for _, x := range s.largest {
		if x.Key != "" {
			key, ok := strings.CutPrefix(x.Key, r.prefix)
			if !ok {
				return nil, fmt.Errorf("sampled key %q is outside the scope %q", x.Key, r.prefix)
			}
			x.Key = key
			if key == "" || len(key) > TemplateKeyBytes {
				x.Key, x.omitted = "", digest(key)
			}
		}
		out = append(out, x)
	}
	slices.SortFunc(out, bySize)
	return out, nil
}

// MarshalJSON encodes a summary. An estimate (Inference.Estimate) gives
// only what it sets, so that no zero stands for a figure.
func (s Summary) MarshalJSON() ([]byte, error) {
	type summary Summary
	if s.Inference.Estimate == nil {
		return json.Marshal(summary(s))
	}
	type field struct {
		Position int     `json:"position"`
		Name     *string `json:"name"`
		Type     string  `json:"type"`
	}
	type row struct {
		Rule     *Predicate `json:"rule,omitempty"`
		Template string     `json:"template"`
		Share    *float64   `json:"estimated_file_share"`
		Group    int        `json:"group"`
		Fields   []field    `json:"fields"`
		Examples []string   `json:"examples"`
	}
	rows := make([]row, len(s.Top))
	for i, r := range s.Top {
		rows[i] = row{Rule: r.Rule, Template: r.Template, Share: r.Share, Group: r.Group, Fields: make([]field, len(r.Fields)), Examples: r.Examples}
		for j, f := range r.Fields {
			rows[i].Fields[j] = field{f.Position, f.Name, f.Type}
		}
	}
	return json.Marshal(struct {
		Scope     string    `json:"scope_mode"`
		Version   string    `json:"algorithm_version"`
		Inference Inference `json:"inference"`
		Total     Measure   `json:"descriptive_totals"`
		Distinct  int       `json:"distinct"`
		Top       []row     `json:"top"`
		Largest   []Example `json:"largest_files"`
	}{s.Scope, s.Version, s.Inference, s.Total, s.Distinct, rows, s.Largest})
}
