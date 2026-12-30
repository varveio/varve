// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

func wantInvalidField(t *testing.T, body string, err error, wantField string) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
		t.Fatalf("decode %s: got %v, want INVALID_REQUEST", body, err)
	}
	gotField, _ := failure.Details()["field"].(string)
	if gotField != wantField {
		t.Fatalf("decode %s: field = %q, want %q (error %v)", body, gotField, wantField, err)
	}
}

func TestRequiredMembers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		target    any
		body      string
		wantField string
		wantErr   bool
	}{
		{"missing path", &CreatePathRequest{}, `{}`, "path", true},
		{"null path", &CreatePathRequest{}, `{"path":null}`, "path", true},
		{"root", &CreatePathRequest{}, `{"path":""}`, "", false},
		{"child", &CreatePathRequest{}, `{"path":"a/b"}`, "", false},
		{"missing items", &PathBatchRequest{}, `{}`, "items", true},
		{"null items", &PathBatchRequest{}, `{"items":null}`, "items", true},
		{"empty batch", &PathBatchRequest{}, `{"items":[]}`, "", false},
		{"missing item path", &PathBatchRequest{}, `{"items":[{}]}`, "items", true},
		{"null item path", &PathBatchRequest{}, `{"items":[{"path":null}]}`, "items", true},
		{"an item's tag that is a number", &PathBatchRequest{}, `{"items":[{"path":"a"},{"path":"b","tags":{"site":null,"team":5}}]}`, "items[1].tags.team", true},
		{"batch root", &PathBatchRequest{}, `{"items":[{"path":""}]}`, "", false},
		{"missing machine id", &PathQuery{}, `{"filter":{"machine":{}}}`, "filter.machine.id", true},
		{"null machine id", &PathQuery{}, `{"filter":{"machine":{"id":null}}}`, "filter.machine.id", true},
		{"machine id", &PathQuery{}, `{"filter":{"machine":{"id":""}}}`, "", false},
		{"null PathBatchRequest atomic", &PathBatchRequest{}, `{"items":[{"path":"a"}],"atomic":null}`, "atomic", true},
		{"PathBatchRequest atomic", &PathBatchRequest{}, `{"items":[{"path":"a"}],"atomic":true}`, "", false},
		{"null PathBatchRequest dry_run", &PathBatchRequest{}, `{"items":[{"path":"a"}],"dry_run":null}`, "dry_run", true},
		{"PathBatchRequest dry_run", &PathBatchRequest{}, `{"items":[{"path":"a"}],"dry_run":false}`, "", false},
		{"null PathQuery filter", &PathQuery{}, `{"filter":null}`, "filter", true},
		{"null PathQuery include", &PathQuery{}, `{"include":null}`, "include", true},
		{"PathQuery include", &PathQuery{}, `{"include":["items"]}`, "", false},
		{"null PathQuery sort", &PathQuery{}, `{"sort":null}`, "sort", true},
		{"PathQuery sort", &PathQuery{}, `{"sort":"path"}`, "", false},
		{"null PathQuery direction", &PathQuery{}, `{"direction":null}`, "direction", true},
		{"PathQuery direction", &PathQuery{}, `{"direction":"asc"}`, "", false},
		{"null PathQuery limit", &PathQuery{}, `{"limit":null}`, "limit", true},
		{"PathQuery limit", &PathQuery{}, `{"limit":5}`, "", false},
		{"null PathQuery cursor", &PathQuery{}, `{"cursor":null}`, "cursor", true},
		{"PathQuery cursor", &PathQuery{}, `{"cursor":"next"}`, "", false},
		{"null PathQuery group_by", &PathQuery{}, `{"group_by":null}`, "group_by", true},
		{"PathQuery group_by", &PathQuery{}, `{"group_by":["project"]}`, "", false},
		{"null PathQuery group_sort", &PathQuery{}, `{"group_sort":null}`, "group_sort", true},
		{"PathQuery group_sort", &PathQuery{}, `{"group_sort":"paths"}`, "", false},
		{"null PathQuery group_limit", &PathQuery{}, `{"group_limit":null}`, "group_limit", true},
		{"PathQuery group_limit", &PathQuery{}, `{"group_limit":3}`, "", false},
		{"null PathQuery facets", &PathQuery{}, `{"facets":null}`, "facets", true},
		{"PathQuery facets", &PathQuery{}, `{"include":["facets"],"facets":["format"],"facet_limit":25}`, "", false},
		{"null PathQuery facet_limit", &PathQuery{}, `{"facet_limit":null}`, "facet_limit", true},
		{"null PathPatch add_attributes", &PathPatch{}, `{"add_attributes":null}`, "add_attributes", true},
		{"null PathPatch remove_attribute_values", &PathPatch{}, `{"remove_attribute_values":null}`, "remove_attribute_values", true},
		{"PathPatch add_attributes null key", &PathPatch{}, `{"add_attributes":{"k":null}}`, "add_attributes.k", true},
		{"PathPatch add_attributes null element", &PathPatch{}, `{"add_attributes":{"k":[null]}}`, "add_attributes.k", true},
		{"PathPatch add_attributes non-string element", &PathPatch{}, `{"add_attributes":{"k":[1]}}`, "add_attributes.k", true},
		{"PathPatch remove_attribute_values non-array", &PathPatch{}, `{"remove_attribute_values":{"k":"a"}}`, "remove_attribute_values.k", true},
		{"PathPatch add_attributes and remove_attribute_values", &PathPatch{}, `{"add_attributes":{"a":["x","y"]},"remove_attribute_values":{"b":["z"]}}`, "", false},
		{"PathPatch attributes string set", &PathPatch{}, `{"attributes":{"formats":["bam","fastq"]}}`, "", false},
		{"null MachineScope path", &PathQuery{}, `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":null}}}`, "filter.machine.path", true},
		{"MachineScope path", &PathQuery{}, `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":"/work"}}}`, "", false},
		{"a removed filter member", &PathQuery{}, `{"filter":{"size_bytes":{"gte":1}}}`, "filter.size_bytes", true},
		{"unknown filter member", &PathQuery{}, `{"filter":{"extra":true}}`, "filter.extra", true},
		{"null refresh", &CreatePathRequest{}, `{"path":"a","refresh":null}`, "refresh", true},
		{"null pattern_counts", &AnalyzeInventoryRequest{}, `{"pattern_counts":null}`, "pattern_counts", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.body), tc.target)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("decode %s: got %v, want nil", tc.body, err)
				}
				return
			}
			wantInvalidField(t, tc.body, err, tc.wantField)
		})
	}
}

func TestPathQueryFilterMembers(t *testing.T) {
	for _, tc := range []struct {
		member string
		null   string
		value  string
	}{
		{"filter.storage_ids", `{"filter":{"storage_ids":null}}`, `{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"]}}`},
		{"filter.under_path", `{"filter":{"under_path":null}}`, `{"filter":{"under_path":""}}`},
		{"filter.machine", `{"filter":{"machine":null}}`, `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0"}}}`},
		{"filter.include_varve", `{"filter":{"include_varve":null}}`, `{"filter":{"include_varve":false}}`},
		{"filter.include_automatic", `{"filter":{"include_automatic":null}}`, `{"filter":{"include_automatic":true}}`},
		{"filter.query", `{"filter":{"query":null}}`, `{"filter":{"query":"project:atlas"}}`},
		{"filter.strictly_under", `{"filter":{"strictly_under":null}}`, `{"filter":{"strictly_under":true}}`},
	} {
		t.Run(tc.member, func(t *testing.T) {
			var query PathQuery
			wantInvalidField(t, tc.null, json.Unmarshal([]byte(tc.null), &query), tc.member)
			checkPathQueryFilterValue(t, tc.value)
		})
	}

	checkPathQueryFilterValue(t, `{}`)
	checkPathQueryFilterValue(t, `{"filter":{}}`)
}

func TestPathQueryTypeErrorFields(t *testing.T) {
	for _, tc := range []struct {
		field string
		body  string
	}{
		{"include", `{"include":[1]}`},
		{"filter.storage_ids", `{"filter":{"storage_ids":[1]}}`},
		{"filter.query", `{"filter":{"query":4}}`},
		{"filter.include_varve", `{"filter":{"include_varve":"yes"}}`},
		{"facets", `{"facets":[1]}`},
		{"facet_limit", `{"facet_limit":"50"}`},
	} {
		t.Run(tc.field, func(t *testing.T) {
			var query PathQuery
			wantInvalidField(t, tc.body, json.Unmarshal([]byte(tc.body), &query), tc.field)
		})
	}

	t.Run("nested array element member preserved", func(t *testing.T) {
		var add CreateStorageRequest
		body := `{"filesystem":{"path":"/mnt/a","boot_volume_group":{"firmlinks":[{"machine_path":123,"filesystem_path":"Users"}]}}}`
		wantInvalidField(t, body, json.Unmarshal([]byte(body), &add), "filesystem.boot_volume_group.firmlinks.0.machine_path")

		if got := trimElementIndex("items.0.path"); got != "items.0.path" {
			t.Errorf("trimElementIndex(items.0.path) = %q, want items.0.path", got)
		}
		if got := trimElementIndex("include.0"); got != "include" {
			t.Errorf("trimElementIndex(include.0) = %q, want include", got)
		}
	})
}

func checkPathQueryFilterValue(t *testing.T, body string) {
	t.Helper()
	var query PathQuery
	if err := json.Unmarshal([]byte(body), &query); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}

	encoded, err := json.Marshal(query)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != body {
		t.Errorf("decode %s: re-encoded as %s", body, encoded)
	}
}

func TestCreatePathRefresh(t *testing.T) {
	disabled, enabled := false, true
	for _, tc := range []struct {
		body string
		want *bool
	}{
		{`{"path":"a"}`, nil},
		{`{"path":"a","refresh":false}`, &disabled},
		{`{"path":"a","refresh":true}`, &enabled},
	} {
		var request CreatePathRequest
		if err := json.Unmarshal([]byte(tc.body), &request); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(request.Refresh, tc.want) {
			t.Errorf("decode %s: unexpected refresh value", tc.body)
		}
	}
}
