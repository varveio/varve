// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestQueryPathsGetAnswersAsTheBody asks each question both ways, in a
// queryPaths body and in the query string of GET /api/v1/paths: the two
// answers, a refusal included, are the same bytes, and the cursor of one
// form reads the next page in the other.
func TestQueryPathsGetAnswersAsTheBody(t *testing.T) {
	record := newQueryRecord(t)
	record.register(t, "work", "atlas", `,"tags":{"project":"atlas","area":"results"},"attributes":{"cpu-hours":3}`)
	record.register(t, "work", "atlas/runs", `,"tags":{"stage":"raw","area":"work"},"refresh":false`)
	record.register(t, "work", "atlas/runs/42", `,"refresh":false,"attributes":{"cpu-hours":5}`)
	record.register(t, "work", "vega", `,"tags":{"project":"vega"},"refresh":false`)
	storage := record.id.String()

	for _, test := range []struct {
		name, query, body string
		status            int
	}{
		{"nothing", "", `{}`, http.StatusOK},
		{"a filter", "storage_ids=" + storage + "&under_path=atlas&strictly_under=true&query=" + url.QueryEscape("stage:raw OR -project:*"), `{"filter":{"storage_ids":["` + storage + `"],"under_path":"atlas","strictly_under":true,"query":"stage:raw OR -project:*"}}`, http.StatusOK},
		{"the root", "under_path=", `{"filter":{"under_path":""}}`, http.StatusOK},
		{"sorted", "sort=path&direction=desc&limit=2", `{"sort":"path","direction":"desc","limit":2}`, http.StatusOK},
		{"one attribute", "item_attributes=cpu-hours&include=items&include=attribute_keys", `{"item_attributes":["cpu-hours"],"include":["items","attribute_keys"]}`, http.StatusOK},
		{"grouped", "include=groups&include=items&group_by=project&group_by=area&group_sort=paths&group_limit=5&group_attributes=cpu-hours&group_figures=record&group_unfiltered_keys=true", `{"include":["groups","items"],"group_by":["project","area"],"group_sort":"paths","group_limit":5,"group_attributes":["cpu-hours"],"group_figures":"record","group_unfiltered_keys":true}`, http.StatusOK},
		{"columns", "include=groups&group_by=project&group_columns=area", `{"include":["groups"],"group_by":["project"],"group_columns":"area"}`, http.StatusOK},
		{"Varve's own", "include_varve=true&limit=1", `{"filter":{"include_varve":true},"limit":1}`, http.StatusOK},
		{"an invalid query", "query=" + url.QueryEscape("project:("), `{"filter":{"query":"project:("}}`, http.StatusBadRequest},
		{"an unknown sort", "sort=Size", `{"sort":"Size"}`, http.StatusBadRequest},
		{"a sort by a tag", "sort=bogus", `{"sort":"bogus"}`, http.StatusOK},
		{"an unknown direction", "direction=sideways", `{"direction":"sideways"}`, http.StatusBadRequest},
		{"an unknown part", "include=bogus", `{"include":["bogus"]}`, http.StatusBadRequest},
		{"an unknown group sort", "include=groups&group_by=project&group_sort=bogus", `{"include":["groups"],"group_by":["project"],"group_sort":"bogus"}`, http.StatusBadRequest},
		{"unknown group figures", "include=groups&group_by=project&group_figures=bogus", `{"include":["groups"],"group_by":["project"],"group_figures":"bogus"}`, http.StatusBadRequest},
		{"an empty list", "storage_ids=", `{"filter":{"storage_ids":[]}}`, http.StatusBadRequest},
		{"no attributes", "item_attributes=&include=items", `{"item_attributes":[],"include":["items"]}`, http.StatusOK},
		{"no attributes without =", "item_attributes&include=items", `{"item_attributes":[],"include":["items"]}`, http.StatusOK},
		{"an empty attribute among others", "item_attributes=&item_attributes=cpu-hours", `{"item_attributes":["","cpu-hours"]}`, http.StatusBadRequest},
		{"a key with a comma", "include=groups&group_by=project,area", `{"include":["groups"],"group_by":["project,area"]}`, http.StatusBadRequest},
		{"parts with a comma", "include=items,groups", `{"include":["items,groups"]}`, http.StatusBadRequest},
		{"a key twice", "include=groups&group_by=project&group_by=project", `{"include":["groups"],"group_by":["project","project"]}`, http.StatusBadRequest},
		{"keys in order", "include=groups&group_by=area&group_by=project", `{"include":["groups"],"group_by":["area","project"]}`, http.StatusOK},
		{"a machine path alone", "machine_path=/srv", `{"filter":{"machine":{"id":"","path":"/srv"}}}`, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			postStatus, posted := record.call(t, http.MethodPost, "/api/v1/paths/query", test.body)
			getStatus, got := record.call(t, http.MethodGet, "/api/v1/paths?"+test.query, "")
			if postStatus != test.status || getStatus != postStatus || string(got) != string(posted) {
				t.Errorf("GET = %d %s\nPOST = %d %s", getStatus, got, postStatus, posted)
			}
		})
	}

	_, first := record.call(t, http.MethodGet, "/api/v1/paths?limit=1", "")
	var page struct {
		NextCursor *string `json:"next_cursor"`
	}
	if err := json.Unmarshal(first, &page); err != nil || page.NextCursor == nil {
		t.Fatalf("first page = %s", first)
	}
	getStatus, got := record.call(t, http.MethodGet, "/api/v1/paths?limit=1&cursor="+url.QueryEscape(*page.NextCursor), "")
	postStatus, posted := record.call(t, http.MethodPost, "/api/v1/paths/query", `{"limit":1,"cursor":"`+*page.NextCursor+`"}`)
	if getStatus != http.StatusOK || postStatus != http.StatusOK || string(got) != string(posted) {
		t.Errorf("second page: GET = %d %s\nPOST = %d %s", getStatus, got, postStatus, posted)
	}
}

// TestQueryPathsGetTakesNoOtherParameter refuses a parameter that is no
// member of the body, as every operation refuses one, and a body.
func TestQueryPathsGetTakesNoOtherParameter(t *testing.T) {
	record := newQueryRecord(t)
	status, answer := record.call(t, http.MethodGet, "/api/v1/paths?filter=x", "")
	if status != http.StatusBadRequest || !strings.Contains(string(answer), `"field":"filter"`) {
		t.Errorf("filter = %d %s", status, answer)
	}
	for _, query := range []string{"strictly_under=maybe", "include_varve=maybe", "limit=maybe", "limit=1&limit=2", "query=a&query=b"} {
		parameter, _, _ := strings.Cut(query, "=")
		status, answer = record.call(t, http.MethodGet, "/api/v1/paths?"+query, "")
		if status != http.StatusBadRequest || !strings.Contains(string(answer), `"field":"`+parameter+`"`) {
			t.Errorf("%s = %d %s, want a refusal naming the parameter", query, status, answer)
		}
	}
	status, answer = record.call(t, http.MethodGet, "/api/v1/paths", `{"limit":1}`)
	if status != http.StatusBadRequest {
		t.Errorf("a body = %d %s", status, answer)
	}
}
