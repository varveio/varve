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
)

// Estimate says what a summary estimated from a sample rests on
// (Rules.Summarize). A row's share of the scope's files is its heavy
// files, counted, and its other eligible files, expanded from a uniform
// sample of them to their exact number. The scope's totals and largest
// files are counted; no byte share is estimated.
type Estimate struct {
	// Eligible counts the scope's files whose names, as fed, take part.
	Eligible int64 `json:"eligible_file_count"`

	// Heavy counts the largest of them, each counted in its row.
	Heavy int64 `json:"largest_file_count"`

	// Uniform counts the names sampled from the other eligible files.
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
// estimated share of the scope's files; and Outside.Unnamed, counted as fed.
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
// in a ScopeTally on recount passes.
func replay(items []sampleItem, tallied bool) FilesystemScan {
	return func(recount bool, emit func(string, int64, int64) error) (ScopeFigures, error) {
		var tally ScopeTally
		collect := tallied && recount
		for _, it := range items {
			if collect {
				if err := tally.Add(it.x.Key, it.x.Size); err != nil {
					return ScopeFigures{}, err
				}
			}
			if err := emit(it.x.Key, it.x.Size, 0); err != nil {
				return ScopeFigures{}, err
			}
		}
		if !collect {
			return ScopeFigures{}, nil
		}
		return tally.Figures(), nil
	}
}

// strata splits s's sample into its heavy files and the uniform sample's
// other names, each with keys relative to the rules' scope and in key
// order, and gives the files each name of the second stands for.
func (r *Rules) strata(s *Sampler) (heavy, all []sampleItem, others int, expansion float64, err error) {
	heavyKeys := map[string]bool{}
	for _, it := range s.heavy {
		heavyKeys[it.x.Key] = true
	}
	var rest []sampleItem
	for _, it := range s.uniform {
		if !heavyKeys[it.x.Key] {
			rest = append(rest, it)
		}
	}
	if heavy, err = r.relative(s.heavy); err != nil {
		return nil, nil, 0, 0, err
	}
	if all, err = r.relative(slices.Concat(s.heavy, rest)); err != nil {
		return nil, nil, 0, 0, err
	}
	if len(rest) > 0 {
		expansion = float64(s.eligible.Count-int64(len(s.heavy))) / float64(len(rest))
	}
	return heavy, all, len(rest), expansion, nil
}

// Coverage estimates, from a sample s of the rules' scope that s does not
// hold whole, the share of the scope's files that the rows hold, repeated
// folders included, as an estimate's shares are made, with the names
// sampled from the files that are not heavy. Rules learned from another
// sample, such as those an earlier build stored, are measured on the same
// basis as those learned from s, so that the two compare.
func (r *Rules) Coverage(ctx context.Context, s *Sampler) (share float64, uniform int, err error) {
	heavy, all, others, expansion, err := r.strata(s)
	if err != nil {
		return 0, 0, err
	}
	models, _ := r.fresh()
	state, _, err := r.count(ctx, replay(all, false), false, models, nil, nil, uint64(s.files.Count))
	if err != nil {
		return 0, 0, err
	}
	heavyState, _, err := r.count(ctx, replay(heavy, false), false, models, nil, nil, uint64(s.files.Count))
	if err != nil {
		return 0, 0, err
	}
	var files float64
	for i := range state.models {
		h := heavyState.models[i].m.Count
		files += float64(h) + float64(state.models[i].m.Count-h)*expansion
	}
	if s.files.Count == 0 {
		return 0, others, nil
	}
	return min(files/float64(s.files.Count), 1), others, nil
}

// estimate summarizes a scope that s holds a sample of. The heavy files
// are a stratum counted whole, and the uniform sample's other names a
// uniform sample of the remaining eligible files: each name there stands
// for the stratum's files divided by the names sampled from it.
func (r *Rules) estimate(ctx context.Context, s *Sampler) (Summary, error) {
	heavy, all, others, expansion, err := r.strata(s)
	if err != nil {
		return Summary{}, err
	}

	// Both counts read the same rows, which counting leaves as they are.
	models, reasons, distinct := r.leaves()
	state, _, err := r.count(ctx, replay(all, false), false, models, nil, nil, uint64(r.eligible))
	if err != nil {
		return Summary{}, err
	}
	heavyState, _, err := r.count(ctx, replay(heavy, false), false, models, nil, nil, uint64(r.eligible))
	if err != nil {
		return Summary{}, err
	}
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
		h := heavyState.models[i].m.Count
		t.files = min(float64(h)+float64(t.m.Count-h)*expansion, float64(s.eligible.Count))
		n := max(int64(math.Round(t.files)), t.m.Count)
		t.m = Measure{Count: n, Unsized: n}
		t.members, t.stats, t.equal = nil, nil, nil
		// A sample cannot show that a capture the rule leaves free is the
		// same in every file, nor its values.
		fixed := models[i].row.Rule.Fixed
		for j, f := range t.fields {
			if j >= len(fixed) || fixed[j] == "" {
				t.fields[j] = Evidence{Type: f.Type, Name: f.Name, Multiple: true}
			}
		}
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
	var covered float64
	for _, rows := range [][]Row{summary.Top, summary.Omitted} {
		for i := range rows {
			row := &rows[i]
			row.Share = new(share(row.estimated))
			row.Measure, row.instance = Measure{}, 0
		}
	}
	for _, row := range summary.Top {
		covered += row.estimated
	}
	summary.Inference.Estimate = &Estimate{
		Eligible: s.eligible.Count,
		Heavy:    int64(len(s.heavy)),
		Uniform:  int64(others),
		Covered:  share(covered),
	}
	if summary.Largest, err = r.largest(s); err != nil {
		return Summary{}, err
	}
	summary.EntriesRead = 0
	summary.Covered, summary.Matched = Shares{}, Measure{}
	summary.Outside = OutsideSummary{Unnamed: s.unnamed}
	summary.Folders, summary.FoldersCapped, summary.FolderLayouts, summary.UncoveredBranches = nil, false, nil, nil
	summary.Descriptors, summary.DescriptorFiles = Measure{}, nil
	summary.SharedIdentities = false
	summary.Abstain = false
	return summary, nil
}

// largest returns the Sampler's largest files with keys relative to the
// scope, as a summary shows them: a key that is empty there, or longer
// than an eligible one, without its name. Among files of one size the
// estimate may show others than a count would where some have no name
// (a Sampler bounds omitted order keys at storedKeyBytes+1 full-key bytes
// before stripping r.prefix, whereas a count bounds relative keys).
func (r *Rules) largest(s *Sampler) ([]Example, error) {
	out := make([]largestEntry, 0, len(s.largest))
	for _, x := range s.largest {
		if x.example.Key != "" {
			key, ok := strings.CutPrefix(x.example.Key, r.prefix)
			if !ok {
				return nil, fmt.Errorf("sampled key %q is outside the scope %q", x.example.Key, r.prefix)
			}
			x.example.Key = key
			if key == "" || len(key) > TemplateKeyBytes {
				x.example.Key, x.orderKey, x.example.omitted = "", omitOrderKey(key), digest(key)
			}
		} else if r.prefix != "" {
			key, ok := strings.CutPrefix(x.orderKey, r.prefix)
			if !ok {
				// Only a key truncated inside r.prefix itself (at the full
				// omitOrderKey bound) can be in scope without carrying r.prefix.
				if len(x.orderKey) < storedKeyBytes+1 || !strings.HasPrefix(r.prefix, x.orderKey) {
					return nil, fmt.Errorf("sampled key is outside the scope %q", r.prefix)
				}
				key = ""
			}
			x.orderKey = key
		}
		out = append(out, x)
	}
	slices.SortFunc(out, byLargestSize)
	return largestExamples(out), nil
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
