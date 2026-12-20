// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"errors"
	"math"
	"slices"
	"strings"
)

// ErrSizeOverflow reports a sum of file sizes that exceeds math.MaxInt64.
var ErrSizeOverflow = errors.New("pathsummary: sizes add up past the largest figure")

// ScopeFolder holds one immediate child folder's aggregate figures for a scope.
// Label is relative to the scope (with or without a trailing "/").
// NonFiles holds the space of non-file entries (such as filesystem directory
// blocks) included in Measure, if any. SoleObject reports that the folder
// consists solely of a single object whose key equals the folder key itself
// (such as an empty "a/" marker with no children under it).
type ScopeFolder struct {
	Label      string
	Measure    Measure
	NonFiles   Measure
	SoleObject bool
}

// ScopeTally accumulates per-scope totals, direct files, and immediate child
// folders for an object listing whose keys are relative to the scope. The zero
// value is ready to use on a single goroutine.
type ScopeTally struct {
	total    Measure
	direct   Measure
	children map[string]*scopeChild
	last     *scopeChild
}

type scopeChild struct {
	label   string
	measure Measure
	exact   bool
}

// Add counts one object relative to the scope, with size nonnegative or
// UnknownLength. It returns an error on negative sizes below UnknownLength or
// ErrSizeOverflow without mutating the tally.
func (t *ScopeTally) Add(key string, size int64) error {
	if size < UnknownLength {
		return errors.New("negative size")
	}
	if size > 0 && t.total.Size > math.MaxInt64-size {
		return ErrSizeOverflow
	}
	addScopeMeasure(&t.total, size)
	slash := strings.IndexByte(key, '/')
	if slash < 0 {
		addScopeMeasure(&t.direct, size)
		return nil
	}
	label := key[:slash+1]
	var child *scopeChild
	if t.last != nil && t.last.label == label {
		child = t.last
	} else {
		if t.children == nil {
			t.children = map[string]*scopeChild{}
		}
		if child = t.children[label]; child == nil {
			owned := strings.Clone(label)
			child = &scopeChild{label: owned}
			t.children[owned] = child
		}
		t.last = child
	}
	addScopeMeasure(&child.measure, size)
	if len(key) == len(label) {
		child.exact = true
	}
	return nil
}

// Figures returns the ScopeFigures accumulated so far, with Children sorted by
// Label. A child folder that holds only an object at its own key ("a/" alone)
// counts both as a folder with SoleObject set and in Direct, matching bucket
// direct accounting.
func (t *ScopeTally) Figures() ScopeFigures {
	direct := t.direct
	var children []ScopeFolder
	if len(t.children) > 0 {
		children = make([]ScopeFolder, 0, len(t.children))
		for _, child := range t.children {
			sole := child.exact && child.measure.Count == 1
			if sole {
				direct.Count += child.measure.Count
				direct.Size += child.measure.Size
				direct.Unsized += child.measure.Unsized
			}
			children = append(children, ScopeFolder{
				Label:      child.label,
				Measure:    child.measure,
				SoleObject: sole,
			})
		}
		slices.SortFunc(children, func(a, b ScopeFolder) int {
			return strings.Compare(a.Label, b.Label)
		})
	}
	return ScopeFigures{
		Total:    t.total,
		Direct:   direct,
		Children: children,
	}
}

// Merge adds another ScopeTally's disjoint observations into t without mutating
// t if the combined size would overflow math.MaxInt64.
func (t *ScopeTally) Merge(other *ScopeTally) error {
	if other == nil {
		return nil
	}
	if other == t {
		return errors.New("pathsummary: merge of a scope tally into itself")
	}
	if other.total.Size > 0 && t.total.Size > math.MaxInt64-other.total.Size {
		return ErrSizeOverflow
	}
	t.total.Count += other.total.Count
	t.total.Size += other.total.Size
	t.total.Unsized += other.total.Unsized
	t.direct.Count += other.direct.Count
	t.direct.Size += other.direct.Size
	t.direct.Unsized += other.direct.Unsized
	if len(other.children) == 0 {
		return nil
	}
	if t.children == nil {
		t.children = make(map[string]*scopeChild, len(other.children))
	}
	for label, oc := range other.children {
		c := t.children[label]
		if c == nil {
			owned := strings.Clone(label)
			c = &scopeChild{label: owned}
			t.children[owned] = c
		}
		c.measure.Count += oc.measure.Count
		c.measure.Size += oc.measure.Size
		c.measure.Unsized += oc.measure.Unsized
		c.exact = c.exact || oc.exact
	}
	return nil
}

func addScopeMeasure(dst *Measure, size int64) {
	dst.Count++
	if size == UnknownLength {
		dst.Unsized++
		return
	}
	dst.Size += size
}
