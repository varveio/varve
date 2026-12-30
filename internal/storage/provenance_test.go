// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "testing"

func TestProvenanceCanEstablishAbsence(t *testing.T) {
	for _, tc := range []struct {
		name string
		prov Provenance
		want bool
	}{
		{"listing with listing times", Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisListing}, true},
		{"listing with stated time", Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisStated}, false},
		{"listing with unknown time", Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisUnknown}, false},
		{"listing with report format fails validation", Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisListing, ReportFormat: "s3-inventory"}, false},
		{"store report with report time", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisReport, ReportFormat: "s3-inventory"}, true},
		{"store report with unknown format fails validation", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisReport, ReportFormat: "third-party"}, false},
		{"store report without format fails validation", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisReport}, false},
		{"store report with stated time", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisStated, ReportFormat: "s3-inventory"}, false},
		{"store report with unknown time", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisUnknown, ReportFormat: "s3-inventory"}, false},
		{"store report with listing time", Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisListing, ReportFormat: "s3-inventory"}, false},
		{"external with stated time", Provenance{Kind: ProvenanceExternal, TimeBasis: TimeBasisStated}, false},
		{"external with unknown time", Provenance{Kind: ProvenanceExternal, TimeBasis: TimeBasisUnknown}, false},
		{"external with report time", Provenance{Kind: ProvenanceExternal, TimeBasis: TimeBasisReport}, false},
		{"external with listing time", Provenance{Kind: ProvenanceExternal, TimeBasis: TimeBasisListing}, false},
		{"empty provenance", Provenance{TimeBasis: TimeBasisListing}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prov.CanEstablishAbsence(); got != tc.want {
				t.Errorf("%+v.CanEstablishAbsence() = %t, want %t", tc.prov, got, tc.want)
			}
		})
	}
}

func TestNormalizeProvenance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		in     Provenance
		timed  bool
		want   Provenance
		wantOK bool
	}{
		{
			name:   "legacy timed listing",
			in:     Provenance{},
			timed:  true,
			want:   Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisListing},
			wantOK: true,
		},
		{
			name:   "legacy untimed listing",
			in:     Provenance{},
			timed:  false,
			want:   Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisUnknown},
			wantOK: true,
		},
		{
			name:   "legacy timed store report",
			in:     Provenance{ReportFormat: "s3-inventory"},
			timed:  true,
			want:   Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisReport, ReportFormat: "s3-inventory"},
			wantOK: true,
		},
		{
			name:   "legacy untimed store report",
			in:     Provenance{ReportFormat: "s3-inventory"},
			timed:  false,
			want:   Provenance{Kind: ProvenanceStoreReport, TimeBasis: TimeBasisUnknown, ReportFormat: "s3-inventory"},
			wantOK: true,
		},
		{
			name:   "legacy unrecognized report format fails closed",
			in:     Provenance{ReportFormat: "third-party"},
			timed:  true,
			wantOK: false,
		},
		{
			name:   "partial explicit provenance fails closed",
			in:     Provenance{Kind: ProvenanceListing},
			timed:  true,
			wantOK: false,
		},
		{
			name:   "partial explicit time basis fails closed",
			in:     Provenance{TimeBasis: TimeBasisListing},
			timed:  true,
			wantOK: false,
		},
		{
			name:   "contradictory listing with report format fails closed",
			in:     Provenance{Kind: ProvenanceListing, TimeBasis: TimeBasisListing, ReportFormat: "s3-inventory"},
			timed:  true,
			wantOK: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NormalizeProvenance(tc.in, tc.timed)
			if ok != tc.wantOK || got != tc.want {
				t.Errorf("NormalizeProvenance(%+v, %t) = (%+v, %t), want (%+v, %t)", tc.in, tc.timed, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}
