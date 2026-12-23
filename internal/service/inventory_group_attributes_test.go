// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// A group adds up the attributes of each matching path once, the nested
// one too, on the partition rule and on the record alone, which reads no
// inventory and so uses the subtree rule.
func TestGroupAttributesOnPartitionAndRecordAlone(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	typed, err := extid.Parse(bucket)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"path":"","tags":{"team":"keep"},"attributes":{"run.hours":2.5,"run.status":"OK"},"refresh":false}`,
		`{"path":"logs/","attributes":{"run.hours":4,"run.status":"FAILED"},"refresh":false}`,
		`{"path":"tmp/","attributes":{"run.hours":"n/a"},"refresh":false}`,
	} {
		if status, answer := record.Call(t, "POST", "/api/v1/storage/"+bucket+"/paths", body); status != 201 && status != 200 {
			t.Fatalf("registerPath %s = %d %v", body, status, answer)
		}
	}
	seedGroupInventory(t, record.backend, extid.StorageID{ID: typed}, swathtest.GCSListing(t))

	for figures, basis := range map[string]string{"all": "partition", "record": "subtree"} {
		status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"group_attributes":["run.hours","run.status"],"group_figures":%q,"filter":{"storage_ids":[%q]}}`, figures, bucket))
		if status != 200 {
			t.Fatalf("%s: query = %d %v", figures, status, body)
		}
		group := body["groups"].(map[string]any)["team"].(map[string]any)
		values := group["values"].([]any)
		if group["basis"] != basis || len(values) != 1 {
			t.Fatalf("%s: group = %v, want one value by %s", figures, group, basis)
		}
		attributes := values[0].(map[string]any)["attributes"].(map[string]any)
		hours := fmt.Sprint(attributes["run.hours"])
		statusFigures := fmt.Sprint(attributes["run.status"])
		if hours != "map[count:2 max:4 min:2.5 other_count:1 sum:6.5]" || statusFigures != "map[count:0 max:<nil> min:<nil> other_count:2 sum:<nil>]" {
			t.Errorf("%s: run.hours %s, run.status %s", figures, hours, statusFigures)
		}
	}
}

// The summary is the one value of a group that every matching path has,
// on the partition rule and on the record alone, whose paths here were
// never refreshed: every path has the team of the root, so the summary
// equals that value but for the value itself.
func TestSummaryIsTheOneValueOfAllPaths(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	typed, err := extid.Parse(bucket)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"path":"","tags":{"team":"keep"},"attributes":{"run.hours":2.5,"run.status":"OK"},"refresh":false}`,
		`{"path":"logs/","attributes":{"run.hours":4,"run.status":"FAILED"},"refresh":false}`,
		`{"path":"tmp/","attributes":{"run.hours":"n/a"},"refresh":false}`,
	} {
		if status, answer := record.Call(t, "POST", "/api/v1/storage/"+bucket+"/paths", body); status != 201 && status != 200 {
			t.Fatalf("registerPath %s = %d %v", body, status, answer)
		}
	}
	seedGroupInventory(t, record.backend, extid.StorageID{ID: typed}, swathtest.GCSListing(t))

	for _, figures := range []string{"all", "record"} {
		status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups","summary"],"group_by":["team"],"group_attributes":["run.hours","run.status"],"group_figures":%q,"filter":{"storage_ids":[%q]}}`, figures, bucket))
		if status != 200 {
			t.Fatalf("%s: query = %d %v", figures, status, body)
		}
		// The summary is the one value's figures, with its group's
		// storages.
		group := body["groups"].(map[string]any)["team"].(map[string]any)
		value := group["values"].([]any)[0].(map[string]any)
		delete(value, "value")
		value["basis"], value["storages"] = group["basis"], group["storages"]
		summary := body["summary"].(map[string]any)
		if fmt.Sprint(summary) != fmt.Sprint(value) || summary["path_count"] != float64(3) {
			t.Errorf("%s: summary %v, want %v", figures, summary, value)
		}
		if figures == "all" && (summary["file_count"] == nil || summary["estimated_storage_cost"] == nil) {
			t.Errorf("all: summary has no files or cost: %v", summary)
		}
	}
}
