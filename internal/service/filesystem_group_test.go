// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// A Filesystem with an inventory in use is grouped from that inventory,
// each file once, under its nearest registered path: dir/ and dir/nested/,
// of other values, do not overlap. A filter counts every file inside a
// path it matches, dir/nested/ too, which it does not match.
func TestQueryGroupsFilesystemFromItsInventory(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t)
	for _, body := range []string{
		`{"path": "dir", "tags": {"team": "keep"}, "attributes": {"kind": "product"}, "refresh": false}`,
		`{"path": "dir/nested", "tags": {"team": "other"}, "attributes": {"kind": "asset"}, "refresh": false}`,
	} {
		if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/work/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", body, status, answer)
		}
	}
	if status, answer := record.PatchStorage(t, "work", fmt.Sprintf(`{"inventory_id": %q}`, inventory)); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}

	query := func(body string) map[string]any {
		t.Helper()
		status, answer := record.Call(t, http.MethodPost, "/api/v1/paths/query", body)
		if status != http.StatusOK {
			t.Fatalf("queryPaths %s = %d %v", body, status, answer)
		}
		return answer
	}
	answer := query(`{"include": ["groups"], "group_by": ["team"], "filter": {"query": "team:*"}}`)
	group := swathtest.At(answer, "groups.team").(map[string]any)
	files := map[string]any{}
	for _, value := range group["values"].([]any) {
		fields := value.(map[string]any)
		files[fmt.Sprint(fields["value"])] = fields["file_count"]
	}
	if group["basis"] != "partition" || group["overlaps"] != false || files["keep"] != float64(1) || files["other"] != float64(1) {
		t.Errorf("by team: %v", group)
	}

	answer = query(`{"include": ["summary"], "filter": {"query": "@kind:product"}}`)
	if summary := swathtest.At(answer, "summary").(map[string]any); summary["basis"] != "partition" || summary["file_count"] != float64(2) {
		t.Errorf("@kind:product: %v, want dir/'s 2 files", summary)
	}
	answer = query(`{"include": ["summary"], "filter": {"query": "@kind:product team:keep"}}`)
	if summary := swathtest.At(answer, "summary").(map[string]any); summary["file_count"] != float64(1) {
		t.Errorf("@kind:product team:keep: %v, want dir/b.txt alone", summary)
	}
}

// On a Filesystem, a key's unfiltered group counts a path inside a match
// once: dir/nested, which takes dir's team, counts in the summary inside
// dir, and in the group of team as a member of its own; and it counts in
// that group inside dir where only that group holds dir.
func TestFilesystemUnfilteredGroupsCountInsidePathsOnce(t *testing.T) {
	record, inventory, _ := inventoryInUseRecord(t)
	for _, body := range []string{
		`{"path": "dir", "tags": {"team": "keep"}, "attributes": {"kind": "product"}, "refresh": false}`,
		`{"path": "dir/nested", "attributes": {"kind": "asset"}, "refresh": false}`,
	} {
		if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/work/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", body, status, answer)
		}
	}
	if status, answer := record.PatchStorage(t, "work", fmt.Sprintf(`{"inventory_id": %q}`, inventory)); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	totals := func(query string) (any, map[string]any) {
		t.Helper()
		status, answer := record.Call(t, http.MethodPost, "/api/v1/paths/query", `{"include": ["groups", "summary"], "group_by": ["team"], "group_unfiltered_keys": true, "filter": {"query": "`+query+`"}}`)
		if status != http.StatusOK {
			t.Fatalf("queryPaths %s = %d %v", query, status, answer)
		}
		files := map[string]any{}
		for _, value := range swathtest.At(answer, "groups.team.values").([]any) {
			fields := value.(map[string]any)
			files[fmt.Sprint(fields["value"])] = fields["file_count"]
		}
		return swathtest.At(answer, "summary.file_count"), files
	}
	if summary, files := totals("direct:team:keep"); summary != float64(2) || files["keep"] != float64(2) {
		t.Errorf("direct:team:keep: summary %v, groups %v; want 2 and keep 2", summary, files)
	}
	if _, files := totals("@kind:product team:other"); files["keep"] != float64(2) {
		t.Errorf("@kind:product team:other: groups %v; want keep 2", files)
	}
}

// A path inside a match refreshed after the inventory's listing ended has
// no figure there, as a member would not: it is truncated, and adds
// nothing.
func TestFilesystemInsidePathMeasuredAfterTheInventory(t *testing.T) {
	record, inventory, root := inventoryInUseRecord(t)
	writeFile(t, filepath.Join(root, "other"), "The disk is not empty.")
	for _, body := range []string{
		`{"path": "dir", "attributes": {"kind": "product"}, "refresh": false}`,
		`{"path": "dir/nested", "attributes": {"kind": "asset"}, "refresh": false}`,
	} {
		if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/work/paths", body); status != http.StatusCreated {
			t.Fatalf("register %s = %d %v", body, status, answer)
		}
	}
	if status, answer := record.PatchStorage(t, "work", fmt.Sprintf(`{"inventory_id": %q}`, inventory)); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	if status, answer := record.Call(t, http.MethodPost, "/api/v1/storage/work/path/refresh?path=dir/nested", `{}`); status != http.StatusOK {
		t.Fatalf("refreshPath = %d %v", status, answer)
	}
	status, answer := record.Call(t, http.MethodPost, "/api/v1/paths/query", `{"include": ["summary"], "filter": {"query": "@kind:product"}}`)
	if status != http.StatusOK {
		t.Fatalf("queryPaths = %d %v", status, answer)
	}
	// The listing's coverage truncates dir too.
	if summary := swathtest.At(answer, "summary").(map[string]any); summary["file_count"] != float64(1) || summary["size_unknown_count"] != float64(1) || summary["truncated_count"] != float64(2) {
		t.Errorf("summary %v; want dir/b.txt alone, and dir/nested truncated with no figure", summary)
	}
}
