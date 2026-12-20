// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/pathsummary"
)

// summaryWire computes a summary over keys of one byte each and returns the
// report as the wire carries it.
func summaryWire(t *testing.T, keys ...string) map[string]json.RawMessage {
	t.Helper()
	summary, err := pathsummary.Compute(t.Context(), func(visit func(string, int64) error) error {
		for _, key := range keys {
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	body, err := json.Marshal(patternReport(summary))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestSummaryReportWire(t *testing.T) {
	days := []string{"ts/2026-01-01T00:00:00Z.json", "ts/2026-01-02T00:00:00Z.json", "ts/2026-01-03T00:00:00Z.json"}

	t.Run("uncovered folder", func(t *testing.T) {
		wire := summaryWire(t, append(days, "notes/readme")...)
		if got, want := string(wire["uncovered_branches"]), `[{"covered":{"allocated_bytes":null,"file_count":0,"size_bytes":0,"unmeasured_entries":0,"unsized_files":0},"name":"notes","subtree":{"allocated_bytes":null,"file_count":1,"size_bytes":1,"unmeasured_entries":0,"unsized_files":0},"unexplained_bytes":1}]`; got != want {
			t.Errorf("uncovered_branches = %s, want %s", got, want)
		}
		if got, want := string(wire["algorithm_version"]), `"sample-frozen-14"`; got != want {
			t.Errorf("algorithm_version = %s, want %s", got, want)
		}
		if got, want := string(wire["candidate_count"]), `1`; got != want {
			t.Errorf("candidate_count = %s, want %s", got, want)
		}

		var rows []struct {
			Fields []json.RawMessage `json:"fields"`
		}
		if err := json.Unmarshal(wire["rows"], &rows); err != nil || len(rows) != 1 || len(rows[0].Fields) != 1 {
			t.Fatalf("rows = %s, %v", wire["rows"], err)
		}
		want := `{"calendar_timestamp":false,"distinct":3,"distinct_more_than":null,"fixed_width":20,"max":"2026-01-03T00:00:00Z","min":"2026-01-01T00:00:00Z","missing_count":null,"name":null,"placeholder":1,"range_status":null,"same_as_field":null,"top_values":[{"file_count":1,"value":"2026-01-01T00:00:00Z"},{"file_count":1,"value":"2026-01-02T00:00:00Z"},{"file_count":1,"value":"2026-01-03T00:00:00Z"}],"type":"iso_timestamp","values":null}`
		if got := string(rows[0].Fields[0]); got != want {
			t.Errorf("field = %s\nwant %s", got, want)
		}
	})

	t.Run("no uncovered folder", func(t *testing.T) {
		wire := summaryWire(t, days...)
		for _, name := range []string{"uncovered_branches", "caps", "descriptor_files"} {
			if got := string(wire[name]); got != `[]` {
				t.Errorf("%s = %s, want []", name, got)
			}
		}
	})
}

func TestPatternFoldersPreservesSizeOrder(t *testing.T) {
	s := pathsummary.Summary{Folders: []pathsummary.NamedMeasure{
		{Name: "z", Measure: pathsummary.Measure{Count: 1, Size: 2}},
		{Name: "a", Measure: pathsummary.Measure{Count: 1, Size: 1}},
	}}
	folders := patternFolders(s)
	if len(folders) != 2 || folders[0].Name != "z" || folders[1].Name != "a" {
		t.Fatalf("folders = %+v", folders)
	}
}

// TestUncoveredBranchCoveredMeasure gives a Filesystem's uncovered folder
// the files the rows hold as a Measure: their length in size_bytes and
// their space on disk in allocated_bytes, which the folder's share is of.
func TestUncoveredBranchCoveredMeasure(t *testing.T) {
	summary, err := pathsummary.ComputeFilesystem(t.Context(), func(recount bool, visit func(string, int64, int64) error) (pathsummary.ScopeFigures, error) {
		var total pathsummary.Measure
		file := func(key string, allocated, length int64) error {
			if recount {
				total.Count++
				total.Size += allocated
				total.Entries++
				total.Length += length
			}
			return visit(key, allocated, length)
		}
		for day := 1; day <= 9; day++ {
			if err := file(fmt.Sprintf("ts/2026-01-0%dT00:00:00Z.json", day), 4096, 10); err != nil {
				return pathsummary.ScopeFigures{}, err
			}
		}
		if err := file("ts/notes", 8*4096, 3); err != nil {
			return pathsummary.ScopeFigures{}, err
		}
		if !recount {
			return pathsummary.ScopeFigures{}, nil
		}
		return pathsummary.ScopeFigures{
			Total:    total,
			Children: []pathsummary.ScopeFolder{{Label: "ts/", Measure: total}},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	report := patternReport(summary)
	if len(report.UncoveredBranches) != 1 {
		t.Fatalf("uncovered_branches = %+v", report.UncoveredBranches)
	}
	body, err := json.Marshal(report.UncoveredBranches[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"covered":{"allocated_bytes":36864,"file_count":9,"size_bytes":90,"unmeasured_entries":0,"unsized_files":0},"name":"ts","subtree":{"allocated_bytes":69632,"file_count":10,"size_bytes":93,"unmeasured_entries":0,"unsized_files":0},"unexplained_bytes":32768}`
	if got := string(body); got != want {
		t.Errorf("branch = %s\nwant %s", got, want)
	}
}

// A field of whole numbers carries its range status, and how many numbers
// it misses where that is known.
func TestPatternFieldCarriesMissingNumbers(t *testing.T) {
	seven := int64(7)
	for _, c := range []struct {
		st      pathsummary.FieldStatistics
		missing string
	}{
		{pathsummary.FieldStatistics{Distinct: 6, Range: "incomplete", Missing: &seven}, "7"},
		{pathsummary.FieldStatistics{MoreThan: 256, Range: "incomplete"}, "null"},
		{pathsummary.FieldStatistics{MoreThan: 256, Range: "unchecked"}, "null"},
	} {
		st := c.st
		field := patternField(pathsummary.Evidence{Type: "COUNTER", Complete: true, Min: "1", Max: "13", Statistics: &st})
		data, err := json.Marshal(field)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			RangeStatus  string          `json:"range_status"`
			MissingCount json.RawMessage `json:"missing_count"`
		}
		if err := json.Unmarshal(data, &got); err != nil || got.RangeStatus != c.st.Range || string(got.MissingCount) != c.missing {
			t.Errorf("%+v: %s", c.st, data)
		}
	}
}

// A zero-padded interior value can exceed the limit even when the
// smallest and largest spellings both fit.
func TestPatternFieldOverlongInterior(t *testing.T) {
	for _, width := range []int{pathsummary.TemplateValueBytes, pathsummary.TemplateValueBytes + 1} {
		middle := strings.Repeat("0", width-1) + "2"
		// Repeated values rank the long spelling outside the top five.
		keys := []string{"part-" + middle + ".bin"}
		for _, n := range []string{"01", "03", "04", "05", "06"} {
			keys = append(keys, "part-"+n+".bin", "part-"+n+".bin")
		}
		wire := summaryWire(t, keys...)
		var rows []struct {
			Fields []map[string]json.RawMessage `json:"fields"`
		}
		if err := json.Unmarshal(wire["rows"], &rows); err != nil || len(rows) != 1 || len(rows[0].Fields) != 1 {
			t.Fatalf("rows = %s, %v", wire["rows"], err)
		}
		field := rows[0].Fields[0]
		for name, want := range map[string]string{"min": `"01"`, "max": `"06"`, "range_status": `"complete"`, "missing_count": "0"} {
			if width > pathsummary.TemplateValueBytes {
				want = "null"
			}
			if got := string(field[name]); got != want {
				t.Errorf("%d bytes: %s = %s, want %s", width, name, got, want)
			}
		}
	}
}
