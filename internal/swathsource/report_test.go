// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
)

func TestProvenanceOf(t *testing.T) {
	at := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	started := at.Add(-time.Minute)
	eventual := reader.ConsistencyEventual
	reportBasis := reader.SourceTimeReport
	statedBasis := reader.SourceTimeStated
	unknownBasis := reader.SourceTimeBasis("custom_basis")
	originJSON := func(kind string) json.RawMessage {
		return json.RawMessage(`{"kind":"` + kind + `"}`)
	}

	for _, tc := range []struct {
		name        string
		metadata    reader.Metadata
		want        storage.Provenance
		wantAbsence bool
		wantStart   *time.Time
		wantEnd     *time.Time
	}{
		{
			name: "direct listing with listing times",
			metadata: reader.Metadata{
				Coverage: &reader.Coverage{ListingStartedAt: &started, ListingFinishedAt: &at},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceListing,
				TimeBasis: storage.TimeBasisListing,
			},
			wantAbsence: true,
			wantStart:   &started,
			wantEnd:     &at,
		},
		{
			name: "direct listing without listing times",
			metadata: reader.Metadata{
				Coverage: &reader.Coverage{},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceListing,
				TimeBasis: storage.TimeBasisUnknown,
			},
		},
		{
			name: "s3-inventory store report with report time",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginS3Inventory),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisReport,
				ReportFormat: reader.OriginS3Inventory,
			},
			wantAbsence: true,
			wantStart:   &at,
			wantEnd:     &at,
		},
		{
			name: "s3-metadata store report with report time",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginS3Metadata),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisReport,
				ReportFormat: reader.OriginS3Metadata,
			},
			wantAbsence: true,
			wantStart:   &at,
			wantEnd:     &at,
		},
		{
			name: "gcs-inventory store report with report time",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginGCSInventory),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisReport,
				ReportFormat: reader.OriginGCSInventory,
			},
			wantAbsence: true,
			wantStart:   &at,
			wantEnd:     &at,
		},
		{
			name: "gcs-insights store report with report time",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginGCSInsights),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisReport,
				ReportFormat: reader.OriginGCSInsights,
			},
			wantAbsence: true,
			wantStart:   &at,
			wantEnd:     &at,
		},
		{
			name: "s3-inventory store report missing source_time cannot establish absence",
			metadata: reader.Metadata{
				Origin:   originJSON(reader.OriginS3Inventory),
				Coverage: &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisUnknown,
				ReportFormat: reader.OriginS3Inventory,
			},
		},
		{
			name: "s3-inventory store report with stated time cannot establish absence",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginS3Inventory),
				SourceTime: &reader.SourceTime{Basis: &statedBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:         storage.ProvenanceStoreReport,
				TimeBasis:    storage.TimeBasisStated,
				ReportFormat: reader.OriginS3Inventory,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "external listing with stated time never masquerades as store report",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginListing),
				SourceTime: &reader.SourceTime{Basis: &statedBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisStated,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "external listing even with report time basis never establishes absence",
			metadata: reader.Metadata{
				Origin:     originJSON(reader.OriginListing),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisReport,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "hdfs-fsimage without source_time is external and unknown",
			metadata: reader.Metadata{
				Origin: originJSON(reader.OriginHDFSImage),
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisUnknown,
			},
		},
		{
			name: "unknown origin with report time stays external and cannot establish absence",
			metadata: reader.Metadata{
				Origin:     originJSON("third-party"),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisReport,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "missing origin with report time stays external and cannot establish absence",
			metadata: reader.Metadata{
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisReport,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "unnamed origin with report time stays external and cannot establish absence",
			metadata: reader.Metadata{
				Origin:     json.RawMessage(`{}`),
				SourceTime: &reader.SourceTime{Basis: &reportBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisReport,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "unrecognized source_time basis is treated as stated",
			metadata: reader.Metadata{
				Origin:     originJSON("third-party"),
				SourceTime: &reader.SourceTime{Basis: &unknownBasis, At: &at},
				Coverage:   &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisStated,
			},
			wantStart: &at,
			wantEnd:   &at,
		},
		{
			name: "eventual consistency alone is external with unknown time",
			metadata: reader.Metadata{
				Coverage: &reader.Coverage{Consistency: &eventual},
			},
			want: storage.Provenance{
				Kind:      storage.ProvenanceExternal,
				TimeBasis: storage.TimeBasisUnknown,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ProvenanceOf(tc.metadata)
			if got != tc.want {
				t.Errorf("ProvenanceOf() = %+v, want %+v", got, tc.want)
			}
			if got.CanEstablishAbsence() != tc.wantAbsence {
				t.Errorf("ProvenanceOf().CanEstablishAbsence() = %t, want %t", got.CanEstablishAbsence(), tc.wantAbsence)
			}
			if rf := ReportFormat(tc.metadata); rf != tc.want.ReportFormat {
				t.Errorf("ReportFormat() = %q, want %q", rf, tc.want.ReportFormat)
			}
			gotStart, gotEnd := ReadTimes(tc.metadata)
			if !sameTimePtr(gotStart, tc.wantStart) || !sameTimePtr(gotEnd, tc.wantEnd) {
				t.Errorf("ReadTimes() = (%v, %v), want (%v, %v)", gotStart, gotEnd, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// TestOpenInventoryAbsenceAuthority verifies that OpenInventory promotes
// LookupUnknown to LookupAbsent for a complete store report with report time,
// while preserving LookupUnknown for external or stated-time datasets.
func TestOpenInventoryAbsenceAuthority(t *testing.T) {
	sourceDir := filepath.Join("..", "swathtest", "testdata", "s3-objects")
	reportedAt := "2026-11-20T12:00:00Z"

	for _, tc := range []struct {
		name       string
		edit       func(swath map[string]any)
		wantState  listing.LookupState
		wantSumEnd bool
	}{
		{
			name: "complete s3-inventory report with report time establishes absence",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["origin"] = map[string]any{"kind": reader.OriginS3Inventory}
				swath["source_time"] = map[string]any{"basis": string(reader.SourceTimeReport), "at": reportedAt}
			},
			wantState:  listing.LookupAbsent,
			wantSumEnd: true,
		},
		{
			name: "external listing with stated time does not promote LookupUnknown to LookupAbsent",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["origin"] = map[string]any{"kind": reader.OriginListing}
				swath["source_time"] = map[string]any{"basis": string(reader.SourceTimeStated), "at": reportedAt}
			},
			wantState:  listing.LookupUnknown,
			wantSumEnd: false,
		},
		{
			name: "s3-inventory with stated time does not promote LookupUnknown to LookupAbsent",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["origin"] = map[string]any{"kind": reader.OriginS3Inventory}
				swath["source_time"] = map[string]any{"basis": string(reader.SourceTimeStated), "at": reportedAt}
			},
			wantState:  listing.LookupUnknown,
			wantSumEnd: false,
		},
		{
			name: "s3-inventory without source_time does not promote LookupUnknown to LookupAbsent",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["origin"] = map[string]any{"kind": reader.OriginS3Inventory}
			},
			wantState:  listing.LookupUnknown,
			wantSumEnd: false,
		},
		{
			name: "unknown origin with report time does not promote LookupUnknown to LookupAbsent",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["origin"] = map[string]any{"kind": "third-party"}
				swath["source_time"] = map[string]any{"basis": string(reader.SourceTimeReport), "at": reportedAt}
			},
			wantState:  listing.LookupUnknown,
			wantSumEnd: false,
		},
		{
			name: "missing origin with report time does not promote LookupUnknown to LookupAbsent",
			edit: func(swath map[string]any) {
				cov := swath["coverage"].(map[string]any)
				delete(cov, "listing_started_at")
				delete(cov, "listing_finished_at")
				cov["consistency"] = "eventual"
				swath["source_time"] = map[string]any{"basis": string(reader.SourceTimeReport), "at": reportedAt}
			},
			wantState:  listing.LookupUnknown,
			wantSumEnd: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS(sourceDir)); err != nil {
				t.Fatal(err)
			}
			manifestPath := filepath.Join(dir, "manifest.json")
			raw, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			tc.edit(doc["extensions"].(map[string]any)["swath"].(map[string]any))
			updated, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(manifestPath, updated, 0o600); err != nil {
				t.Fatal(err)
			}

			dataset, err := reader.OpenDir(t.Context(), dir, seekparquet.OpenOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer dataset.Close()

			inv, err := OpenInventory(dataset)
			if err != nil {
				t.Fatal(err)
			}
			defer inv.Close()

			found, err := inv.Lookup(t.Context(), []byte("missing-key"))
			if err != nil {
				t.Fatal(err)
			}
			if found.State != tc.wantState {
				t.Errorf("Lookup(missing-key).State = %v, want %v", found.State, tc.wantState)
			}

			summaries, _, err := inv.Summarize(t.Context(), []listing.Target{{Key: []byte("missing-key")}}, listing.SummaryOptions{Kinds: []listing.Kind{listing.KindObject}})
			if err != nil {
				t.Fatal(err)
			}
			if len(summaries) != 1 || summaries[0].State != tc.wantState || summaries[0].Complete != tc.wantSumEnd {
				t.Errorf("Summarize(missing-key) = %+v, want State=%v Complete=%t", summaries, tc.wantState, tc.wantSumEnd)
			}
		})
	}
}

// The times of a report's evidence are the reader's own: changing them leaves
// the next answer's as they were.
func TestReportEvidenceTimesAreCopies(t *testing.T) {
	want := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	at := want
	inventory := openReport(emptyInventory{}, reader.Metadata{
		Origin:     json.RawMessage(`{"kind":"` + reader.OriginS3Inventory + `"}`),
		SourceTime: &reader.SourceTime{At: &at, Basis: new(reader.SourceTimeReport)},
		Coverage: &reader.Coverage{
			Complete: new(true), Unreadable: new(int64(0)), StopReason: new("end_of_scope"),
			Filters: []reader.Filter{}, Exclusions: []string{},
			Consistency: new(reader.ConsistencyEventual),
		},
	})
	for range 2 {
		found, err := inventory.Lookup(t.Context(), []byte("key"))
		if err != nil {
			t.Fatal(err)
		}
		if evidence := found.Evidence; evidence.Started == nil || evidence.Finished == nil || !evidence.Started.Equal(want) || !evidence.Finished.Equal(want) {
			t.Fatalf("evidence from %v to %v, want %v", evidence.Started, evidence.Finished, want)
		}
		*found.Evidence.Started, *found.Evidence.Finished = time.Time{}, time.Time{}
	}
}

// emptyInventory finds nothing at any key.
type emptyInventory struct{ Inventory }

func (emptyInventory) Lookup(context.Context, []byte) (listing.LookupResult, error) {
	return listing.LookupResult{}, nil
}
