// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// groupColumnsRecord has a pipeline's task in a Bucket without an
// inventory and its output in fixture-gcs, whose inventory is in the
// returned folder.
func groupColumnsRecord(t *testing.T) (wiredRecord, string) {
	t.Helper()
	record := newWiredRecord(t)
	inventoried := record.addGCSBucket(t, "fixture-gcs")
	plain := record.addGCSBucket(t, "plain-gcs")
	for bucket, kind := range map[string]string{inventoried: "output", plain: "task"} {
		body := fmt.Sprintf(`{"path":"","tags":{"pipeline":"p","kind":%q},"refresh":false}`, kind)
		if status, answer := record.call(t, "POST", "/api/v1/storage/"+bucket+"/paths", body); status != 201 && status != 200 {
			t.Fatalf("registerPath %s = %d %v", body, status, answer)
		}
	}
	typed, err := extid.Parse(inventoried)
	if err != nil {
		t.Fatal(err)
	}
	listing := gcsListing(t)
	seedGroupInventory(t, record.backend, extid.StorageID{ID: typed}, listing)
	return record, listing
}

// A group under group_unfiltered_keys states the rule of its own storages:
// the inventoried storage of a path in the group of kind alone does not
// make the group of pipeline partitioned.
func TestGroupBasisCountsItsOwnStorages(t *testing.T) {
	record, _ := groupColumnsRecord(t)
	status, body := record.call(t, "POST", "/api/v1/paths/query", `{"filter":{"query":"kind:task"},"include":["groups"],"group_by":["pipeline","kind"],"group_unfiltered_keys":true}`)
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	groups := body["groups"].(map[string]any)
	for key, want := range map[string]string{"pipeline": "subtree", "kind": "mixed"} {
		if got := groups[key].(map[string]any)["basis"]; got != want {
			t.Errorf("basis of %s = %v, want %s", key, got, want)
		}
	}
}

// A key of group_columns that group_by does not name keeps its condition
// of the filter under group_unfiltered_keys: the query reads the same
// storages, here no inventory, and has the same rows as without it.
func TestHiddenGroupColumnsReadNoOtherPaths(t *testing.T) {
	record, listing := groupColumnsRecord(t)
	if err := os.Rename(filepath.Join(listing, "manifest.json"), filepath.Join(listing, "manifest.json.moved")); err != nil {
		t.Fatal(err)
	}

	rows := map[string]any{}
	for _, columns := range []string{``, `,"group_columns":"kind"`} {
		status, body := record.call(t, "POST", "/api/v1/paths/query", `{"filter":{"query":"kind:task"},"include":["groups"],"group_by":["pipeline"],"group_unfiltered_keys":true`+columns+`}`)
		if status != 200 {
			t.Fatalf("query%s = %d %v", columns, status, body)
		}
		group := body["groups"].(map[string]any)["pipeline"].(map[string]any)
		for _, value := range group["values"].([]any) {
			delete(value.(map[string]any), "columns")
		}
		rows[columns] = group
	}
	if !reflect.DeepEqual(rows[``], rows[`,"group_columns":"kind"`]) {
		t.Errorf("rows differ:\n%v\n%v", rows[``], rows[`,"group_columns":"kind"`])
	}
}

// The summary states the rule each storage used and the prices beside its
// cost, as a group of every matching path does, and has no value.
func TestSummaryStatesItsStorages(t *testing.T) {
	record, _ := groupColumnsRecord(t)
	status, body := record.call(t, "POST", "/api/v1/paths/query", `{"include":["summary","groups"],"group_by":["pipeline"]}`)
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	summary := body["summary"].(map[string]any)
	group := body["groups"].(map[string]any)["pipeline"].(map[string]any)
	if summary["basis"] != "mixed" || !reflect.DeepEqual(summary["storages"], group["storages"]) || summary["estimated_storage_cost"] == nil {
		t.Errorf("summary = %v; the group of every path = %v", summary, group)
	}
	for _, member := range []string{"value", "columns"} {
		if _, found := summary[member]; found {
			t.Errorf("summary has %s: %v", member, summary)
		}
	}
}
