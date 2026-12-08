// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"
)

func TestRequiredMembers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		target    any
		body      string
		wantError string
	}{
		{"missing path", &CreatePathRequest{}, `{}`, `missing required member "path"`},
		{"null path", &CreatePathRequest{}, `{"path":null}`, `required member "path" is null`},
		{"root", &CreatePathRequest{}, `{"path":""}`, ""},
		{"child", &CreatePathRequest{}, `{"path":"a/b"}`, ""},
		{"missing items", &PathBatchRequest{}, `{}`, `missing required member "items"`},
		{"null items", &PathBatchRequest{}, `{"items":null}`, `required member "items" is null`},
		{"empty batch", &PathBatchRequest{}, `{"items":[]}`, ""},
		{"missing item path", &PathBatchRequest{}, `{"items":[{}]}`, `missing required member "path"`},
		{"null item path", &PathBatchRequest{}, `{"items":[{"path":null}]}`, `required member "path" is null`},
		{"batch root", &PathBatchRequest{}, `{"items":[{"path":""}]}`, ""},
		{"missing machine id", &PathQuery{}, `{"filter":{"machine":{}}}`, `missing required member "id"`},
		{"null machine id", &PathQuery{}, `{"filter":{"machine":{"id":null}}}`, `required member "id" is null`},
		{"machine id", &PathQuery{}, `{"filter":{"machine":{"id":""}}}`, ""},
		{"null PathBatchRequest atomic", &PathBatchRequest{}, `{"items":[{"path":"a"}],"atomic":null}`, `member "atomic" is null`},
		{"PathBatchRequest atomic", &PathBatchRequest{}, `{"items":[{"path":"a"}],"atomic":true}`, ""},
		{"null PathBatchRequest dry_run", &PathBatchRequest{}, `{"items":[{"path":"a"}],"dry_run":null}`, `member "dry_run" is null`},
		{"PathBatchRequest dry_run", &PathBatchRequest{}, `{"items":[{"path":"a"}],"dry_run":false}`, ""},
		{"null PathQuery filter", &PathQuery{}, `{"filter":null}`, `member "filter" is null`},
		{"null PathQuery include", &PathQuery{}, `{"include":null}`, `member "include" is null`},
		{"PathQuery include", &PathQuery{}, `{"include":["items"]}`, ""},
		{"null PathQuery sort", &PathQuery{}, `{"sort":null}`, `member "sort" is null`},
		{"PathQuery sort", &PathQuery{}, `{"sort":"path"}`, ""},
		{"null PathQuery direction", &PathQuery{}, `{"direction":null}`, `member "direction" is null`},
		{"PathQuery direction", &PathQuery{}, `{"direction":"asc"}`, ""},
		{"null PathQuery limit", &PathQuery{}, `{"limit":null}`, `member "limit" is null`},
		{"PathQuery limit", &PathQuery{}, `{"limit":5}`, ""},
		{"null PathQuery cursor", &PathQuery{}, `{"cursor":null}`, `member "cursor" is null`},
		{"PathQuery cursor", &PathQuery{}, `{"cursor":"next"}`, ""},
		{"null PathQuery group_by", &PathQuery{}, `{"group_by":null}`, `member "group_by" is null`},
		{"PathQuery group_by", &PathQuery{}, `{"group_by":["project"]}`, ""},
		{"null PathQuery group_sort", &PathQuery{}, `{"group_sort":null}`, `member "group_sort" is null`},
		{"PathQuery group_sort", &PathQuery{}, `{"group_sort":"paths"}`, ""},
		{"null PathQuery group_limit", &PathQuery{}, `{"group_limit":null}`, `member "group_limit" is null`},
		{"PathQuery group_limit", &PathQuery{}, `{"group_limit":3}`, ""},
		{"null MachineScope path", &PathQuery{}, `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":null}}}`, `member "filter.machine.path" is null`},
		{"MachineScope path", &PathQuery{}, `{"filter":{"machine":{"id":"mch_d6jc2rofctc5g3p2m7f0","path":"/work"}}}`, ""},
		{"a removed filter member", &PathQuery{}, `{"filter":{"size_bytes":{"gte":1}}}`, `json: unknown field "size_bytes"`},
		{"unknown filter member", &PathQuery{}, `{"filter":{"extra":true}}`, `json: unknown field "extra"`},
		{"null refresh", &CreatePathRequest{}, `{"path":"a","refresh":null}`, `member "refresh" is null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := json.Unmarshal([]byte(tc.body), tc.target)
			if err == nil && tc.wantError != "" || err != nil && err.Error() != tc.wantError {
				t.Fatalf("decode %s: got %v, want %q", tc.body, err, tc.wantError)
			}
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
		{"filter.query", `{"filter":{"query":null}}`, `{"filter":{"query":"project:atlas"}}`},
		{"filter.strictly_under", `{"filter":{"strictly_under":null}}`, `{"filter":{"strictly_under":true}}`},
	} {
		t.Run(tc.member, func(t *testing.T) {
			var query PathQuery
			wantError := "member " + strconv.Quote(tc.member) + " is null"
			if err := json.Unmarshal([]byte(tc.null), &query); err == nil || err.Error() != wantError {
				t.Fatalf("decode %s: got %v, want %q", tc.null, err, wantError)
			}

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
	} {
		t.Run(tc.field, func(t *testing.T) {
			var query PathQuery
			err := json.Unmarshal([]byte(tc.body), &query)
			var wrongType *json.UnmarshalTypeError
			if !errors.As(err, &wrongType) {
				t.Fatalf("decode %s: got %v, want a type error", tc.body, err)
			}
			if wrongType.Field != tc.field {
				t.Errorf("type error field = %q, want %q", wrongType.Field, tc.field)
			}
		})
	}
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
