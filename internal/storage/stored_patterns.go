// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/varveio/pathshape"
)

// StoredPatternsFormat is the version of the encoding of a Bucket's Summary
// kept in the record (EncodeStoredPatterns). A field added to it is one a
// summary stored before may lack, and its absence claims nothing.
const StoredPatternsFormat = 1

// storedSummary is a Bucket's Summary as the record keeps it: every
// figure an answer gives, whole, unknown sizes included, and no rule; the
// rules are kept apart (Rules.MarshalJSON). What is empty or zero, as an
// estimate leaves most of it, is left out.
type storedSummary struct {
	Format            int                 `json:"format"`
	Version           string              `json:"algorithm_version"`
	Inference         pathshape.Inference `json:"inference"`
	Total             storedMeasure       `json:"total"`
	Direct            storedMeasure       `json:"direct"`
	Matched           storedMeasure       `json:"matched,omitzero"`
	Distinct          int                 `json:"distinct"`
	Abstain           bool                `json:"abstain"`
	Top               []storedRow         `json:"rows"`
	Outside           storedMeasure       `json:"outside,omitzero"`
	Unnamed           int64               `json:"outside_unnamed_count,omitempty"`
	FolderMarkers     int64               `json:"outside_folder_marker_count,omitempty"`
	Skipped           int64               `json:"outside_skipped_count,omitempty"`
	OutsideSample     []storedExample     `json:"outside_examples,omitempty"`
	Descriptors       storedMeasure       `json:"descriptors,omitzero"`
	DescriptorFiles   []storedNamed       `json:"descriptor_files,omitempty"`
	Largest           []storedExample     `json:"largest_files"`
	Folders           []storedNamed       `json:"immediate_folders,omitempty"`
	FoldersCapped     bool                `json:"immediate_folders_capped,omitempty"`
	FolderLayouts     map[string]bool     `json:"folder_layouts_confirmed,omitempty"`
	UncoveredBranches []storedBranch      `json:"uncovered_branches,omitempty"`
	NextPrefix        string              `json:"next_prefix,omitempty"`
}

type storedMeasure struct {
	Count   int64 `json:"file_count"`
	Size    int64 `json:"size_bytes"`
	Unsized int64 `json:"unsized_files"`
}

type storedExample struct {
	Key  string `json:"key"`
	Size int64  `json:"size_bytes"`
}

type storedNamed struct {
	Name    string        `json:"name"`
	Nearest string        `json:"nearest"`
	Measure storedMeasure `json:"measure"`
}

type storedRow struct {
	Template string        `json:"template"`
	Group    int           `json:"group"`
	Measure  storedMeasure `json:"measure"`
	Share    *float64      `json:"estimated_file_share,omitempty"`
	// ByteShare is kept as the summary has it; no answer gives it.
	ByteShare *float64             `json:"estimated_byte_share,omitempty"`
	Fields    []pathshape.Evidence `json:"fields"`
	Examples  []string             `json:"examples"`

	Combinations         int64 `json:"combination_count,omitempty"`
	PossibleCombinations int64 `json:"possible_combination_count,omitempty"`
}

type storedBranch struct {
	Name             string        `json:"name"`
	Total            storedMeasure `json:"total"`
	Covered          storedMeasure `json:"covered"`
	UnexplainedBytes int64         `json:"unexplained_bytes"`
	ByteShare        float64       `json:"covered_byte_share"`
}

func toStoredMeasure(m pathshape.Measure) storedMeasure {
	return storedMeasure{m.Count, m.Size, m.Unsized}
}

func (m storedMeasure) measure() pathshape.Measure {
	return pathshape.Measure{Count: m.Count, Size: m.Size, Unsized: m.Unsized}
}

func toStoredExamples(examples []pathshape.Example) []storedExample {
	out := []storedExample{}
	for _, x := range examples {
		out = append(out, storedExample{x.Key, x.Size})
	}
	return out
}

func loadStoredExamples(examples []storedExample) []pathshape.Example {
	out := []pathshape.Example{}
	for _, x := range examples {
		out = append(out, pathshape.Example{Key: x.Key, Size: x.Size})
	}
	return out
}

func toStoredNames(names []pathshape.NamedMeasure) []storedNamed {
	out := []storedNamed{}
	for _, n := range names {
		out = append(out, storedNamed{n.Name, n.Nearest, toStoredMeasure(n.Measure)})
	}
	return out
}

func loadStoredNames(names []storedNamed, kind string) []pathshape.NamedMeasure {
	out := []pathshape.NamedMeasure{}
	for _, n := range names {
		out = append(out, pathshape.NamedMeasure{Name: n.Name, Nearest: n.Nearest, Kind: kind, Measure: n.Measure.measure()})
	}
	return out
}

// EncodeStoredPatterns encodes a Bucket's summary in StoredPatternsFormat, as
// the record keeps it: what an answer of getPathPatterns gives of it, and no
// rule. A Filesystem's summary is refused: its sizes are space on disk, which
// the format does not hold.
func EncodeStoredPatterns(s pathshape.Summary) ([]byte, error) {
	if s.OnDisk {
		return nil, fmt.Errorf("a Filesystem's summary is not stored")
	}
	x := storedSummary{
		Format:            StoredPatternsFormat,
		Version:           s.Version,
		Inference:         s.Inference,
		Total:             toStoredMeasure(s.Total),
		Direct:            toStoredMeasure(s.Direct),
		Matched:           toStoredMeasure(s.Matched),
		Distinct:          s.Distinct,
		Abstain:           s.Abstain,
		Top:               make([]storedRow, len(s.Top)),
		Outside:           toStoredMeasure(s.Outside.Measure),
		Unnamed:           s.Outside.Unnamed,
		FolderMarkers:     s.Outside.FolderMarkers,
		Skipped:           s.Outside.Skipped,
		OutsideSample:     toStoredExamples(s.Outside.Sample),
		Descriptors:       toStoredMeasure(s.Descriptors),
		DescriptorFiles:   toStoredNames(s.DescriptorFiles),
		Largest:           toStoredExamples(s.Largest),
		Folders:           toStoredNames(s.Folders),
		FoldersCapped:     s.FoldersCapped,
		FolderLayouts:     s.FolderLayouts,
		UncoveredBranches: []storedBranch{},
		NextPrefix:        s.NextPrefix,
	}
	for i, row := range s.Top {
		x.Top[i] = storedRow{row.Template, row.Group, toStoredMeasure(row.Measure), row.Share, row.ByteShare, row.Fields, row.Examples, row.Combinations, row.PossibleCombinations}
	}
	for _, b := range s.UncoveredBranches {
		x.UncoveredBranches = append(x.UncoveredBranches, storedBranch{b.Name, toStoredMeasure(b.Total), toStoredMeasure(b.Covered), b.UnexplainedBytes, b.ByteShare})
	}
	return json.Marshal(x)
}

// DecodeStoredPatterns loads a summary that EncodeStoredPatterns encoded: what
// an answer gives of it, which renders and answers as the summary did. It
// refuses another format, and a summary that names no version.
func DecodeStoredPatterns(data []byte) (pathshape.Summary, error) {
	var x storedSummary
	if err := json.Unmarshal(data, &x); err != nil {
		return pathshape.Summary{}, err
	}
	if x.Format != StoredPatternsFormat {
		return pathshape.Summary{}, fmt.Errorf("a stored summary of format %d, not %d", x.Format, StoredPatternsFormat)
	}
	s, err := pathshape.RestoreSummary(x.Version, pathshape.Summary{
		Scope:         "subtree",
		Inference:     x.Inference,
		Total:         x.Total.measure(),
		Direct:        x.Direct.measure(),
		Matched:       x.Matched.measure(),
		Distinct:      x.Distinct,
		Abstain:       x.Abstain,
		Top:           make([]pathshape.Row, len(x.Top)),
		Outside:       pathshape.OutsideSummary{Measure: x.Outside.measure(), Unnamed: x.Unnamed, FolderMarkers: x.FolderMarkers, Skipped: x.Skipped, Sample: loadStoredExamples(x.OutsideSample)},
		Descriptors:   x.Descriptors.measure(),
		Largest:       loadStoredExamples(x.Largest),
		Folders:       loadStoredNames(x.Folders, "folder"),
		FoldersCapped: x.FoldersCapped,
		FolderLayouts: x.FolderLayouts,
		NextPrefix:    x.NextPrefix,
	})
	if err != nil {
		return pathshape.Summary{}, err
	}
	s.DescriptorFiles = loadStoredNames(x.DescriptorFiles, "descriptor")
	for i, row := range x.Top {
		s.Top[i] = pathshape.Row{Template: row.Template, Group: row.Group, Measure: row.Measure.measure(), Share: row.Share, ByteShare: row.ByteShare, Fields: slices.Clone(row.Fields), Examples: row.Examples, Combinations: row.Combinations, PossibleCombinations: row.PossibleCombinations}
		if s.Top[i].Fields == nil {
			s.Top[i].Fields = []pathshape.Evidence{}
		}
	}
	for _, b := range x.UncoveredBranches {
		s.UncoveredBranches = append(s.UncoveredBranches, pathshape.BranchHint{Name: b.Name, Total: b.Total.measure(), Covered: b.Covered.measure(), UnexplainedBytes: b.UnexplainedBytes, ByteShare: b.ByteShare})
	}
	if s.Inference.Reasons == nil {
		s.Inference.Reasons = []string{}
	}
	// An analysis of another version may not have looked for a folder
	// that direct counts too: its capped folders may overlap.
	if s.FoldersCapped && s.Inference.Estimate == nil && PatternsOutdated(s) && !slices.Contains(s.Inference.Reasons, pathshape.ReasonFolderOverlap) {
		s.Inference.Reasons = append(s.Inference.Reasons, pathshape.ReasonFolderOverlap)
		slices.Sort(s.Inference.Reasons)
		s.Inference.Capped = true
	}
	return s, nil
}

// PatternsOutdated reports whether a summary was made by another release's
// algorithm than this one's: its figures are exact all the same, and this
// release may find other rows for the same files.
func PatternsOutdated(s pathshape.Summary) bool {
	if s.Inference.Estimate != nil {
		return s.Version != pathshape.EstimateVersion
	}
	return s.Version != pathshape.AlgorithmVersion
}
