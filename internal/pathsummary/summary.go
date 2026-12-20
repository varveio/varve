// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package pathsummary discovers repeating path layouts in a pinned inventory and recounts their files and logical bytes.
//
// It serves the getPathPatterns operation: the inventory reader
// feeds it a listing (internal/service), the storage service checks the
// storage and its inventory (internal/storage), and the getPathPatterns route
// and the summary command present its result (internal/server,
// internal/cli).
package pathsummary

const (
	// TemplateFanoutK is the sibling count above which similar directory names may form a category.
	TemplateFanoutK = 16
	// TemplateDepthLimit bounds the number of path components used in inference.
	TemplateDepthLimit = 32
	// TemplateKeyBytes bounds the bytes in an eligible key.
	TemplateKeyBytes = 1024
	// TemplateMaxFields bounds captures per rule.
	TemplateMaxFields = 16
	// TemplateValueBytes bounds discovery extrema. The numeric recount retains full endpoints.
	TemplateValueBytes = 128
	// TemplateMaxRows limits the number of displayed groups of recounted rules.
	TemplateMaxRows = 15
	// FrozenRouteLimit limits the rules admitted to exact recount.
	FrozenRouteLimit = 50
	// TemplateExamples bounds the example names retained for a row.
	TemplateExamples = 3
	// LooseSampleSize bounds example names retained outside selected rows.
	LooseSampleSize = 8
	// DescriptorCap bounds descriptor names retained for the sidebar.
	DescriptorCap = 32
	// InferenceSampleK bounds the number of eligible names used for discovery.
	InferenceSampleK = 65536
	// StateByteBudget sets the allowance used to choose replay concurrency.
	StateByteBudget = 128 << 20
)

// UnknownLength represents a file whose listing does not record its length.
const UnknownLength int64 = -1

// Scan replays one immutable listing in a single lane.
type Scan func(func(string, int64) error) error

// Measure counts files and sums the size that the summary decides by,
// where it is known: the length on a Bucket and the space on disk on a
// Filesystem (Summary.OnDisk). Unsized counts the entries whose size is
// unknown, which add nothing to Size. On a Filesystem Length and
// Unlengthed carry the lengths in the same way, and no choice of the summary
// reads them; on a Bucket, whose Size is the length, they are 0. Entries,
// where not 0, counts the entries Size is of, folders among them.
type Measure struct {
	Unsized    int64 `json:"-"`
	bad        bool
	Count      int64 `json:"file_count"`
	Size       int64 `json:"size_bytes"`
	Length     int64 `json:"-"`
	Unlengthed int64 `json:"-"`
	Entries    int64 `json:"-"`
}

// Partial reports whether Size leaves out an entry of unknown size. The
// summary's choices, which compare sizes, treat such a Size as unknown.
func (m Measure) Partial() bool { return m.Unsized > 0 }

// Sizeless reports whether no entry counted has a known size, so that
// Size is no figure.
func (m Measure) Sizeless() bool { return m.Unsized > 0 && m.Unsized == max(m.Count, m.Entries) }

// filesHoldBytes reports whether the files of total hold bytes, or may, a
// size being unknown: total holds more than others, the own blocks of a
// Filesystem's folders and other entries in it, which a Bucket has none of.
func filesHoldBytes(total, others Measure) bool {
	return total.Size > others.Size || total.Unsized > others.Unsized
}

// Evidence describes a capture in path order. Complete means that both extrema were retained. Statistics.Range reports integer continuity.
type Evidence struct {
	Statistics *FieldStatistics `json:"statistics,omitempty"`
	Codes      string           `json:"observed_codes,omitempty"`
	longDigest [32]byte
	Position   int     `json:"position"`
	Name       *string `json:"name"`
	Type       string  `json:"type"`
	Min        string  `json:"min"`
	Max        string  `json:"max"`
	Multiple   bool    `json:"multiple"`
	Complete   bool    `json:"complete"`

	// SameAsField is the one-based template marker with the same spelling on every matched path.
	SameAsField int `json:"same_as_field,omitempty"`
}

// Row pairs a frozen membership predicate with its exact recount and real
// examples. Where two learned rules match one file, the file is the row's
// whose path comes first in claimOrder.
type Row struct {
	Rule     *Predicate `json:"rule,omitempty"`
	Template string     `json:"template"`
	Measure  Measure    `json:"measure"`

	// Group is the one-based number of the row's selected TableGroups group,
	// ordered by each group's first shown row and assigned by group selection
	// before rows past the limit are dropped.
	Group int `json:"group"`

	Fields   []Evidence `json:"fields"`
	Examples []string   `json:"examples"`

	// Share is an estimate's share of the scope's files in the row
	// (Rules.Summarize), and nil where Measure counts them.
	Share *float64 `json:"estimated_file_share,omitempty"`

	// instance is, for a repeated-folder row, the files of its largest
	// member folder, and 0 for a row of file names (repeats).
	instance int64

	// estimated is an estimate's files in the row, unrounded.
	estimated float64
}

// Display renders the observed field ranges and small code sets for a table row.
func (r Row) Display() string { return rangeDisplay(r) }

// Example identifies an observed inventory entry, its size as Measure.Size
// is and its length as Measure.Length is; a size or a length that is
// unknown is -1.
type Example struct {
	omitted [32]byte
	Key     string `json:"key"`
	Size    int64  `json:"size_bytes"`
	Length  int64  `json:"-"`
}

// OutsideSummary accounts for entries outside the selected rows, including ineligible names.
type OutsideSummary struct {
	Measure Measure   `json:"measure"`
	Unnamed int64     `json:"unnamed_count"`
	Sample  []Example `json:"sample"`
}

// Inference records discovery sample size and the limits reached during a
// scan. Method is sample_frozen_recount where every file was counted
// against the rules learned, and sample_estimate where the figures of the
// rows were estimated from the sample (Rules.Summarize).
type Inference struct {
	SampleSize *int64   `json:"sample_size,omitempty"`
	Method     string   `json:"method"`
	Capped     bool     `json:"capped"`
	Reasons    []string `json:"cap_reasons"`

	// Estimate is what an estimate rests on, and nil where every file was
	// counted.
	Estimate *Estimate `json:"estimate,omitempty"`
}

// Shares reports the fraction of files and logical bytes covered by selected rows.
type Shares struct {
	unknown bool
	Count   float64 `json:"file_count"`
	Size    float64 `json:"size_bytes"`
}

// Summary describes one selected subtree and records whether its repeating
// layouts qualify for display. An estimate (Inference.Estimate) sets only
// some of its fields, as Rules.Summarize says.
type Summary struct {
	// EntriesRead counts distinct listing entries read across both passes.
	EntriesRead       int64           `json:"-"`
	UncoveredBranches []BranchHint    `json:"uncovered_branches,omitempty"`
	SharedIdentities  bool            `json:"shared_file_identities,omitempty"`
	Matched           Measure         `json:"-"` // scalar union for exact table percentages
	FolderLayouts     map[string]bool `json:"folder_layouts_confirmed,omitempty"`
	FoldersCapped     bool            `json:"immediate_folders_capped"`
	sampleBytes       int
	Folders           []NamedMeasure `json:"immediate_folders"`
	Scope             string         `json:"scope_mode"`
	Version           string         `json:"algorithm_version"`
	Inference         Inference      `json:"inference"`
	Total             Measure        `json:"descriptive_totals"`
	Direct            Measure        `json:"-"`
	Covered           Shares         `json:"covered"`
	Distinct          int            `json:"distinct"`
	Top               []Row          `json:"top"`
	Outside           OutsideSummary `json:"without_template"`
	Descriptors       Measure        `json:"descriptor_totals"`
	DescriptorFiles   []NamedMeasure `json:"descriptor_files"`
	Largest           []Example      `json:"largest_files"`
	Abstain           bool           `json:"abstain"`

	// Others is the blocks of a Filesystem's folders and other entries in
	// Total. Total, Direct, folders and branches are the usage tally's.
	Others Measure `json:"-"`

	// OnDisk reports a Filesystem's summary, whose sizes are space on disk.
	OnDisk bool `json:"-"`

	// Omitted holds the recounted rows that the limit of TemplateMaxRows
	// groups left out, in rank order. Their files are counted in Outside.
	Omitted []Row `json:"-"`

	// hidden holds the rules of the recounted rows that are not shown,
	// Omitted's among them. A file that one of them claims counts outside
	// even where a shown row's rule matches it too (claimOrder).
	hidden []*Predicate
}

// StandaloneFamily returns the displayed family index on an abstaining
// summary, or -1 when no separate family is displayed.
func (s *Summary) StandaloneFamily() int {
	// For additive inventories the published totals remain exact after a
	// JSON round trip. Shared filesystem identities require the measured union.
	matched := s.Total.Size - s.Outside.Measure.Size - s.Others.Size
	if s.SharedIdentities {
		matched = s.Matched.Size
	}
	if !s.Abstain || !s.OnDisk && s.Total.Partial() || s.Total.Size == 0 || matched < s.Total.Size/2+s.Total.Size%2 {
		return -1
	}
	best := -1
	var size int64
	for i, r := range s.Top {
		if r.Measure.Count > 1 && !r.Measure.Partial() && r.Measure.Size > size {
			best, size = i, r.Measure.Size
		}
	}
	return best
}
