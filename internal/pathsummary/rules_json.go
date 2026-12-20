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
)

// RulesFormat is the version of the encoding of Rules, and a change to
// the encoding takes another. A change to what a count makes of the same
// rules takes another algorithm version, which the encoding carries.
const RulesFormat = 3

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
	Rule     *predicateJSON `json:"rule"`
	Captures []*string      `json:"captures"`
}

// predicateJSON encodes a Predicate without internal NUL (\x00) or SOH (\x01)
// sentinel bytes so the JSON is self-describing and valid in strict stores
// such as PostgreSQL jsonb.
type predicateJSON struct {
	Segments     []segmentRuleJSON   `json:"segments"`
	Alternatives [][]segmentRuleJSON `json:"alternative_segments,omitempty"`
	Fixed        []string            `json:"fixed"`
	Folder       *folderRuleJSON     `json:"folder,omitempty"`
}

// segmentRuleJSON encodes a SegmentRule as alternating literal spans and
// single-byte capture kinds (len(Literals) == len(Captures)+1).
type segmentRuleJSON struct {
	Literals []string `json:"literals"`
	Captures []string `json:"captures,omitempty"`
	Category string   `json:"category,omitempty"`
	Width    int      `json:"hex_width,omitempty"`
	HexMask  int      `json:"excluded_hex_widths,omitempty"`
	IDWidths string   `json:"id_widths,omitempty"`
}

// folderRuleJSON encodes a FolderRule with explicit own_name markers in Inner
// and structured literal/token spans in Tails.
type folderRuleJSON struct {
	Parent string            `json:"parent"`
	Key    string            `json:"key,omitempty"`
	Names  []string          `json:"names"`
	Inner  []folderInnerJSON `json:"inner"`
	Tails  []tailShapeJSON   `json:"tails"`
}

type folderInnerJSON struct {
	Literal string `json:"literal,omitempty"`
	OwnName bool   `json:"own_name,omitempty"`
}

type tailShapeJSON struct {
	Literals []string `json:"literals"`
	Tokens   []string `json:"tokens,omitempty"`
}

const ownNameToken = "own"

func encodeSegmentRule(r SegmentRule) (segmentRuleJSON, error) {
	if strings.Contains(r.Category, mark) || strings.Contains(r.IDWidths, mark) {
		return segmentRuleJSON{}, errors.New("segment rule metadata holds NUL")
	}
	var literals []string
	var caps []string
	rest := r.Shape
	for _, c := range captures(r.Shape) {
		if !segmentKind(c.kind) {
			return segmentRuleJSON{}, fmt.Errorf("unknown capture kind %q", c.kind)
		}
		literals = append(literals, c.literal)
		caps = append(caps, string(c.kind))
		rest = c.rest
	}
	if strings.Contains(rest, mark) {
		return segmentRuleJSON{}, errors.New("segment shape has a capture mark without a kind")
	}
	literals = append(literals, rest)
	return segmentRuleJSON{
		Literals: literals,
		Captures: caps,
		Category: r.Category,
		Width:    r.Width,
		HexMask:  r.HexMask,
		IDWidths: r.IDWidths,
	}, nil
}

func decodeSegmentRule(w segmentRuleJSON) (SegmentRule, error) {
	if strings.Contains(w.Category, mark) || strings.Contains(w.IDWidths, mark) {
		return SegmentRule{}, errors.New("segment rule metadata holds NUL")
	}
	if len(w.Literals) != len(w.Captures)+1 {
		return SegmentRule{}, errors.New("segment literals and captures do not align")
	}
	var b strings.Builder
	for i, lit := range w.Literals {
		if strings.Contains(lit, mark) {
			return SegmentRule{}, errors.New("segment literal holds NUL")
		}
		b.WriteString(lit)
		if i < len(w.Captures) {
			c := w.Captures[i]
			if len(c) != 1 || !segmentKind(c[0]) {
				return SegmentRule{}, fmt.Errorf("unknown capture kind %q", c)
			}
			b.WriteByte(0)
			b.WriteByte(c[0])
		}
	}
	return SegmentRule{
		Shape:    b.String(),
		Category: w.Category,
		Width:    w.Width,
		HexMask:  w.HexMask,
		IDWidths: w.IDWidths,
	}, nil
}

func encodeSegmentPath(path []SegmentRule) ([]segmentRuleJSON, error) {
	out := make([]segmentRuleJSON, len(path))
	for i, s := range path {
		enc, err := encodeSegmentRule(s)
		if err != nil {
			return nil, err
		}
		out[i] = enc
	}
	return out, nil
}

func decodeSegmentPath(path []segmentRuleJSON) ([]SegmentRule, error) {
	out := make([]SegmentRule, len(path))
	for i, s := range path {
		dec, err := decodeSegmentRule(s)
		if err != nil {
			return nil, err
		}
		out[i] = dec
	}
	return out, nil
}

func encodeTailShape(shape string) (tailShapeJSON, error) {
	var literals []string
	var tokens []string
	start := 0
	for i := 0; i < len(shape); {
		switch shape[i] {
		case 0:
			if i+1 >= len(shape) || !segmentKind(shape[i+1]) {
				return tailShapeJSON{}, errors.New("tail shape has an invalid capture mark")
			}
			literals = append(literals, shape[start:i])
			tokens = append(tokens, string(shape[i+1]))
			i += 2
			start = i
		case 1:
			literals = append(literals, shape[start:i])
			tokens = append(tokens, ownNameToken)
			i++
			start = i
		default:
			i++
		}
	}
	literals = append(literals, shape[start:])
	return tailShapeJSON{Literals: literals, Tokens: tokens}, nil
}

func decodeTailShape(w tailShapeJSON) (string, error) {
	if len(w.Literals) != len(w.Tokens)+1 {
		return "", errors.New("tail literals and tokens do not align")
	}
	var b strings.Builder
	for i, lit := range w.Literals {
		if strings.ContainsAny(lit, mark+ownName) {
			return "", errors.New("tail literal holds a sentinel byte")
		}
		b.WriteString(lit)
		if i < len(w.Tokens) {
			tok := w.Tokens[i]
			switch {
			case tok == ownNameToken:
				b.WriteString(ownName)
			case len(tok) == 1 && segmentKind(tok[0]):
				b.WriteByte(0)
				b.WriteByte(tok[0])
			default:
				return "", fmt.Errorf("unknown tail token %q", tok)
			}
		}
	}
	return b.String(), nil
}

func encodeFolderRule(f *FolderRule) (*folderRuleJSON, error) {
	if strings.Contains(f.Parent, mark) || strings.Contains(f.Key, mark) {
		return nil, errors.New("folder rule holds NUL")
	}
	for _, name := range f.Names {
		if strings.Contains(name, mark) {
			return nil, errors.New("folder member name holds NUL")
		}
	}
	var inner []folderInnerJSON
	if f.Inner != nil {
		inner = make([]folderInnerJSON, len(f.Inner))
		for i, c := range f.Inner {
			if c == ownName {
				inner[i] = folderInnerJSON{OwnName: true}
				continue
			}
			if strings.ContainsAny(c, mark+ownName) {
				return nil, errors.New("folder inner component holds a sentinel byte")
			}
			inner[i] = folderInnerJSON{Literal: c}
		}
	}
	tails := make([]tailShapeJSON, len(f.Tails))
	for i, t := range f.Tails {
		enc, err := encodeTailShape(t)
		if err != nil {
			return nil, err
		}
		tails[i] = enc
	}
	return &folderRuleJSON{
		Parent: f.Parent,
		Key:    f.Key,
		Names:  f.Names,
		Inner:  inner,
		Tails:  tails,
	}, nil
}

func decodeFolderRule(w *folderRuleJSON) (*FolderRule, error) {
	if strings.Contains(w.Parent, mark) || strings.Contains(w.Key, mark) {
		return nil, errors.New("folder rule holds NUL")
	}
	for _, name := range w.Names {
		if strings.Contains(name, mark) {
			return nil, errors.New("folder member name holds NUL")
		}
	}
	var inner []string
	if w.Inner != nil {
		inner = make([]string, len(w.Inner))
		for i, item := range w.Inner {
			switch {
			case item.OwnName && item.Literal != "":
				return nil, errors.New("folder inner component sets both own_name and literal")
			case item.OwnName:
				inner[i] = ownName
			case item.Literal == "" || strings.ContainsAny(item.Literal, mark+ownName+"/"):
				return nil, errors.New("folder inner literal is invalid")
			default:
				inner[i] = item.Literal
			}
		}
	}
	tails := make([]string, len(w.Tails))
	for i, tw := range w.Tails {
		t, err := decodeTailShape(tw)
		if err != nil {
			return nil, err
		}
		tails[i] = t
	}
	return &FolderRule{
		Parent: w.Parent,
		Key:    w.Key,
		Names:  w.Names,
		Inner:  inner,
		Tails:  tails,
	}, nil
}

func encodePredicate(p *Predicate) (*predicateJSON, error) {
	if p == nil {
		return nil, errors.New("missing predicate")
	}
	for _, v := range p.Fixed {
		if strings.Contains(v, mark) {
			return nil, errors.New("fixed capture value holds NUL")
		}
	}
	out := &predicateJSON{Fixed: p.Fixed}
	if p.Segments != nil {
		segs, err := encodeSegmentPath(p.Segments)
		if err != nil {
			return nil, err
		}
		out.Segments = segs
	}
	if len(p.Alternatives) > 0 {
		out.Alternatives = make([][]segmentRuleJSON, len(p.Alternatives))
		for i, alt := range p.Alternatives {
			segs, err := encodeSegmentPath(alt)
			if err != nil {
				return nil, err
			}
			out.Alternatives[i] = segs
		}
	}
	if p.Folder != nil {
		folder, err := encodeFolderRule(p.Folder)
		if err != nil {
			return nil, err
		}
		out.Folder = folder
	}
	return out, nil
}

func decodePredicate(w *predicateJSON) (*Predicate, error) {
	if w == nil {
		return nil, errors.New("missing predicate")
	}
	for _, v := range w.Fixed {
		if strings.Contains(v, mark) {
			return nil, errors.New("fixed capture value holds NUL")
		}
	}
	p := &Predicate{Fixed: w.Fixed}
	if w.Segments != nil {
		segs, err := decodeSegmentPath(w.Segments)
		if err != nil {
			return nil, err
		}
		p.Segments = segs
	}
	if len(w.Alternatives) > 0 {
		p.Alternatives = make([][]SegmentRule, len(w.Alternatives))
		for i, alt := range w.Alternatives {
			segs, err := decodeSegmentPath(alt)
			if err != nil {
				return nil, err
			}
			p.Alternatives[i] = segs
		}
	}
	if w.Folder != nil {
		folder, err := decodeFolderRule(w.Folder)
		if err != nil {
			return nil, err
		}
		p.Folder = folder
	}
	return p, nil
}

func checkNoNUL(list []string, label string) error {
	for _, s := range list {
		if strings.Contains(s, mark) {
			return fmt.Errorf("%s holds NUL", label)
		}
	}
	return nil
}

// MarshalJSON encodes the rules in the stable form of RulesFormat, from
// which UnmarshalJSON gives rules that count as these do.
func (r *Rules) MarshalJSON() ([]byte, error) {
	if strings.Contains(r.prefix, mark) {
		return nil, errors.New("scope holds NUL")
	}
	reasons := sortedKeys(r.reasons)
	if err := checkNoNUL(reasons, "cap_reasons"); err != nil {
		return nil, err
	}
	leafReasons := sortedKeys(r.leafReasons)
	if err := checkNoNUL(leafReasons, "baseline_cap_reasons"); err != nil {
		return nil, err
	}
	rows := func(models []*model) ([]ruleJSON, error) {
		out := make([]ruleJSON, len(models))
		for i, m := range models {
			if !slices.Equal(m.path, modelPath(m.row.Rule)) ||
				!slices.EqualFunc(m.alternatives, m.row.Rule.Alternatives, func(a learnedPath, b []rule) bool { return slices.Equal(a.rules, b) }) {
				return nil, fmt.Errorf("rule %d does not follow from its predicate", i)
			}
			pred, err := encodePredicate(m.row.Rule)
			if err != nil {
				return nil, fmt.Errorf("rule %d: %w", i, err)
			}
			out[i] = ruleJSON{Rule: pred, Captures: make([]*string, len(m.guards))}
			for j, g := range m.guards {
				if g.Name != nil && strings.Contains(*g.Name, mark) {
					return nil, fmt.Errorf("rule %d capture %d name holds NUL", i, j)
				}
				out[i].Captures[j] = g.Name
			}
		}
		return out, nil
	}
	x := rulesJSON{
		Format:       RulesFormat,
		Algorithm:    countVersion,
		Prefix:       r.prefix,
		Reasons:      reasons,
		LeafReasons:  leafReasons,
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
	if x.Format != RulesFormat || x.Algorithm != countVersion {
		return fmt.Errorf("rules of format %d and algorithm %q, not %d and %s", x.Format, x.Algorithm, RulesFormat, countVersion)
	}
	if strings.Contains(x.Prefix, mark) {
		return errors.New("scope holds NUL")
	}
	if x.Prefix != "" && !strings.HasSuffix(x.Prefix, "/") {
		return fmt.Errorf("scope %q is not a folder", x.Prefix)
	}
	if err := checkNoNUL(x.Reasons, "cap_reasons"); err != nil {
		return err
	}
	if err := checkNoNUL(x.LeafReasons, "baseline_cap_reasons"); err != nil {
		return err
	}
	models := func(rows []ruleJSON) ([]*model, error) {
		out := make([]*model, len(rows))
		for i, row := range rows {
			p, err := decodePredicate(row.Rule)
			if err != nil || len(p.Fixed) != len(row.Captures) || !p.wellFormed() {
				return nil, fmt.Errorf("rule %d is malformed", i)
			}
			m := &model{path: modelPath(p), folder: p.Folder, guards: make([]Evidence, len(row.Captures))}
			for _, a := range p.Alternatives {
				m.alternatives = append(m.alternatives, learnedPath{rules: a})
			}
			for j, name := range row.Captures {
				if name != nil && strings.Contains(*name, mark) {
					return nil, fmt.Errorf("rule %d is malformed", i)
				}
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
	rows := func(models []*model) (string, bool) {
		encoded := make([]ruleJSON, len(models))
		for i, m := range models {
			pred, err := encodePredicate(m.row.Rule)
			if err != nil {
				return "", false
			}
			encoded[i] = ruleJSON{Rule: pred, Captures: make([]*string, len(m.guards))}
			for j, g := range m.guards {
				encoded[i].Captures[j] = g.Name
			}
		}
		data, err := json.Marshal(encoded)
		if err != nil {
			return "", false
		}
		return string(data), true
	}
	a, okA := rows(r.models)
	b, okB := rows(other.models)
	if !okA || !okB || a != b {
		return false
	}
	ba, okBA := rows(r.baseline)
	bb, okBB := rows(other.baseline)
	return okBA && okBB && ba == bb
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
// files of the whole listing (Rules.Count), or UnknownCount when the total
// file count is not known ahead of time (which keeps rangeChunks as the
// memory ceiling and may report exact Missing counts on sparse gaps that a
// bounded count leaves nil). Passing files < UnknownCount or exceeding a
// nonnegative bound fails. Rules learned here or loaded count alike.
func (r *Rules) Recount(ctx context.Context, scan Scan, files int64) (Summary, error) {
	if scan == nil {
		return Summary{}, errors.New("missing inventory scan")
	}
	if files < UnknownCount {
		return Summary{}, fmt.Errorf("invalid file bound %d", files)
	}
	var seen int64
	return r.recount(ctx, func(recount bool, emit func(string, int64, int64) error) (ScopeFigures, error) {
		var tally ScopeTally
		err := scan(func(key string, size int64) error {
			key, ok := strings.CutPrefix(key, r.prefix)
			if !ok {
				return fmt.Errorf("key %q is outside the scope %q", key, r.prefix)
			}
			seen++
			if files >= 0 && seen > files {
				return fmt.Errorf("a recount of at most %d files read %d", files, seen)
			}
			if recount {
				if err := tally.Add(key, size); err != nil {
					return err
				}
			}
			return emit(key, size, 0)
		})
		if err != nil || !recount {
			return ScopeFigures{}, err
		}
		return tally.Figures(), nil
	}, false, nil, scopeBound(files))
}
