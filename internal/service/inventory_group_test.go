// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestQueryGroupsFromSelectedInventory(t *testing.T) {
	ctx := t.Context()
	record := newWiredRecord(t)
	backend := record.backend
	handler := record.Handler
	bucket := func(name string) extid.StorageID {
		id, err := extid.Parse(record.AddGCSBucket(t, name))
		if err != nil {
			t.Fatal(err)
		}
		return extid.StorageID{ID: id}
	}
	selected := bucket("fixture-gcs")
	other := bucket("other-bucket")
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	register := func(id extid.StorageID, path, value string) {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"team": &value}), Refresh: new(false)}
		response, err := client.RegisterPathWithResponse(ctx, id.String(), request)
		if err != nil || (response.JSON201 == nil && response.JSON200 == nil) {
			t.Fatalf("registerPath %s = %v %s", path, err, response.Body)
		}
	}
	register(selected, "", "keep")
	register(selected, "bulk/", "child")
	register(other, "other", "elsewhere")

	location := swathtest.Dataset(t, swathtest.GCSObjects)
	seedGroupInventory(t, backend, selected, location)

	query := func(values string) apiv1.PathGroup {
		body := fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q,%q],"query":"direct:team:%s"}}`, selected.String(), other.String(), values)
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/paths/query", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		var result apiv1.PathQueryResult
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &result) != nil {
			t.Fatalf("query = %d %s", resp.Code, resp.Body)
		}
		return result.Groups["team"]
	}
	expected := swathtest.LoadExpectation(t, swathtest.GCSObjects)
	childFiles, childBytes := expected.PrefixTotals(t, "bulk/")
	group := query("keep")
	if group.Basis != "partition" || group.Overlaps || len(group.Storages) != 1 || group.Storages[0].StorageID != selected.String() || len(group.Values) != 1 {
		t.Fatalf("partition = %+v", group)
	}
	value := group.Values[0]
	// The root counts nulls/no-metadata, which has no time, so its newest is unknown.
	if value.FileCount == nil || *value.FileCount != expected.Rows-childFiles || value.SizeBytes == nil || *value.SizeBytes != expected.Bytes-childBytes || value.UnobservedCount != 0 || value.AllocatedBytes != nil || value.LastModifiedAt != nil || value.OldestObservedAt == nil {
		t.Fatalf("root without bulk/ = %+v", value)
	}
	group = query("elsewhere")
	if group.Basis != "subtree" || len(group.Storages) != 1 || group.Storages[0].StorageID != other.String() || group.Values[0].UnobservedCount != 1 {
		t.Fatalf("no match on selected inventory = %+v", group)
	}
	group = query("child,elsewhere")
	if group.Basis != "mixed" || group.Overlaps || len(group.Storages) != 2 || len(group.Values) == 0 || group.Values[0].SizeBytes == nil || *group.Values[0].SizeBytes != childBytes {
		t.Fatalf("mixed = %+v", group)
	}
}

// seedGroupInventory records the listing at location for selected and
// puts it in use, and for a Bucket counts its stored totals.
func seedGroupInventory(t *testing.T, backend server.Backend, selected extid.StorageID, location string) {
	t.Helper()
	swathtest.SeedGroupInventory(t, backend, selected, location, checkInventory, func(ctx context.Context, binding storage.RefreshBinding, loc string) (storage.ImportedListing, error) {
		reads := listingread.New(nil, listingread.Options{})
		defer func() { _ = reads.Close() }()
		return readListing(ctx, reads, binding, loc)
	})
}

func TestQueryGroupsFilesystemSizes(t *testing.T) {
	ctx := t.Context()
	opened := openV1Record(t)
	created, root := opened.InventoryFilesystem(t)
	if _, err := opened.Register(ctx, created.ID, apiv1.CreatePathRequest{Path: "a.txt", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created)

	seedGroupInventory(t, opened.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	record := wiredRecord{Wired: swathtest.Wired{Handler: NewAPIHandler(opened.backend)}}
	status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q],"under_path":"a.txt"},"group_by":["team"]}`, id.String()))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	group := body["groups"].(map[string]any)["team"].(map[string]any)
	values := group["values"].([]any)
	if len(values) != 1 {
		t.Fatalf("group = %v", group)
	}
	// A Filesystem with an inventory in use is partitioned from it: a.txt,
	// registered without a reading, adds what the inventory lists.
	value := values[0].(map[string]any)
	if group["basis"] != "partition" || value["file_count"] != float64(1) || value["size_bytes"] != float64(5) || value["allocated_bytes"] != float64(4096) || value["unobserved_count"] != float64(0) {
		t.Fatalf("a.txt = %v in %v", value, group)
	}
}

// A group read from an inventory that left something out carries the
// truncation mark the usage report of the same path carries, though every
// entry the listing holds was read.
func TestQueryGroupsFromATruncatedInventoryAreTruncated(t *testing.T) {
	record := newWiredRecord(t)
	bucket := record.AddGCSBucket(t, "fixture-gcs")
	typed, err := extid.Parse(bucket)
	if err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: typed}
	status, body := record.Call(t, "POST", "/api/v1/storage/"+bucket+"/paths", `{"path":"","tags":{"team":"keep"},"refresh":false}`)
	if status != 201 && status != 200 {
		t.Fatalf("registerPath = %d %v", status, body)
	}

	excluded := swathtest.GCSListing(t)
	swathtest.EditManifest(t, excluded, func(manifest map[string]any) {
		swathtest.Extension(manifest)["coverage"].(map[string]any)["exclusions"] = []any{"*.tmp"}
	})
	seedGroupInventory(t, record.backend, id, excluded)

	status, body = record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q]}}`, bucket))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	group := body["groups"].(map[string]any)["team"].(map[string]any)
	values := group["values"].([]any)
	if group["basis"] != "partition" || len(values) != 1 {
		t.Fatalf("group = %v", group)
	}
	value := values[0].(map[string]any)
	if value["file_count"] == nil || value["truncated_count"] != float64(1) {
		t.Fatalf("value = %v, want truncated_count 1", value)
	}
}

// The listing has no row for a Filesystem root's own entry, so the root
// owner's grouped allocation leaves it out and counts it, as its
// usage report's does, while a child owner keeps its measured allocation.
func TestQueryGroupsFilesystemRootAllocationIsUnknown(t *testing.T) {
	ctx := t.Context()
	opened := openV1Record(t)
	created, root := opened.InventoryFilesystem(t)
	for path, team := range map[string]string{"": "root", "a.txt": "file"} {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"team": &team}), Refresh: new(false)}
		if _, err := opened.Register(ctx, created.ID, request); err != nil {
			t.Fatal(err)
		}
	}
	id := swathtest.StorageIDOf(t, created)

	seedGroupInventory(t, opened.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	record := wiredRecord{Wired: swathtest.Wired{Handler: NewAPIHandler(opened.backend)}}
	status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q]},"group_by":["team"]}`, id.String()))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}

	values := map[any]map[string]any{}
	for _, value := range body["groups"].(map[string]any)["team"].(map[string]any)["values"].([]any) {
		value := value.(map[string]any)
		values[value["value"]] = value
	}
	if file := values["file"]; file == nil || file["allocated_bytes"] != float64(4096) {
		t.Fatalf("a.txt = %v", file)
	}
	rootValue := values["root"]
	if rootValue == nil || rootValue["file_count"] == nil {
		t.Fatalf("root = %v", rootValue)
	}
	if allocated, ok := rootValue["allocated_bytes"]; !ok || allocated == nil || rootValue["unmeasured_entries"] != float64(1) {
		t.Fatalf("root allocated_bytes = %v (present %t), unmeasured %v, want the known part and the root left out", allocated, ok, rootValue["unmeasured_entries"])
	}
}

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
