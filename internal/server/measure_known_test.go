// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// TestMeasuresAddWhatIsKnown publishes each size as the sum of the values
// the listing records, with the counts of what it leaves out beside it, and
// a null size only where something was counted and none of it is known:
// in a usage report, a usage report's analysis and a path summary.
func TestMeasuresAddWhatIsKnown(t *testing.T) {
	type wire = map[string]any
	partial := wire{"file_count": 3, "size_bytes": 5, "allocated_bytes": 4096, "unsized_files": 1, "unmeasured_entries": 2}
	none := wire{"file_count": 1, "size_bytes": nil, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 1}
	lengths := wire{"file_count": 3, "size_bytes": 5, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 0}

	known := usage.Measure{Objects: 3, Bytes: 5, Unsized: 1, Allocation: usage.Allocation{Bytes: 4096, Known: 2, Missing: 2}}
	unknown := usage.Measure{Objects: 1, Unsized: 1, Allocation: usage.Allocation{Missing: 1}}
	analysis := usageAnalysisMeasures{filesystem: true}
	bucket := usageAnalysisMeasures{}
	for _, test := range []struct {
		name string
		got  any
		want wire
	}{
		{"usage", measureFromDomain(storage.SummaryMeasure{Files: 3, SizeBytes: 5, AllocatedBytes: new(int64(4096)), UnsizedFiles: 1, UnmeasuredEntries: 2}), partial},
		{"usage report of nothing known", measureFromDomain(storage.SummaryMeasure{Files: 1, UnsizedFiles: 1, UnmeasuredEntries: 1}), none},
		{"analysis", analysis.analysisMeasure(known), partial},
		{"analysis of nothing known", analysis.analysisMeasure(unknown), none},
		{"analysis of lengths alone", bucket.analysisMeasure(known), lengths},
		{"summary", patternMeasure(pathsummary.Measure{Count: 3, Size: 5, Unsized: 1}), lengths},
		{"summary of nothing known", patternMeasure(pathsummary.Measure{Count: 1, Unsized: 1}),
			wire{"file_count": 1, "size_bytes": nil, "allocated_bytes": nil, "unsized_files": 1, "unmeasured_entries": 0}},
	} {
		if !sameJSON(t, test.got, test.want) {
			t.Errorf("%s = %+v, want %v", test.name, test.got, test.want)
		}
	}
}

// TestUnpricedBytesAddWhatIsKnown publishes the known lengths of the
// unpriced objects, and null only where none of them has a known length.
func TestUnpricedBytesAddWhatIsKnown(t *testing.T) {
	some := objprice.Unpriced(1, 5).Plus(objprice.Unsized(1))
	if cost := usageCost(&some, 0); cost.UnpricedObjects != 2 || cost.UnpricedBytes == nil || *cost.UnpricedBytes != 5 {
		t.Errorf("one sized and one unsized object unpriced = %+v, want 2 objects and 5 bytes", cost)
	}
	none := objprice.Unsized(1)
	if cost := usageCost(&none, 0); cost.UnpricedObjects != 1 || cost.UnpricedBytes != nil {
		t.Errorf("one unsized object unpriced = %+v, want 1 object and null bytes", cost)
	}
}

// TestLargestFilesAbsentWhereNoLengthIsRecorded leaves the largest files
// out of an analysis of a listing that records no file's length, and gives
// an empty list where lengths are recorded and the filter keeps no file.
func TestLargestFilesAbsentWhereNoLengthIsRecorded(t *testing.T) {
	for _, test := range []struct {
		name   string
		result usage.Result
		want   bool
	}{
		{"no length recorded", usage.Result{Scoped: usage.Measure{Objects: 2, Unsized: 2}, Total: usage.Measure{Objects: 2, Unsized: 2}}, false},
		{"no file kept", usage.Result{Scoped: usage.Measure{Objects: 2, Bytes: 7, Unsized: 1}}, true},
		{"no file", usage.Result{}, true},
	} {
		asked := usageParts{apiv1.UsagePartLargestFiles: true}
		parts, _ := asked.fromDomain(storage.Summary{Panels: storage.UsagePanels{Result: test.result}}, false, nil)
		got := parts.LargestFiles
		if (got != nil) != test.want || got != nil && len(*got) != 0 {
			t.Errorf("%s: largest files = %v, want present %t and empty", test.name, got, test.want)
		}
	}
}
