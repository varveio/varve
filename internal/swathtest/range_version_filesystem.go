// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// FigureOf is an observation's figure as text, but for when it was
// observed and where it came from.
func FigureOf(observation *storage.ObservationRecord) string {
	if observation == nil {
		return "never observed"
	}

	figure := fmt.Sprintf("%s %s links=%d", observation.Kind, observation.Coverage, observation.SymlinkCount)
	if stats := observation.Stats; stats != nil {
		figure += fmt.Sprintf(" files=%d size=%s allocated=%s newest=%s", stats.Count, Known(stats.SizeBytes), Known(stats.AllocatedBytes), KnownTime(stats.ModifiedAt))
	}
	if exact := observation.Exact; exact != nil {
		figure += fmt.Sprintf(" entry size=%s allocated=%s modified=%s", Known(exact.SizeBytes), Known(exact.AllocatedBytes), KnownTime(exact.ModifiedAt))
	}
	return figure
}

// UnreadOf is what an observation counts as left out, as text.
func UnreadOf(observation *storage.ObservationRecord) string {
	return fmt.Sprintf("refused=%d mounts=%d budget=%d io=%d", observation.PermissionDeniedCount, observation.NestedMountCount, observation.BudgetCount, observation.IOErrorCount)
}

// Known is the value as text, "unknown" for nil.
func Known(value *int64) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprint(*value)
}

// KnownTime is the time in RFC 3339 with nanoseconds, in UTC, "unknown"
// for nil.
func KnownTime(value *time.Time) string {
	if value == nil {
		return "unknown"
	}
	return value.UTC().Format(time.RFC3339Nano)
}

// Added are the files of after that before does not hold, and how many of
// them are manifests.
func Added(before, after map[string]bool) (files []string, manifests int) {
	for file := range after {
		if !before[file] {
			files = append(files, file)
			if filepath.Ext(file) == ".json" {
				manifests++
			}
		}
	}
	return files, manifests
}
