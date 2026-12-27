// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestObservationDetailsRoundTripAndInvariants(t *testing.T) {
	t.Run("all zero marshals to SQL NULL and unmarshals with nil unread_entries_only_count", func(t *testing.T) {
		raw, err := storage.MarshalObservationDetails(storage.ObservationDetails{}, observation.CoverageFull, false)
		if err != nil || raw != nil {
			t.Fatalf("MarshalObservationDetails(zero) = (%q, %v), want (nil, nil)", raw, err)
		}
		decoded, err := storage.UnmarshalObservationDetails(nil, observation.CoverageTruncated, true)
		if err != nil {
			t.Fatalf("UnmarshalObservationDetails(nil): %v", err)
		}
		if !decoded.IsZero() || decoded.UnreadEntriesOnlyCount != nil {
			t.Fatalf("decoded = %+v, want zero with UnreadEntriesOnlyCount=nil", decoded)
		}
	})

	t.Run("non-zero fields use exact JSON keys and round-trip", func(t *testing.T) {
		unread := int64(3)
		details := storage.ObservationDetails{
			PermissionDeniedCount:       1,
			NestedMountCount:            2,
			SymlinkCount:                4,
			OverBudgetCount:             5,
			IOErrorCount:                6,
			UnreadEntriesOnlyCount:      &unread,
			SubtreeUnsizedFileCount:     7,
			SubtreeUnmeasuredEntryCount: 8,
			FromReport:                  true,
		}
		raw, err := storage.MarshalObservationDetails(details, observation.CoverageTruncated, true)
		if err != nil {
			t.Fatalf("MarshalObservationDetails: %v", err)
		}
		wantJSON := `{"permission_denied_count":1,"nested_mount_count":2,"symlink_count":4,"over_budget_count":5,"io_error_count":6,"unread_entries_only_count":3,"subtree_unsized_file_count":7,"subtree_unmeasured_entry_count":8,"from_report":true}`
		if string(raw) != wantJSON {
			t.Fatalf("JSON = %s, want %s", raw, wantJSON)
		}
		decoded, err := storage.UnmarshalObservationDetails(raw, observation.CoverageTruncated, true)
		if err != nil {
			t.Fatalf("UnmarshalObservationDetails: %v", err)
		}
		if !reflect.DeepEqual(decoded, details) {
			t.Fatalf("decoded = %+v, want %+v", decoded, details)
		}

		// Record round-trip via ApplyToRecord and MarshalRecordObservationDetails.
		rec := storage.ObservationRecord{
			Kind:     observation.KindDirectory,
			Coverage: observation.CoverageTruncated,
			Stats:    &storage.StatsRecord{Count: 10},
		}
		if err := decoded.ApplyToRecord(&rec); err != nil {
			t.Fatalf("ApplyToRecord: %v", err)
		}
		raw2, err := storage.MarshalRecordObservationDetails(rec)
		if err != nil || string(raw2) != wantJSON {
			t.Fatalf("MarshalRecordObservationDetails = (%s, %v), want %s", raw2, err, wantJSON)
		}
	})

	t.Run("from_report alone omits unread_entries_only_count and decodes it as nil", func(t *testing.T) {
		raw, err := storage.MarshalObservationDetails(storage.ObservationDetails{FromReport: true}, observation.CoverageTruncated, false)
		if err != nil || string(raw) != `{"from_report":true}` {
			t.Fatalf("got (%s, %v), want {\"from_report\":true}", raw, err)
		}
		decoded, err := storage.UnmarshalObservationDetails(raw, observation.CoverageTruncated, false)
		if err != nil {
			t.Fatalf("UnmarshalObservationDetails: %v", err)
		}
		if !decoded.FromReport || decoded.UnreadEntriesOnlyCount != nil {
			t.Fatalf("decoded = %+v, want FromReport=true and UnreadEntriesOnlyCount=nil", decoded)
		}
	})

	t.Run("invalid invariants rejected", func(t *testing.T) {
		zero := int64(0)
		neg := int64(-1)
		pos := int64(2)
		badDetails := []struct {
			name       string
			details    storage.ObservationDetails
			coverage   observation.Coverage
			hasSubtree bool
		}{
			{"negative permission_denied", storage.ObservationDetails{PermissionDeniedCount: -1}, observation.CoverageFull, false},
			{"negative nested_mount", storage.ObservationDetails{NestedMountCount: -1}, observation.CoverageFull, false},
			{"negative symlink", storage.ObservationDetails{SymlinkCount: -1}, observation.CoverageFull, false},
			{"negative over_budget", storage.ObservationDetails{OverBudgetCount: -1}, observation.CoverageFull, false},
			{"negative io_error", storage.ObservationDetails{IOErrorCount: -1}, observation.CoverageFull, false},
			{"negative subtree_unsized", storage.ObservationDetails{SubtreeUnsizedFileCount: -1}, observation.CoverageFull, true},
			{"negative subtree_unmeasured", storage.ObservationDetails{SubtreeUnmeasuredEntryCount: -1}, observation.CoverageFull, true},
			{"subtree_unsized without subtree", storage.ObservationDetails{SubtreeUnsizedFileCount: 1}, observation.CoverageFull, false},
			{"subtree_unmeasured without subtree", storage.ObservationDetails{SubtreeUnmeasuredEntryCount: 1}, observation.CoverageFull, false},
			{"unread_entries_only zero", storage.ObservationDetails{UnreadEntriesOnlyCount: &zero}, observation.CoverageTruncated, false},
			{"unread_entries_only negative", storage.ObservationDetails{UnreadEntriesOnlyCount: &neg}, observation.CoverageTruncated, false},
			{"unread_entries_only with full coverage", storage.ObservationDetails{UnreadEntriesOnlyCount: &pos}, observation.CoverageFull, false},
		}
		for _, tc := range badDetails {
			if _, err := storage.MarshalObservationDetails(tc.details, tc.coverage, tc.hasSubtree); err == nil {
				t.Errorf("%s: MarshalObservationDetails succeeded, want error", tc.name)
			}
		}

		for _, raw := range []string{
			`[]`,
			`"str"`,
			`{"unknown_field":1}`,
			`{"from_report":true} {}`,
			`{"unread_entries_only_count":0}`,
			`{"permission_denied_count":-2}`,
		} {
			if _, err := storage.UnmarshalObservationDetails([]byte(raw), observation.CoverageTruncated, true); err == nil {
				t.Errorf("UnmarshalObservationDetails(%s) succeeded, want error", raw)
			}
		}
	})
}

func TestObservationCurrentThroughAndSettle(t *testing.T) {
	base := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	customThrough := base.Add(-24 * time.Hour)

	// CurrentThrough() returns persisted CurrentThroughAt when set, else ComputeCurrentThrough.
	withPersisted := storage.ObservationRecord{
		ObservedAt:       base,
		CurrentThroughAt: customThrough,
		FromReport:       true,
	}
	if got := withPersisted.CurrentThrough(); !got.Equal(customThrough) {
		t.Errorf("CurrentThrough (persisted) = %v, want %v", got, customThrough)
	}

	withoutPersisted := storage.ObservationRecord{
		ObservedAt: base,
		FromReport: true,
	}
	wantComputed := storage.ComputeCurrentThrough(base, true)
	if got := withoutPersisted.CurrentThrough(); !got.Equal(wantComputed) {
		t.Errorf("CurrentThrough (fallback) = %v, want %v", got, wantComputed)
	}

	// ShouldReplaceObservation uses persisted CurrentThrough when populated
	// (so a custom 24h lag beats a 36h-old live read, whereas the default 48h lag would not).
	liveAt := base.Add(-36 * time.Hour)
	existing := storage.ExistingObservation{
		ObservedAt:     &liveAt,
		CurrentThrough: &liveAt,
		Kind:           observation.KindPrefix,
		Coverage:       observation.CoverageFull,
		Source:         storage.ObservationSourceLive,
	}
	reportWithCustomThrough := storage.CandidateObservation{
		ObservedAt:     base,
		CurrentThrough: &customThrough,
		FromReport:     true,
		Kind:           observation.KindPrefix,
		Coverage:       observation.CoverageFull,
		Source:         storage.ObservationSourceInventory,
	}
	if !storage.ShouldReplaceObservation(existing, reportWithCustomThrough, storage.SettleOptions{}) {
		t.Error("expected candidate with persisted CurrentThrough=-24h to beat live observation at -36h")
	}

	reportFallback48h := storage.CandidateObservation{
		ObservedAt: base,
		FromReport: true,
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Source:     storage.ObservationSourceInventory,
	}
	if storage.ShouldReplaceObservation(existing, reportFallback48h, storage.SettleOptions{}) {
		t.Error("expected candidate falling back to 48h lag to lose to live observation at -36h")
	}
}
