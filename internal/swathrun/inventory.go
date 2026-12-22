// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathrun holds the swath evidence types: what internal/swathlist
// and internal/service read from a run folder's report, progress file and
// manifest into storage's listing outcome. It owns no lifecycle:
// storage.InventoryLister creates, supervises, settles, cancels and resumes
// an inventory, with the seven statuses of storage.InventoryStatus.
//
// Nothing here opens a database, a file descriptor or a process.
package swathrun

import "time"

// Outcome is an attempt's outcome in swath's vocabulary: its report's
// outcome class, cause and resumable flag. internal/swathlist reads it from
// a run folder, and internal/service maps it to storage.ListingOutcome.
type Outcome struct {
	Class     string `json:"class"`
	Cause     string `json:"cause,omitempty"`
	Resumable bool   `json:"resumable"`

	// OutputOwned is true when swath stopped because another process owns
	// the run folder; swath's report gives it no cause of its own, so the
	// Workspace that reads the report decides it.
	OutputOwned bool `json:"output_owned,omitempty"`

	// Message is swath's error message, if any.
	Message string `json:"message,omitempty"`
}

// RecordableTime reports whether a time taken from a dataset's manifest can
// be recorded: the record keeps times to the microsecond as RFC 3339 text,
// which carries only the years 1 to 9999 in UTC, and reads the zero time as
// absent. A manifest time outside those years, or one the cut to the
// microsecond leaves at the zero time, is read as absent.
func RecordableTime(value time.Time) bool {
	year := value.UTC().Year()
	return !value.Truncate(time.Microsecond).IsZero() && year >= 1 && year <= 9999
}
