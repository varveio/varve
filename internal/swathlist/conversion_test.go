// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadListingAcceptsAndValidatesConversion(t *testing.T) {
	doc := ReportConversionListing("s3-inventory", "s3://inv/manifest.json", map[string]string{"s3_region": "us-east-1"})
	doc.Output = "inv_1"
	doc.Report = "inv_1.attempt-1.report.json"

	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ReadListing(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadListing valid conversion: %v", err)
	}
	if parsed.Conversion == nil || parsed.Conversion.Format != "s3-inventory" || parsed.Conversion.Source != "s3://inv/manifest.json" || parsed.Conversion.Options["s3_region"] != "us-east-1" {
		t.Fatalf("parsed conversion = %+v", parsed.Conversion)
	}

	for _, bad := range []string{
		`{"output":"a","report":"b","source":"s3://x","conversion":{"format":"s3-inventory","source":"s3://x/m.json"}}`,
		`{"output":"a","report":"b","resume":true,"conversion":{"format":"s3-inventory","source":"s3://x/m.json"}}`,
		`{"output":"a","report":"b","conversion":{"format":"","source":"s3://x/m.json"}}`,
		`{"output":"a","report":"b","conversion":{"format":"s3-inventory","source":""}}`,
	} {
		if _, err := ReadListing(strings.NewReader(bad)); err == nil {
			t.Errorf("ReadListing accepted invalid document: %s", bad)
		}
	}
}

func TestRunListingConversionEnforcesFailClosedPolicy(t *testing.T) {
	dir := t.TempDir()
	listing := ReportConversionListing("s3-inventory", "/tmp/local-manifest.json", nil)
	listing.Output = filepath.Join(dir, "out")
	listing.Report = filepath.Join(dir, "report.json")

	var lines, log bytes.Buffer
	exitCode := RunListing(context.Background(), listing, &lines, &log)
	if exitCode == 0 {
		t.Fatalf("expected non-zero exit for local path under fail-closed policy, got 0")
	}
	end, err := readEnd(&lines, false)
	if err != nil {
		t.Fatalf("readEnd: %v", err)
	}
	if end.Result.Resumable {
		t.Errorf("report conversion end marked Resumable=true")
	}
	if end.Result.Class == "ok" {
		t.Errorf("expected failure class, got ok")
	}
}

func TestDecodeReportEnvelopeAndReportManifest(t *testing.T) {
	envelope := `{"report_version":1,"kind":"s3-inventory","outcome":{"class":"fatal","cause":"access_denied","resumable":true,"error":"denied"}}`
	outcome, err := decodeReport([]byte(envelope), nil)
	if err != nil || outcome == nil {
		t.Fatalf("decodeReport = (%+v, %v)", outcome, err)
	}
	if outcome.Class != "fatal" || outcome.Cause != "access_denied" || outcome.Resumable {
		t.Fatalf("unexpected outcome = %+v (want non-resumable)", outcome)
	}

	reportAt := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	manifestJSON := `{
		"parts": [{"path": "data/part-00000.parquet", "rows": 5, "bytes": 120}],
		"extensions": {
			"swath": {
				"version": 1,
				"source": {"kind": "s3", "container": "archive", "uri": "s3://archive"},
				"scope": {"kind": "whole"},
				"origin": {"kind": "s3-inventory"},
				"source_time": {"basis": "report", "at": "` + reportAt.Format(time.RFC3339) + `"},
				"coverage": {"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": [], "filters": null}
			}
		}
	}`
	facts, _, err := decodeManifest([]byte(manifestJSON), nil, ListedSource{Kind: "s3", Container: "archive"}, "")
	if err != nil || facts == nil {
		t.Fatalf("decodeManifest = (%+v, %v)", facts, err)
	}
	if !facts.ReachedEnd || !facts.Complete || !facts.OfResource || !facts.Whole {
		t.Fatalf("report manifest facts = %+v, want ReachedEnd & Complete & OfResource & Whole", facts)
	}
	if !facts.ListingFinishedAt.Equal(reportAt) || facts.ListingStartedAt == nil || !facts.ListingStartedAt.Equal(reportAt) {
		t.Fatalf("report manifest times = (%v, %v), want %v", facts.ListingStartedAt, facts.ListingFinishedAt, reportAt)
	}

	// Unrecognized origin kind or non-report time basis must NOT mark ReachedEnd.
	for _, tc := range []struct {
		name  string
		kind  string
		basis string
	}{
		{"unrecognized origin kind", "custom-report", "report"},
		{"external listing origin", "listing", "report"},
		{"stated time basis", "s3-inventory", "stated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			badJSON := `{
				"parts": [{"path": "data/part-00000.parquet", "rows": 5, "bytes": 120}],
				"extensions": {
					"swath": {
						"version": 1,
						"source": {"kind": "s3", "container": "archive", "uri": "s3://archive"},
						"scope": {"kind": "whole"},
						"origin": {"kind": "` + tc.kind + `"},
						"source_time": {"basis": "` + tc.basis + `", "at": "` + reportAt.Format(time.RFC3339) + `"},
						"coverage": {"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": [], "filters": null}
					}
				}
			}`
			badFacts, _, err := decodeManifest([]byte(badJSON), nil, ListedSource{Kind: "s3", Container: "archive"}, "")
			if err != nil || badFacts == nil {
				t.Fatalf("decodeManifest = (%+v, %v)", badFacts, err)
			}
			if badFacts.ReachedEnd || badFacts.Complete {
				t.Fatalf("expected ReachedEnd=false for %s, got %+v", tc.name, badFacts)
			}
		})
	}
}
