// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"encoding/json"
	"fmt"
	"slices"
)

// StoredFormat is the version of the encoding of a Bucket's Summary kept
// in the record (EncodeStored). A field added to it is one a summary
// stored before may lack, and its absence claims nothing.
const StoredFormat = 1

// storedSummary is a Bucket's Summary as the record keeps it: every
// figure an answer gives, whole, unknown sizes included, and no rule; the
// rules are kept apart (Rules.MarshalJSON). What is empty or zero, as an
// estimate leaves most of it, is left out.
type storedSummary struct {
	Format            int             `json:"format"`
	Version           string          `json:"algorithm_version"`
	Inference         Inference       `json:"inference"`
	Total             storedMeasure   `json:"total"`
	Direct            storedMeasure   `json:"direct"`
	Matched           storedMeasure   `json:"matched,omitzero"`
	Distinct          int             `json:"distinct"`
	Abstain           bool            `json:"abstain"`
	Top               []storedRow     `json:"rows"`
	Outside           storedMeasure   `json:"outside,omitzero"`
	Unnamed           int64           `json:"outside_unnamed_count,omitempty"`
	OutsideSample     []storedExample `json:"outside_examples,omitempty"`
	Descriptors       storedMeasure   `json:"descriptors,omitzero"`
	DescriptorFiles   []storedNamed   `json:"descriptor_files,omitempty"`
	Largest           []storedExample `json:"largest_files"`
	Folders           []storedNamed   `json:"immediate_folders,omitempty"`
	FoldersCapped     bool            `json:"immediate_folders_capped,omitempty"`
	FolderLayouts     map[string]bool `json:"folder_layouts_confirmed,omitempty"`
	UncoveredBranches []storedBranch  `json:"uncovered_branches,omitempty"`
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
	Fields   []Evidence    `json:"fields"`
	Examples []string      `json:"examples"`
}

type storedBranch struct {
	Name             string        `json:"name"`
	Total            storedMeasure `json:"total"`
	Covered          storedMeasure `json:"covered"`
	UnexplainedBytes int64         `json:"unexplained_bytes"`
	ByteShare        float64       `json:"covered_byte_share"`
}

func toStored(m Measure) storedMeasure { return storedMeasure{m.Count, m.Size, m.Unsized} }

func (m storedMeasure) measure() Measure {
	return Measure{Count: m.Count, Size: m.Size, Unsized: m.Unsized}
}

func storedExamples(examples []Example) []storedExample {
	out := []storedExample{}
	for _, x := range examples {
		out = append(out, storedExample{x.Key, x.Size})
	}
	return out
}

func loadExamples(examples []storedExample) []Example {
	out := []Example{}
	for _, x := range examples {
		out = append(out, Example{Key: x.Key, Size: x.Size})
	}
	return out
}

func storedNames(names []NamedMeasure) []storedNamed {
	out := []storedNamed{}
	for _, n := range names {
		out = append(out, storedNamed{n.Name, n.Nearest, toStored(n.Measure)})
	}
	return out
}

func loadNames(names []storedNamed, kind string) []NamedMeasure {
	out := []NamedMeasure{}
	for _, n := range names {
		out = append(out, NamedMeasure{Name: n.Name, Nearest: n.Nearest, Kind: kind, Measure: n.Measure.measure()})
	}
	return out
}

// EncodeStored encodes a Bucket's summary in StoredFormat, as the record
// keeps it: what an answer of getPathPatterns gives of it, and no rule.
// A Filesystem's summary is refused: its sizes are space on disk, which
// the format does not hold.
func EncodeStored(s Summary) ([]byte, error) {
	if s.OnDisk {
		return nil, fmt.Errorf("a Filesystem's summary is not stored")
	}
	x := storedSummary{
		Format:            StoredFormat,
		Version:           s.Version,
		Inference:         s.Inference,
		Total:             toStored(s.Total),
		Direct:            toStored(s.Direct),
		Matched:           toStored(s.Matched),
		Distinct:          s.Distinct,
		Abstain:           s.Abstain,
		Top:               make([]storedRow, len(s.Top)),
		Outside:           toStored(s.Outside.Measure),
		Unnamed:           s.Outside.Unnamed,
		OutsideSample:     storedExamples(s.Outside.Sample),
		Descriptors:       toStored(s.Descriptors),
		DescriptorFiles:   storedNames(s.DescriptorFiles),
		Largest:           storedExamples(s.Largest),
		Folders:           storedNames(s.Folders),
		FoldersCapped:     s.FoldersCapped,
		FolderLayouts:     s.FolderLayouts,
		UncoveredBranches: []storedBranch{},
	}
	for i, row := range s.Top {
		x.Top[i] = storedRow{row.Template, row.Group, toStored(row.Measure), row.Share, row.Fields, row.Examples}
	}
	for _, b := range s.UncoveredBranches {
		x.UncoveredBranches = append(x.UncoveredBranches, storedBranch{b.Name, toStored(b.Total), toStored(b.Covered), b.UnexplainedBytes, b.ByteShare})
	}
	return json.Marshal(x)
}

// DecodeStored loads a summary that EncodeStored encoded: what an answer
// gives of it, which renders and answers as the summary did. It refuses
// another format.
func DecodeStored(data []byte) (Summary, error) {
	var x storedSummary
	if err := json.Unmarshal(data, &x); err != nil {
		return Summary{}, err
	}
	if x.Format != StoredFormat {
		return Summary{}, fmt.Errorf("a stored summary of format %d, not %d", x.Format, StoredFormat)
	}
	s := Summary{
		Scope:         "subtree",
		Version:       x.Version,
		Inference:     x.Inference,
		Total:         x.Total.measure(),
		Direct:        x.Direct.measure(),
		Matched:       x.Matched.measure(),
		Distinct:      x.Distinct,
		Abstain:       x.Abstain,
		Top:           make([]Row, len(x.Top)),
		Outside:       OutsideSummary{Measure: x.Outside.measure(), Unnamed: x.Unnamed, Sample: loadExamples(x.OutsideSample)},
		Descriptors:   x.Descriptors.measure(),
		Largest:       loadExamples(x.Largest),
		Folders:       loadNames(x.Folders, "folder"),
		FoldersCapped: x.FoldersCapped,
		FolderLayouts: x.FolderLayouts,
	}
	s.DescriptorFiles = loadNames(x.DescriptorFiles, "descriptor")
	for i, row := range x.Top {
		s.Top[i] = Row{Template: row.Template, Group: row.Group, Measure: row.Measure.measure(), Share: row.Share, Fields: slices.Clone(row.Fields), Examples: row.Examples}
		if s.Top[i].Fields == nil {
			s.Top[i].Fields = []Evidence{}
		}
	}
	for _, b := range x.UncoveredBranches {
		s.UncoveredBranches = append(s.UncoveredBranches, BranchHint{Name: b.Name, Total: b.Total.measure(), Covered: b.Covered.measure(), UnexplainedBytes: b.UnexplainedBytes, ByteShare: b.ByteShare})
	}
	if s.Inference.Reasons == nil {
		s.Inference.Reasons = []string{}
	}
	// An analysis of another version may not have looked for a folder
	// that direct counts too: its capped folders may overlap.
	if s.FoldersCapped && s.Inference.Estimate == nil && s.Version != countVersion && !slices.Contains(s.Inference.Reasons, folderOverlap) {
		s.Inference.Reasons = append(s.Inference.Reasons, folderOverlap)
		slices.Sort(s.Inference.Reasons)
		s.Inference.Capped = true
	}
	return s, nil
}
