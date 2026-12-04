// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strconv"
	"strings"
)

// FormatCount writes an exact decimal count with commas between thousands.
func FormatCount(count int64) string {
	text := strconv.FormatInt(count, 10)
	digits := strings.TrimPrefix(text, "-")
	if len(digits) <= 3 {
		return text
	}

	var grouped strings.Builder
	grouped.WriteString(text[:len(text)-len(digits)])
	first := (len(digits)-1)%3 + 1
	grouped.WriteString(digits[:first])
	for i := first; i < len(digits); i += 3 {
		grouped.WriteByte(',')
		grouped.WriteString(digits[i : i+3])
	}

	return grouped.String()
}

// formatCountCell groups a count while preserving its lower-bound marker.
// Unknown or already formatted cells pass through unchanged.
func formatCountCell(value string) string {
	digits, bounded := strings.CutPrefix(value, "≥")
	count, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return value
	}

	return cellBound(FormatCount(count), bounded)
}
