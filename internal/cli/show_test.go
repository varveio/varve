// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

func TestObservationFieldsGroupFileCount(t *testing.T) {
	for _, test := range []struct {
		coverage apiv1.Coverage
		want     string
	}{
		{apiv1.CoverageFull, "1,503"},
		{apiv1.CoverageTruncated, "at least 1,503"},
	} {
		observation := &apiv1.Observation{
			Kind:     apiv1.ObservedKindDirectory,
			Coverage: test.coverage,
			Subtree:  &apiv1.SubtreeFacts{FileCount: 1503},
		}

		got := ""
		for _, line := range observationFields(observation, false) {
			if line.label == "Files" {
				got = line.value
			}
		}
		if got != test.want {
			t.Errorf("%s: Files %q, want %q", test.coverage, got, test.want)
		}
	}
}

// TestObservationFieldsUnknownSize checks that a null size where there is
// something to size prints the line Size: with — and no at least,
// whatever the coverage (cli.yaml, show).
func TestObservationFieldsUnknownSize(t *testing.T) {
	for _, coverage := range []apiv1.Coverage{apiv1.CoverageFull, apiv1.CoverageTruncated} {
		observation := &apiv1.Observation{
			Kind:     apiv1.ObservedKindDirectory,
			Coverage: coverage,
			Subtree:  &apiv1.SubtreeFacts{FileCount: 86},
		}

		got := "no line"
		for _, line := range observationFields(observation, false) {
			if line.label == "Size" {
				got = line.value
			}
		}
		if got != unknownCell {
			t.Errorf("%s: Size %q, want %q", coverage, got, unknownCell)
		}
	}
}

// TestObservationFieldsLiveWrittenIntoAnInventory checks that a live figure
// a refresh wrote into an inventory, which names that inventory, reads as a
// live measurement, and one read from the inventory as read from it.
func TestObservationFieldsLiveWrittenIntoAnInventory(t *testing.T) {
	inventory := "inv_d6jf8q0fctc5g3p2m7k0"
	for _, test := range []struct {
		source apiv1.Source
		want   string
	}{
		{apiv1.SourceLive, "2026-11-29 10:00 UTC, live"},
		{apiv1.SourceInventory, "2026-11-29 10:00 UTC, inventory " + inventory},
	} {
		observation := &apiv1.Observation{
			ObservedAt:  apiv1.Timestamp{Time: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)},
			Source:      test.source,
			InventoryID: &inventory,
			Kind:        apiv1.ObservedKindDirectory,
			Coverage:    apiv1.CoverageFull,
			Subtree:     &apiv1.SubtreeFacts{FileCount: 1},
		}

		got := ""
		for _, line := range observationFields(observation, false) {
			if line.label == "Path measured" {
				got = line.value
			}
		}
		if got != test.want {
			t.Errorf("%s: Path measured %q, want %q", test.source, got, test.want)
		}
	}
}

// TestShowModified checks the timestamp as rendered for each coverage case.
func TestShowModified(t *testing.T) {
	modified := apiv1.Timestamp{Time: time.Date(2026, 11, 20, 9, 12, 0, 0, time.UTC)}
	for _, test := range []struct {
		name     string
		coverage apiv1.Coverage
		unread   *apiv1.UnreadEntriesOnly
		want     string
	}{
		{"truncated", apiv1.CoverageTruncated, nil, "Modified:  at least 2026-11-20 09:12 UTC"},
		{"full", apiv1.CoverageFull, nil, "Modified:  2026-11-20 09:12 UTC"},
		{"unread entries only", apiv1.CoverageTruncated, new(int64(1)), "Modified:  2026-11-20 09:12 UTC"},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := &apiv1.Observation{
				Kind:              apiv1.ObservedKindDirectory,
				Coverage:          test.coverage,
				UnreadEntriesOnly: test.unread,
				Subtree:           &apiv1.SubtreeFacts{LastModifiedAt: &modified},
			}

			for _, line := range observationFields(observation, false) {
				if line.label != "Modified" {
					continue
				}
				var output strings.Builder
				if err := writeFields(&output, []field{line}); err != nil {
					t.Fatal(err)
				}
				if got := output.String(); got != test.want+"\n" {
					t.Errorf("got %q, want %q", got, test.want+"\n")
				}
				return
			}
			t.Error("missing Modified line")
		})
	}
}
