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
	"github.com/varveio/varve/internal/swathtest"
)

// groupColumnsRecord has a pipeline's task in a Bucket without an
// inventory and its output in fixture-gcs, whose inventory is in the
// returned folder, with the registered path c/ under it, whose attribute
// role is y.
func groupColumnsRecord(t *testing.T) (wiredRecord, string) {
	t.Helper()
	record := newWiredRecord(t)
	inventoried := record.AddGCSBucket(t, "fixture-gcs")
	plain := record.AddGCSBucket(t, "plain-gcs")
	for bucket, kind := range map[string]string{inventoried: "output", plain: "task"} {
		body := fmt.Sprintf(`{"path":"","tags":{"pipeline":"p","kind":%q},"refresh":false}`, kind)
		if status, answer := record.Call(t, "POST", "/api/v1/storage/"+bucket+"/paths", body); status != 201 && status != 200 {
			t.Fatalf("registerPath %s = %d %v", body, status, answer)
		}
	}
	if status, answer := record.Call(t, "POST", "/api/v1/storage/"+inventoried+"/paths", `{"path":"c/","attributes":{"role":"y"},"refresh":false}`); status != 201 && status != 200 {
		t.Fatalf("register c/ = %d %v", status, answer)
	}
	typed, err := extid.Parse(inventoried)
	if err != nil {
		t.Fatal(err)
	}
	listing := swathtest.GCSListing(t)
	seedGroupInventory(t, record.backend, extid.StorageID{ID: typed}, listing)
	return record, listing
}

// A group under group_unfiltered_keys states the rule of its own storages:
// the inventoried storage of a path in the group of kind alone, and of c/
// inside it, which the filter does not match, does not make the group of
// pipeline, its columns or the summary partitioned, and a summary of no
// path names no storage.
func TestGroupBasisCountsItsOwnStorages(t *testing.T) {
	record, _ := groupColumnsRecord(t)
	query := func(body string) map[string]any {
		t.Helper()
		status, answer := record.Call(t, "POST", "/api/v1/paths/query", body)
		if status != 200 {
			t.Fatalf("query %s = %d %v", body, status, answer)
		}
		return answer
	}
	rule := func(group any) string {
		fields := group.(map[string]any)
		return fmt.Sprint(fields["basis"], " ", len(fields["storages"].([]any)))
	}

	body := query(`{"filter":{"query":"kind:task -@role:y"},"include":["groups","summary"],"group_by":["pipeline","kind"],"group_columns":"kind","group_unfiltered_keys":true}`)
	groups := body["groups"].(map[string]any)
	for name, group := range map[string]any{
		"pipeline":     groups["pipeline"],
		"kind":         groups["kind"],
		"summary":      body["summary"],
		"columns of p": swathtest.At(body, "groups.pipeline.values").([]any)[0].(map[string]any)["columns"],
	} {
		want := "subtree 1"
		if name == "kind" {
			want = "mixed 2"
		}
		if got := rule(group); got != want {
			t.Errorf("%s: basis and storages %s, want %s", name, got, want)
		}
	}

	none := query(`{"filter":{"query":"kind:none -@role:y"},"include":["summary","groups"],"group_by":["kind"],"group_unfiltered_keys":true}`)
	if got := rule(none["summary"]); got != "subtree 0" {
		t.Errorf("summary of no path: basis and storages %s, want subtree 0", got)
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
		status, body := record.Call(t, "POST", "/api/v1/paths/query", `{"filter":{"query":"kind:task"},"include":["groups"],"group_by":["pipeline"],"group_unfiltered_keys":true`+columns+`}`)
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
	status, body := record.Call(t, "POST", "/api/v1/paths/query", `{"include":["summary","groups"],"group_by":["pipeline"]}`)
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
