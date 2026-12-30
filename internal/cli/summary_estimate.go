// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
)

// writeEstimate writes a summary whose rows are estimated from a sample
// (PathPatterns.estimate): each pattern with its estimated share of
// the files and no size, what they hold together, that whether they
// describe the path is not decided, and count, the command that counts
// them, where there is one. It never goes through the counted report, which
// prints every figure as a count. With lowerBound, the files and their size
// are at least those printed.
func writeEstimate(w io.Writer, source, label string, lowerBound, noHeader bool, count string, r *apiv1.PathPatterns) error {
	estimate := r.Estimate
	var lines []string
	if source != "" {
		lines = append(lines, source)
	}
	bound := ""
	if lowerBound {
		bound = "at least "
	}
	lines = append(lines, fmt.Sprintf("%s: %s%s files, %s%s. Patterns estimated from a sample of %s names; no file of a pattern was counted.",
		label, bound, FormatCount(*r.Subtree.FileCount), bound, sizeCell(r.Subtree.SizeBytes, false), FormatCount(estimate.LargestFileCount+estimate.UniformSampleSize)))
	if len(r.Rows) == 0 {
		lines = append(lines, "", "The sample shows no pattern.")
	} else {
		lines = append(lines, "")
		if !noHeader {
			lines = append(lines, "  FILES  PATTERN")
		}
		for _, row := range r.Rows {
			share := 0.0
			if row.EstimatedFileShare != nil {
				share = *row.EstimatedFileShare
			}
			lines = append(lines, fmt.Sprintf("  %6s  %s", estimatedShare(share), printablePath(row.Pattern)))
		}
		together := "Together about " + strings.TrimPrefix(estimatedShare(estimate.CoveredFileShare), "~")
		if strings.HasPrefix(together, "Together about <") {
			together = "Together under 1%"
		}
		lines = append(lines, "", fmt.Sprintf("%s of the files. No share of the bytes is estimated, so whether these patterns describe %s is not decided.", together, label))
	}
	if count != "" {
		lines = append(lines, "To count them exactly: "+count)
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// estimatedShare prints an estimated share of the files as about a whole
// percent, or below one percent.
func estimatedShare(share float64) string {
	switch percent := math.Round(share * 100); {
	case share > 0 && percent < 1:
		return "<1%"
	default:
		return fmt.Sprintf("~%.0f%%", percent)
	}
}
