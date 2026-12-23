// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
)

// Figures is what one reader reports for one path. Every reader of the
// path, read at the same inventory, gives the same figures, a null apart
// from a 0; nil is no figures at all, a null subtree or no row.
type Figures struct {
	Files, Size, Allocated *int64
	Unsized, Unmeasured    int64
}

// OfMeasure is the figures of a measure.
func OfMeasure(m apiv1.Measure) *Figures {
	return &Figures{m.FileCount, m.SizeBytes, m.AllocatedBytes, m.UnsizedFiles, m.UnmeasuredEntries}
}

// OfFacts is the figures of a subtree's facts, nil for nil.
func OfFacts(s *apiv1.SubtreeFacts) *Figures {
	if s == nil {
		return nil
	}
	return &Figures{&s.FileCount, s.SizeBytes, s.AllocatedBytes, s.UnsizedFiles, s.UnmeasuredEntries}
}

// ParentOf is the folder or key prefix directly above path.
func ParentOf(path string) string {
	trimmed := strings.TrimSuffix(path, "/")
	end := strings.LastIndex(trimmed, "/")
	switch {
	case end < 0:
		return ""
	case trimmed != path:
		return path[:end+1]
	}
	return path[:end]
}

// String names each figure, "no figures" for nil.
func (f *Figures) String() string {
	if f == nil {
		return "no figures"
	}
	text := func(value *int64) string {
		if value == nil {
			return "null"
		}
		return strconv.FormatInt(*value, 10)
	}
	return fmt.Sprintf("files=%s size=%s allocated=%s unsized=%d unmeasured=%d",
		text(f.Files), text(f.Size), text(f.Allocated), f.Unsized, f.Unmeasured)
}
