// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/varveio/varve/internal/observation"
)

// ObservationDetails holds the non-default exclusion counts, subtree missing-
// measurement counters, and report provenance stored in paths.observation_details
// (SQL NULL when every field is zero, false, or nil). Shared by SQLite and
// PostgreSQL adapters.
type ObservationDetails struct {
	PermissionDeniedCount       int64  `json:"permission_denied_count,omitempty"`
	NestedMountCount            int64  `json:"nested_mount_count,omitempty"`
	SymlinkCount                int64  `json:"symlink_count,omitempty"`
	OverBudgetCount             int64  `json:"over_budget_count,omitempty"`
	IOErrorCount                int64  `json:"io_error_count,omitempty"`
	UnreadEntriesOnlyCount      *int64 `json:"unread_entries_only_count,omitempty"`
	SubtreeUnsizedFileCount     int64  `json:"subtree_unsized_file_count,omitempty"`
	SubtreeUnmeasuredEntryCount int64  `json:"subtree_unmeasured_entry_count,omitempty"`
	FromReport                  bool   `json:"from_report,omitempty"`
}

// IsZero reports whether every field of details holds its default value (0,
// false, or nil), in which case paths.observation_details is stored as SQL NULL.
func (details ObservationDetails) IsZero() bool {
	return details.PermissionDeniedCount == 0 &&
		details.NestedMountCount == 0 &&
		details.SymlinkCount == 0 &&
		details.OverBudgetCount == 0 &&
		details.IOErrorCount == 0 &&
		details.UnreadEntriesOnlyCount == nil &&
		details.SubtreeUnsizedFileCount == 0 &&
		details.SubtreeUnmeasuredEntryCount == 0 &&
		!details.FromReport
}

// Validate checks all observation_details invariants against the enclosing
// observation's coverage and whether a subtree summary is present.
func (details ObservationDetails) Validate(coverage observation.Coverage, hasSubtree bool) error {
	switch {
	case details.PermissionDeniedCount < 0:
		return errors.New("observation_details: permission_denied_count must be nonnegative")
	case details.NestedMountCount < 0:
		return errors.New("observation_details: nested_mount_count must be nonnegative")
	case details.SymlinkCount < 0:
		return errors.New("observation_details: symlink_count must be nonnegative")
	case details.OverBudgetCount < 0:
		return errors.New("observation_details: over_budget_count must be nonnegative")
	case details.IOErrorCount < 0:
		return errors.New("observation_details: io_error_count must be nonnegative")
	case details.SubtreeUnsizedFileCount < 0:
		return errors.New("observation_details: subtree_unsized_file_count must be nonnegative")
	case details.SubtreeUnmeasuredEntryCount < 0:
		return errors.New("observation_details: subtree_unmeasured_entry_count must be nonnegative")
	case !hasSubtree && (details.SubtreeUnsizedFileCount > 0 || details.SubtreeUnmeasuredEntryCount > 0):
		return errors.New("observation_details: subtree unsized/unmeasured counts require a subtree")
	case details.UnreadEntriesOnlyCount != nil && *details.UnreadEntriesOnlyCount < 1:
		return errors.New("observation_details: unread_entries_only_count must be positive")
	case details.UnreadEntriesOnlyCount != nil && coverage != observation.CoverageTruncated:
		return errors.New("observation_details: unread_entries_only_count requires truncated coverage")
	}
	return nil
}

// ObservationDetailsFromRecord extracts the ObservationDetails payload for
// record.
func ObservationDetailsFromRecord(record ObservationRecord) ObservationDetails {
	details := ObservationDetails{
		PermissionDeniedCount: record.PermissionDeniedCount,
		NestedMountCount:      record.NestedMountCount,
		SymlinkCount:          record.SymlinkCount,
		OverBudgetCount:       record.BudgetCount,
		IOErrorCount:          record.IOErrorCount,
		FromReport:            record.FromReport,
	}
	if record.UnreadEntriesOnly != nil {
		count := *record.UnreadEntriesOnly
		details.UnreadEntriesOnlyCount = &count
	}
	if record.Stats != nil {
		details.SubtreeUnsizedFileCount = record.Stats.UnsizedFiles
		details.SubtreeUnmeasuredEntryCount = record.Stats.UnmeasuredEntries
	}
	return details
}

// ApplyToRecord validates details against record's coverage and subtree
// presence, then populates the corresponding fields on record. A nil
// UnreadEntriesOnlyCount leaves record.UnreadEntriesOnly nil (never 0).
func (details ObservationDetails) ApplyToRecord(record *ObservationRecord) error {
	if record == nil {
		return errors.New("observation_details: nil ObservationRecord")
	}
	if err := details.Validate(record.Coverage, record.Stats != nil); err != nil {
		return err
	}
	record.PermissionDeniedCount = details.PermissionDeniedCount
	record.NestedMountCount = details.NestedMountCount
	record.SymlinkCount = details.SymlinkCount
	record.BudgetCount = details.OverBudgetCount
	record.IOErrorCount = details.IOErrorCount
	record.FromReport = details.FromReport
	if details.UnreadEntriesOnlyCount != nil {
		count := *details.UnreadEntriesOnlyCount
		record.UnreadEntriesOnly = &count
	} else {
		record.UnreadEntriesOnly = nil
	}
	if record.Stats != nil {
		record.Stats.UnsizedFiles = details.SubtreeUnsizedFileCount
		record.Stats.UnmeasuredEntries = details.SubtreeUnmeasuredEntryCount
	}
	return nil
}

// MarshalObservationDetails validates details against coverage and hasSubtree,
// returning nil (SQL NULL) when every field is zero/false/nil, or compact JSON
// with only non-default fields otherwise.
func MarshalObservationDetails(details ObservationDetails, coverage observation.Coverage, hasSubtree bool) ([]byte, error) {
	if err := details.Validate(coverage, hasSubtree); err != nil {
		return nil, err
	}
	if details.IsZero() {
		return nil, nil
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		return nil, fmt.Errorf("observation_details: marshal: %w", err)
	}
	return encoded, nil
}

// MarshalRecordObservationDetails validates and encodes record's details for
// storage in paths.observation_details, returning nil (SQL NULL) when every
// field is default.
func MarshalRecordObservationDetails(record ObservationRecord) ([]byte, error) {
	return MarshalObservationDetails(ObservationDetailsFromRecord(record), record.Coverage, record.Stats != nil)
}

// UnmarshalObservationDetails decodes a nullable paths.observation_details JSON
// payload and validates all invariants against coverage and hasSubtree. Empty or
// nil raw bytes decode to the zero ObservationDetails (with
// UnreadEntriesOnlyCount == nil, never 0).
func UnmarshalObservationDetails(raw []byte, coverage observation.Coverage, hasSubtree bool) (ObservationDetails, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ObservationDetails{}, nil
	}
	if trimmed[0] != '{' {
		return ObservationDetails{}, errors.New("observation_details: must be a JSON object")
	}

	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var details ObservationDetails
	if err := decoder.Decode(&details); err != nil {
		return ObservationDetails{}, fmt.Errorf("observation_details: decode: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return ObservationDetails{}, errors.New("observation_details: trailing JSON content")
	}
	if err := details.Validate(coverage, hasSubtree); err != nil {
		return ObservationDetails{}, err
	}
	return details, nil
}
