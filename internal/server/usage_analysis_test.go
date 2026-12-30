// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	swathlisting "github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

// everyUsagePart asks a usage report for every part.
var everyUsagePart = []apiv1.UsagePart{
	apiv1.UsagePartPanelPath, apiv1.UsagePartUnfiltered, apiv1.UsagePartTimeline, apiv1.UsagePartAges,
	apiv1.UsagePartSizeBands, apiv1.UsagePartTypes, apiv1.UsagePartLargestFiles,
	apiv1.UsagePartLargestOnePercentSizeBytes, apiv1.UsagePartMedianBytes, apiv1.UsagePartDescribed,
	apiv1.UsagePartInspection, apiv1.UsagePartTags, apiv1.UsagePartHints, apiv1.UsagePartKinds, apiv1.UsagePartSpace,
}

func TestStorageUsageRouteDecodesPathAndQuery(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a %20b/plain": 5, "a %20b/file.txt": 10})
	path := "a %20b/"
	query := "-kind:* -team:* -ext:*"
	resolution := apiv1.GetUsageParamsResolution("day")
	sort := apiv1.UsageSortFiles
	params := &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path, Query: &query, Resolution: &resolution, Sort: &sort}
	response, err := client.GetUsageWithResponse(t.Context(), "archive", params)
	if err != nil || response.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", response, err)
	}
	got := response.JSON200
	if got.Path != path || got.Subtree.FileCount == nil || *got.Subtree.FileCount != 1 || *got.Subtree.SizeBytes != 5 ||
		got.Unfiltered == nil || got.Unfiltered.FileCount == nil || *got.Unfiltered.FileCount != 2 || *got.Unfiltered.SizeBytes != 15 || got.Timeline == nil || got.Timeline.Resolution != "day" {
		t.Fatalf("analysis = %s", response.Body)
	}

	query = "-kind:* -team:*"
	response, err = client.GetUsageWithResponse(t.Context(), "archive", params)
	if err != nil || response.JSON200 == nil || response.JSON200.Subtree.FileCount == nil || *response.JSON200.Subtree.FileCount != 2 {
		t.Fatalf("analysis with absent type = %v, %v", response, err)
	}
}

// TestUsageAnswersThePartsAskedFor reads one path with no part, an
// empty include, with and without =, and two parts, include once for
// each: the answer has the parts asked for, an estimate that cannot be
// worked out among them as an explicit null, and no other part.
func TestUsageAnswersThePartsAskedFor(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/b": 5, "a/c.txt": 10})

	for _, test := range []struct {
		query string
		want  []string
	}{
		{"path=a/", nil},
		{"path=a/&include=", nil},
		{"path=a/&include", nil},
		{"path=a/&include=tags&include=median_bytes&query=kind:none", []string{"tags", "median_bytes"}},
	} {
		response, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
			request.URL.RawQuery = test.query
			return nil
		})
		if err != nil || response.StatusCode() != http.StatusOK {
			t.Fatalf("%s: %v, %s", test.query, err, response.Body)
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(response.Body, &members); err != nil {
			t.Fatal(err)
		}
		for _, part := range everyUsagePart {
			_, got := members[string(part)]
			if got != slices.Contains(test.want, string(part)) {
				t.Errorf("%s: part %s present = %t", test.query, part, got)
			}
		}
		if test.want != nil && string(members["median_bytes"]) != "null" {
			t.Errorf("%s: median_bytes = %s, want null where no file is kept", test.query, members["median_bytes"])
		}
	}
}

// TestUsageRefusesPartsOfAnObject asks a Bucket object for the parts
// the engine counts nothing for: an object has no part, so each is
// INVALID_PATH.
func TestUsageRefusesPartsOfAnObject(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/b": 5})

	for _, part := range []apiv1.UsagePart{apiv1.UsagePartUnfiltered, apiv1.UsagePartSpace} {
		_, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: new("a/b"), Include: &[]apiv1.UsagePart{part}})
		wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	}
}

func TestStorageUsageRejectsInvalidAnalysisQuery(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, nil)

	for _, query := range []string{"sort=size_bytes", "sort=shown_bytes", "unknown=1", "from=2026-03-01T00:00:00Z", "name=x", "name_pattern=x", "type=txt", "include=scope", "include=names", "include=tags,top_percent_bytes", "include=tags,", "include=tags,,timeline", "include=tags,timeline", "include=tags&include=", "include=tags&include=scope", "resolution=decade", "tag=a=b", "size_band=empty", "extension=txt", "modified_at_gte=2026-03-01T00:00:00Z", "modified_at_lt=2026-03-01T00:00:00Z", "query=", "query=a&query=b", "query=a:b&tag=a=b"} {
		t.Run(query, func(t *testing.T) {
			_, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
				request.URL.RawQuery = query
				return nil
			})
			failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
			switch query {
			case "include=scope", "include=names", "include=tags,top_percent_bytes", "include=tags,", "include=tags,,timeline", "include=tags,timeline", "include=tags&include=", "include=tags&include=scope":
				// include is the parameter once per part: a comma is part
				// of the one part it names, and an empty part is none.
				wantFailureDetails(t, failure, map[string]any{"field": "include"})
			case "tag=a=b", "size_band=empty", "extension=txt", "modified_at_gte=2026-03-01T00:00:00Z", "modified_at_lt=2026-03-01T00:00:00Z", "query=a:b&tag=a=b":
				// query is the one filter: a parameter that names a tag, a
				// size, an extension or a time is unknown, beside query too.
				wantFailureDetails(t, failure, map[string]any{"field": strings.Split(strings.TrimPrefix(query, "query=a:b&"), "=")[0]})
			case "query=", "query=a&query=b":
				wantFailureDetails(t, failure, map[string]any{"field": "query"})
			case "sort=size_bytes":
				// A response's name is refused with the word to write.
				if want := "sort: size_bytes is the response's name; write file_size"; failure.Message() != want {
					t.Errorf("message %q, want %q", failure.Message(), want)
				}
			case "sort=shown_bytes":
				if want := "sort: shown_bytes is the response's name; write size"; failure.Message() != want {
					t.Errorf("message %q, want %q", failure.Message(), want)
				}
			}
		})
	}
	_, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
		request.Body = io.NopCloser(strings.NewReader("{}"))
		request.ContentLength = 2
		return nil
	})
	wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
}

func TestStorageUsageJoinsRegistrationsAndTags(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/one": 5, "a/two": 5, "a/three": 100, "a/c/d": 5})
	description, path, off := "Nested fixture", "a/", false
	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{
		Path: "a/c/", Description: wire.Of(description), Refresh: &off, Tags: wire.Of(map[string]*string{"kind": new("data=set")}),
	})
	if err != nil || response.StatusCode() >= 300 {
		t.Fatalf("register = %v, %v", response, err)
	}

	analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path})
	if err != nil || analysis.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", analysis, err)
	}
	body := analysis.JSON200
	got := body
	if got.Subtree.FileCount == nil || *got.Subtree.FileCount != 4 || *got.Subtree.SizeBytes != 115 || got.Direct.FileCount == nil || *got.Direct.FileCount != 3 || *got.Direct.SizeBytes != 110 ||
		len(got.Children) != 1 || got.Children[0].Path == nil || *got.Children[0].Path != "a/c/" ||
		len(got.Registered) != 1 || got.Registered[0].Path != "a/c/" || *got.Registered[0].Description != description ||
		got.Registered[0].Own.FileCount == nil || *got.Registered[0].Own.FileCount != 1 || *got.Registered[0].Own.SizeBytes != 5 ||
		body.Described == nil || body.Described.FileCount == nil || *body.Described.FileCount != 1 || *body.Described.SizeBytes != 5 {
		t.Fatalf("analysis = %s", analysis.Body)
	}
	if body.Tags == nil || len(*body.Tags) != 1 {
		t.Fatalf("tags = %+v", body.Tags)
	}
	tag := (*body.Tags)[0]
	if tag.Key != "kind" || tag.None.Subtree.FileCount == nil || *tag.None.Subtree.FileCount != 3 || *tag.None.Subtree.SizeBytes != 110 ||
		len(tag.Values) != 1 || tag.Values[0].Value != "data=set" || tag.Values[0].Subtree.FileCount == nil || *tag.Values[0].Subtree.FileCount != 1 || *tag.Values[0].Subtree.SizeBytes != 5 {
		t.Fatalf("tag = %+v", tag)
	}
}

func TestStorageUsageFiltersEveryPanelByTag(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/one": 5, "a/two": 5, "a/three": 100, "a/c/d": 5})
	path, off := "a/", false
	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{
		Path: "a/c/", Refresh: &off, Tags: wire.Of(map[string]*string{"kind": new("data=set")}),
	})
	if err != nil || response.StatusCode() >= 300 {
		t.Fatalf("register = %v, %v", response, err)
	}

	query := `kind:"data=set"`
	analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path, Query: &query})
	if err != nil || analysis.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", analysis, err)
	}
	body := analysis.JSON200
	if *body.PanelPath != path || body.Subtree.FileCount == nil || *body.Subtree.FileCount != 1 || *body.Subtree.SizeBytes != 5 ||
		body.Unfiltered.FileCount == nil || *body.Unfiltered.FileCount != 4 || *body.Unfiltered.SizeBytes != 115 || body.Direct.FileCount == nil || *body.Direct.FileCount != 0 {
		t.Fatalf("filtered analysis = %s", analysis.Body)
	}
	if body.Tags == nil || len(*body.Tags) != 1 || len((*body.Tags)[0].Values) != 1 ||
		body.LargestFiles == nil || len(*body.LargestFiles) != 1 || !sameJSON(t, (*body.LargestFiles)[0], map[string]any{
		"path": "a/c/d", "raw_key": nil, "display_name": "d", "size_bytes": 5, "allocated_bytes": nil, "last_modified_at": nil,
	}) ||
		body.Types == nil || len(body.Types.Top) != 1 ||
		body.MedianBytes == nil || *body.MedianBytes != 5 || body.LargestOnePercentSizeBytes == nil || *body.LargestOnePercentSizeBytes != 5 ||
		body.Timeline == nil || body.Timeline.UndatedCount != 1 {
		t.Fatalf("filtered panels = %s", analysis.Body)
	}

	query = `kind:"data=set" team:ana`
	analysis, err = client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path, Query: &query})
	if err != nil || analysis.JSON200 == nil || analysis.JSON200.Subtree.FileCount == nil || *analysis.JSON200.Subtree.FileCount != 0 {
		t.Fatalf("empty analysis = %v, %v", analysis, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(analysis.Body, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["median_bytes"]) != "null" || string(fields["largest_one_percent_size_bytes"]) != "null" {
		t.Fatalf("empty estimates = %s", analysis.Body)
	}
}

// TestUsageQueryEmptyExtensionMatchesNothing checks that ext:"" means the
// same at the top level as in a group: no file has an empty extension,
// and -ext:* is how to ask for a file with none.
func TestUsageQueryEmptyExtensionMatchesNothing(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/one.bam": 5, "a/noext": 7, "a/two.txt": 11})
	path := "a/"
	for query, want := range map[string]int64{
		`ext:""`:           0,
		`(ext:"")`:         0,
		`ext:bam,""`:       1,
		`(ext:bam,"")`:     1,
		`ext:"" -ext:*`:    0,
		`-ext:*`:           1,
		`-(ext:"")`:        3,
		`-ext:""`:          3,
		`-ext:"",bam`:      2,
		`ext:"" OR -ext:*`: 1,
	} {
		t.Run(query, func(t *testing.T) {
			analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &path, Query: &query})
			if err != nil || analysis.JSON200 == nil {
				t.Fatalf("usage report = %v, %v", analysis, err)
			}
			if got := analysis.JSON200.Subtree.FileCount; got == nil || *got != want {
				t.Fatalf("want file_count %d: %s", want, analysis.Body)
			}
		})
	}
}

func TestUsageAnalysisKeepsRequestedPathChildren(t *testing.T) {
	client, _, _, _ := memoryBucketClientWithClasses(t,
		map[string]int64{"data/deep/x/plain": 5, "data/deep/y/other": 10},
		map[string]string{"data/deep/x/plain": "STANDARD", "data/deep/y/other": "STANDARD"},
	)
	path := "data/"
	ordinary, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Path: &path})
	if err != nil || ordinary.JSON200 == nil {
		t.Fatalf("usage report = %v, %v", ordinary, err)
	}
	analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path})
	if err != nil || analysis.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", analysis, err)
	}

	want, got := ordinary.JSON200, analysis.JSON200
	if len(want.Children) != 1 || want.Children[0].Path == nil || *want.Children[0].Path != "data/deep/" ||
		len(got.Children) != 1 || got.Children[0].Path == nil || *got.Children[0].Path != *want.Children[0].Path ||
		got.Direct.FileCount == nil || *got.Direct.FileCount != 0 || analysis.JSON200.PanelPath == nil || *analysis.JSON200.PanelPath != "data/deep/" {
		t.Fatalf("analysis = %s, usage report = %s", analysis.Body, ordinary.Body)
	}
}

func TestUsageAnalysisInheritedTagKeepsFileUnregistered(t *testing.T) {
	client, _, _, _ := memoryBucketClientWithClasses(t,
		map[string]int64{"data/deep/plain": 12}, map[string]string{"data/deep/plain": "STANDARD"},
	)
	off := false
	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{
		Path: "", Refresh: &off, Tags: wire.Of(map[string]*string{"team": new("red")}), Description: wire.Of("Shared data"),
	})
	if err != nil || response.StatusCode() >= 300 {
		t.Fatalf("register = %v, %v", response, err)
	}
	path, query := "data/", "team:red"
	analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart, Path: &path, Query: &query})
	if err != nil || analysis.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", analysis, err)
	}
	got := analysis.JSON200
	if *analysis.JSON200.PanelPath != "data/deep/" || got.Subtree.FileCount == nil || *got.Subtree.FileCount != 1 || len(got.Registered) != 0 ||
		got.Unregistered.FileCount == nil || *got.Unregistered.FileCount != 1 || *got.Unregistered.SizeBytes != 12 ||
		got.Direct.FileCount == nil || *got.Direct.FileCount != 0 || len(got.Children) != 1 || got.Children[0].Path == nil || *got.Children[0].Path != "data/deep/" ||
		analysis.JSON200.Described == nil || analysis.JSON200.Described.FileCount == nil || *analysis.JSON200.Described.FileCount != 1 || *analysis.JSON200.Described.SizeBytes != 12 {
		t.Errorf("analysis = %s", analysis.Body)
	}
	if direct := analysis.JSON200.Direct.EstimatedStorageCost; direct == nil || direct.BillableBytes != 0 {
		t.Errorf("direct cost = %+v, want zero billable bytes", direct)
	}
}

func TestStorageUsageEstimatesEachFolderAndTagValue(t *testing.T) {
	client, _, _, _ := memoryBucketClientWithClasses(t,
		map[string]int64{"a/one": 100, "a/two": 4, "a/three": 1, "a/c/d": 10, "b/raw": 3, "marker/": 6},
		map[string]string{"a/one": "STANDARD", "a/two": "STANDARD", "a/three": "STANDARD", "a/c/d": "STANDARD_IA", "marker/": "STANDARD"},
	)
	off := false
	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{
		Path: "a/", Refresh: &off, Tags: wire.Of(map[string]*string{"kind": new("raw")}),
	})
	if err != nil || response.StatusCode() >= 300 {
		t.Fatalf("register = %v, %v", response, err)
	}
	analysis, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart})
	if err != nil || analysis.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", analysis, err)
	}
	body := analysis.JSON200
	// 105 bytes in STANDARD and 10 in STANDARD_IA, billed as its minimum
	// of 128 KiB, at the us-east-1 rates of 2026-11-24.
	check := func(name string, cost *apiv1.EstimatedStorageCost) {
		t.Helper()
		if cost == nil || cost.MonthlyUsd == nil || *cost.MonthlyUsd != "0.000002" ||
			cost.BillableBytes != 105+131072 || cost.ObjectsAtMinimum == nil || *cost.ObjectsAtMinimum != 1 || cost.UnpricedObjects != 0 {
			t.Fatalf("%s estimate = %+v", name, cost)
		}
	}
	check("a/", body.Children[0].EstimatedStorageCost)
	if body.Tags == nil || len(*body.Tags) != 1 || len((*body.Tags)[0].Values) != 1 || (*body.Tags)[0].Values[0].Value != "raw" {
		t.Fatalf("tags = %+v", body.Tags)
	}
	tag := (*body.Tags)[0]
	check("kind=raw", tag.Values[0].EstimatedStorageCost)

	type counters struct{ billable, unpricedObjects, unpricedBytes, minimum int64 }
	var folders, values counters
	add := func(into *counters, cost *apiv1.EstimatedStorageCost) {
		t.Helper()
		if cost == nil || cost.UnpricedBytes == nil || cost.ObjectsAtMinimum == nil {
			t.Fatalf("missing cost counters: %+v", cost)
		}
		into.billable += cost.BillableBytes
		into.unpricedObjects += cost.UnpricedObjects
		into.unpricedBytes += *cost.UnpricedBytes
		into.minimum += *cost.ObjectsAtMinimum
	}

	ordinary, err := client.GetUsageWithResponse(t.Context(), "archive", nil)
	if err != nil || ordinary.JSON200 == nil {
		t.Fatalf("usage report = %v, %v", ordinary, err)
	}
	if direct := ordinary.JSON200.Direct.EstimatedStorageCost; direct == nil || direct.BillableBytes != 6 ||
		ordinary.JSON200.Direct.FileCount == nil || *ordinary.JSON200.Direct.FileCount != 1 {
		t.Fatalf("direct cost = %+v", direct)
	}
	add(&folders, ordinary.JSON200.Direct.EstimatedStorageCost)
	for _, child := range ordinary.JSON200.Children {
		add(&folders, child.EstimatedStorageCost)
	}
	add(&values, tag.Values[0].EstimatedStorageCost)
	add(&values, tag.Other.EstimatedStorageCost)
	add(&values, tag.None.EstimatedStorageCost)

	var total counters
	add(&total, ordinary.JSON200.EstimatedStorageCost)
	if total.minimum != 1 || folders != total || values != total {
		t.Fatalf("folders %+v and tag values %+v, want each to sum to %+v", folders, values, total)
	}
}

// TestUsageKeepsRecursiveChildRawKey reads the usage report of a Bucket with
// a key prefix that is not valid UTF-8, two levels down: the child of valid
// bytes has its exact path and a null raw_key, and the child that is not
// has a null path, the bytes in raw_key and a name for showing.
func TestUsageKeepsRecursiveChildRawKey(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/\xff/file": 5})
	response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Depth: new(2)})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("usage report = %v, %v", response, err)
	}
	children := response.JSON200.Children
	if len(children) != 1 || children[0].Path == nil || *children[0].Path != "a/" || children[0].RawKey != nil || children[0].DisplayName != "a/" || len(children[0].Children) != 1 {
		t.Fatalf("usage report = %s", response.Body)
	}
	child := children[0].Children[0]
	if child.Path != nil || child.RawKey == nil || string(*child.RawKey) != "a/\xff/" || child.DisplayName != "�/" {
		t.Fatalf("usage report = %s", response.Body)
	}

	var wire struct {
		Children []struct {
			Children []map[string]json.RawMessage `json:"children"`
		} `json:"children"`
	}
	if err := json.Unmarshal(response.Body, &wire); err != nil || len(wire.Children) != 1 || len(wire.Children[0].Children) != 1 {
		t.Fatalf("usage report = %s: %v", response.Body, err)
	}
	nested := wire.Children[0].Children[0]
	path, hasPath := nested["path"]
	var rawKey string
	if err := json.Unmarshal(nested["raw_key"], &rawKey); err != nil || !hasPath || string(path) != "null" ||
		rawKey != base64.StdEncoding.EncodeToString([]byte("a/\xff/")) {
		t.Fatalf("usage report = %s, want the child's path a null that is present and its bytes in base64 in raw_key", response.Body)
	}
}

// TestAnalysisRowsNameBytesThatAreNotUTF8 reads the analysis of a Bucket
// with one key that is not valid UTF-8: its file row and its folder rows
// have a null path, the bytes in raw_key and a name for showing, and a row
// of valid bytes has its exact path and a null raw_key.
func TestAnalysisRowsNameBytesThatAreNotUTF8(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, map[string]int64{"a/\xff/file": 5, "a/b/plain": 3})
	response, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart})
	if err != nil || response.JSON200 == nil || response.JSON200.LargestFiles == nil || response.JSON200.Inspection == nil {
		t.Fatalf("analysis = %v, %v", response, err)
	}

	raw := base64.StdEncoding.EncodeToString([]byte("a/\xff/file"))
	wantFiles := []map[string]any{
		{"path": nil, "raw_key": raw, "display_name": "file", "size_bytes": 5, "allocated_bytes": nil, "last_modified_at": nil},
		{"path": "a/b/plain", "raw_key": nil, "display_name": "plain", "size_bytes": 3, "allocated_bytes": nil, "last_modified_at": nil},
	}
	if !sameJSON(t, *response.JSON200.LargestFiles, wantFiles) {
		t.Fatalf("largest files = %s", response.Body)
	}

	folders := response.JSON200.Inspection.NoDescription
	if len(folders) != 2 {
		t.Fatalf("folders = %s", response.Body)
	}
	if plain := folders[1]; plain.Path == nil || *plain.Path != "a/b/" || plain.RawKey != nil || plain.DisplayName != "b/" {
		t.Fatalf("folder of valid bytes = %+v in %s", plain, response.Body)
	}
	if odd := folders[0]; odd.Path != nil || odd.RawKey == nil || string(*odd.RawKey) != "a/\xff/" || odd.DisplayName != "�/" {
		t.Fatalf("folder of bytes that are not UTF-8 = %+v in %s", odd, response.Body)
	}
}

// TestAnalysisFolderRowsNameReusablePaths reads the inspection rows of nested
// folders: a Filesystem row names its directory with no trailing slash, the
// path every other operation takes, in `path` or in `raw_key`, and a Bucket
// row keeps the slash that ends its key prefix.
func TestAnalysisFolderRowsNameReusablePaths(t *testing.T) {
	filesystem, _ := filesystemAnalysisClient(t, usageFilesystem{
		{Kind: swathlisting.KindDir, Key: []byte("dir/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindDir, Key: []byte("dir/nested/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/nested/plain"), Size: new(int64(12)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
		{Kind: swathlisting.KindDir, Key: []byte("dir/\xff/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/\xff/plain"), Size: new(int64(5)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
	})
	bucket, _, _, _ := memoryBucketClient(t, map[string]int64{"dir/nested/plain": 12, "dir/\xff/plain": 5})

	for _, test := range []struct {
		storage string
		client  *apiv1.ClientWithResponses
		want    []map[string]any
	}{
		{"work", filesystem, []map[string]any{
			{"path": "dir/nested", "raw_key": nil, "display_name": "nested"},
			{"path": nil, "raw_key": base64.StdEncoding.EncodeToString([]byte("dir/\xff")), "display_name": "�"},
		}},
		{"archive", bucket, []map[string]any{
			{"path": "dir/nested/", "raw_key": nil, "display_name": "nested/"},
			{"path": nil, "raw_key": base64.StdEncoding.EncodeToString([]byte("dir/\xff/")), "display_name": "�/"},
		}},
	} {
		response, err := test.client.GetUsageWithResponse(t.Context(), test.storage, &apiv1.GetUsageParams{Include: &everyUsagePart})
		if err != nil || response.JSON200 == nil || response.JSON200.Inspection == nil {
			t.Fatalf("%s analysis = %v, %v", test.storage, response, err)
		}

		var got []apiv1.UsageAddress
		for _, folder := range response.JSON200.Inspection.NoDescription {
			got = append(got, apiv1.UsageAddress{Path: folder.Path, RawKey: folder.RawKey, DisplayName: folder.DisplayName})
		}
		if !sameJSON(t, got, test.want) {
			t.Errorf("%s folder rows = %s", test.storage, response.Body)
		}
	}
}

func TestFilesystemUsageSpace(t *testing.T) {
	client, repository := filesystemAnalysisClient(t, usageFilesystem{
		{Kind: swathlisting.KindDir, Key: []byte("dir/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/plain"), Size: new(int64(12)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
		{Kind: swathlisting.KindSymlink, Key: []byte("symlink"), AllocatedBytes: new(int64(512)), Links: new(uint32(1))},
		{Kind: swathlisting.KindOther, Key: []byte("other"), AllocatedBytes: new(int64(512)), Links: new(uint32(1))},
	})
	response, err := client.GetUsageWithResponse(t.Context(), "work", &apiv1.GetUsageParams{Include: &everyUsagePart})
	if err != nil || response.JSON200 == nil || response.JSON200.Space != nil || strings.Contains(string(response.Body), `"space"`) {
		t.Fatalf("without measurement = %v, %v", response, err)
	}

	measured := time.Date(2026, 11, 13, 13, 44, 48, 0, time.UTC)
	repository.handle.Space = &usage.FilesystemSpace{
		TotalBytes: 994610155520, FreeBytes: 185973387264, AvailableBytes: 180000000000, MeasuredAt: measured,
	}
	response, err = client.GetUsageWithResponse(t.Context(), "work", &apiv1.GetUsageParams{Include: &everyUsagePart, Query: new("ext:missing")})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", response, err)
	}
	got := response.JSON200
	space := got.Space
	if space == nil || space.TotalBytes != 994610155520 || space.FreeBytes != 185973387264 || space.AvailableBytes != 180000000000 ||
		!space.MeasuredAt.Equal(measured) {
		t.Fatalf("space = %+v", space)
	}
	wantKinds := []apiv1.UsageKind{
		{Kind: apiv1.EntryKindFile, EntryCount: 1}, {Kind: apiv1.EntryKindDirectory, EntryCount: 1},
		{Kind: apiv1.EntryKindSymlink, EntryCount: 1}, {Kind: apiv1.EntryKindOther, EntryCount: 1},
	}
	if got.Kinds == nil || !slices.Equal(*got.Kinds, wantKinds) || got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 ||
		got.Unfiltered == nil || got.Unfiltered.FileCount == nil || *got.Unfiltered.FileCount != 1 || got.Kind == nil || *got.Kind != apiv1.EntryKindDirectory {
		t.Fatalf("filtered filesystem = %s", response.Body)
	}
}

// filesystemAnalysisClient serves the analysis of the Filesystem `work` from
// one listing, and returns the record's inventory in use for a test to change.
func filesystemAnalysisClient(t *testing.T, listing usageFilesystem) (*apiv1.ClientWithResponses, *inventoryInUse) {
	t.Helper()

	record := newTestRecord(t)
	inventory := extid.Payload{4, 5, 6}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 192735911, time.UTC)
	manifest := strings.Repeat("a", 64)
	_, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: record.id, Location: t.TempDir(), ImportedAt: finished,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(finished), ListingFinishedAt: finished, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}
	repository := &inventoryInUse{Store: record.store, id: record.id, handle: storage.InventoryHandleRecord{
		InventoryID: &inventory, ListingFinishedAt: &finished, ManifestSHA256: manifest,
	}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Usages: filesystemUsage{files: listing}}, nil)

	return localClient(t, Backend{Service: service, Explore: explorer, Store: record.backend.Store}), repository
}

type usageFilesystem []swathlisting.Entry

// filesystemUsage reads the usage reports of a Filesystem from files.
type filesystemUsage struct {
	explore.StorageUsageSource
	files usageFilesystem
}

func (filesystemUsage) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (filesystemUsage) BucketUsage(context.Context, storage.BucketRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("no Bucket inventory")
}

func (source filesystemUsage) FilesystemUsage(ctx context.Context, _ storage.FilesystemRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	run := usage.Run{Objects: usage.WalkedLengths(source.files, nil)}
	result, err := usage.Compute(ctx, run, request.Usage)
	return result, run, err
}

func (files usageFilesystem) Walk(_ context.Context, request swathlisting.WalkRequest, emit func(swathlisting.WalkBatch) error) (swathlisting.WalkSummary, error) {
	var batch swathlisting.WalkBatch
	for _, entry := range files {
		if strings.HasPrefix(string(entry.Key), string(request.Prefix)) {
			batch.Entries = append(batch.Entries, entry)
		}
	}
	return swathlisting.WalkSummary{Entries: int64(len(batch.Entries))}, emit(batch)
}

// TestUsageQueryFieldsReadTheirOwnFigures counts, under each term of a
// usage query, the files whose own figure meets it, on figures that set
// them apart: in a Filesystem a sparse file of 200 MiB on 8 MiB of disk,
// one of 100 bytes on 4 KiB and one of 5000 bytes on 8 KiB, where size is
// the space on disk; and in a Bucket whose atlas/ and orion/ carry tags,
// the files with no owner, and none for a key both given and missing.
func TestUsageQueryFieldsReadTheirOwnFigures(t *testing.T) {
	filesystem, _ := filesystemAnalysisClient(t, usageFilesystem{
		{Kind: swathlisting.KindDir, Key: []byte("dir/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/sparse.bin"), Size: new(int64(200 << 20)), AllocatedBytes: new(int64(8 << 20)), Links: new(uint32(1))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/small.txt"), Size: new(int64(100)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/plain"), Size: new(int64(5000)), AllocatedBytes: new(int64(8192)), Links: new(uint32(1))},
	})
	bucket := localClient(t, newUsageQueryBackend(t))

	for _, test := range []struct {
		client       *apiv1.ClientWithResponses
		storage      string
		query        string
		files, bytes int64
	}{
		{filesystem, "work", "file_size:>=4KiB", 2, 200<<20 + 5000},
		{filesystem, "work", "on_disk:>=8KiB", 2, 200<<20 + 5000},
		{filesystem, "work", "size:<6KiB", 1, 100},
		{bucket, "archive", "-owner:*", 5, 105922860},
		{bucket, "archive", "owner:ana -owner:*", 0, 0},
	} {
		answer, err := test.client.GetUsageWithResponse(t.Context(), test.storage, &apiv1.GetUsageParams{Query: &test.query})
		if err != nil || answer.JSON200 == nil {
			t.Fatalf("%s: usage = %v, %v", test.query, answer, err)
		}
		if files, bytes := answer.JSON200.Subtree.FileCount, answer.JSON200.Subtree.SizeBytes; files == nil || bytes == nil || *files != test.files || *bytes != test.bytes {
			t.Errorf("%s: subtree = %s, want %d files of %d bytes", test.query, answer.Body, test.files, test.bytes)
		}
	}
}

// TestUsageKindsCountAnUnreadKindAsOther lists, in the kinds part, an
// entry whose kind the listing could not read as other, beside a pipe, as
// listEntries lists it.
func TestUsageKindsCountAnUnreadKindAsOther(t *testing.T) {
	client, _ := filesystemAnalysisClient(t, usageFilesystem{
		{Kind: swathlisting.KindDir, Key: []byte("dir/"), AllocatedBytes: new(int64(0)), Links: new(uint32(1))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/ok.dll"), Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))},
		{Kind: swathlisting.KindOther, Key: []byte("dir/pipe"), AllocatedBytes: new(int64(0)), Links: new(uint32(1))},
		{Kind: swathlisting.KindUnknown, Key: []byte("dir/unknown")},
	})
	parts := []apiv1.UsagePart{apiv1.UsagePartKinds}
	response, err := client.GetUsageWithResponse(t.Context(), "work", &apiv1.GetUsageParams{Path: new("dir"), Include: &parts})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("usage = %v, %v", response, err)
	}
	want := []apiv1.UsageKind{{Kind: apiv1.EntryKindFile, EntryCount: 1}, {Kind: apiv1.EntryKindOther, EntryCount: 2}}
	if got := response.JSON200.Kinds; got == nil || !slices.Equal(*got, want) {
		t.Fatalf("kinds = %s, want %+v", response.Body, want)
	}
}

// TestAnalysisPanelsCarrySpaceOnDisk sends a Filesystem's space on disk in
// every panel that counts files, where it differs from the length: the sum of
// what is recorded, null only where nothing counted has it, and on a Bucket.
func TestAnalysisPanelsCarrySpaceOnDisk(t *testing.T) {
	const mebibyte = int64(1 << 20)
	recent := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	old := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	client, _ := filesystemAnalysisClient(t, usageFilesystem{
		{Kind: swathlisting.KindDir, Key: []byte("dir/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/sparse.bin"), Size: new(200 * mebibyte), AllocatedBytes: new(8 * mebibyte), LastModified: &recent, Links: new(uint32(1))},
		{Kind: swathlisting.KindFile, Key: []byte("dir/small.txt"), Size: new(int64(100)), AllocatedBytes: new(int64(4096)), LastModified: &old, Links: new(uint32(1))},
		{Kind: swathlisting.KindDir, Key: []byte("old/"), AllocatedBytes: new(int64(512))},
		{Kind: swathlisting.KindFile, Key: []byte("old/unknown.dat"), Size: new(int64(50)), LastModified: &old, Links: new(uint32(1))},
	})
	response, err := client.GetUsageWithResponse(t.Context(), "work", &apiv1.GetUsageParams{Include: &everyUsagePart})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("analysis = %v, %v", response, err)
	}
	got := response.JSON200

	type want struct {
		label     string
		allocated *int64
	}
	sparse, small, dir, oldDir := 8*mebibyte, int64(4096), 512+8*mebibyte+4096, int64(512)
	checkGroups := func(panel string, groups []apiv1.UsageGroup, wants ...want) {
		t.Helper()
		for _, expected := range wants {
			index := slices.IndexFunc(groups, func(group apiv1.UsageGroup) bool { return group.Label == expected.label })
			if index < 0 || !samePointer(groups[index].Subtree.AllocatedBytes, expected.allocated) {
				t.Errorf("%s %q allocated_bytes: %s", panel, expected.label, response.Body)
			}
		}
	}
	checkGroups("ages", *got.Ages, want{"0-7 days", &sparse}, want{">=180 days", &small})
	checkGroups("size_bands", sizeBandGroups(t, *got.SizeBands), want{">=64 MiB", &sparse}, want{"<16 KiB", &small})
	checkGroups("types", got.Types.Top, want{"bin", &sparse}, want{"txt", &small}, want{"dat", nil})
	if !samePointer(got.Types.Other.AllocatedBytes, new(int64(0))) {
		t.Errorf("rollup other allocated_bytes: %s", response.Body)
	}

	var timeline []want
	for _, bin := range got.Timeline.Bins {
		if bin.Subtree.FileCount != nil && *bin.Subtree.FileCount > 0 {
			timeline = append(timeline, want{bin.Start.String(), bin.Subtree.AllocatedBytes})
		}
	}
	if got.Timeline.Older.FileCount != nil && *got.Timeline.Older.FileCount > 0 {
		timeline = append(timeline, want{"older", got.Timeline.Older.AllocatedBytes})
	}
	if len(timeline) != 2 || !samePointer(timeline[0].allocated, &small) || !samePointer(timeline[1].allocated, &sparse) {
		t.Errorf("timeline allocated_bytes = %+v: %s", timeline, response.Body)
	}

	folders := map[string]*int64{}
	for _, folder := range got.Inspection.NoDescription {
		folders[*folder.Path] = folder.Subtree.AllocatedBytes
	}
	if len(folders) != 2 || !samePointer(folders["dir"], &dir) || !samePointer(folders["old"], &oldDir) {
		t.Errorf("inspection allocated_bytes: %s", response.Body)
	}

	files := map[string]*int64{}
	for _, file := range *got.LargestFiles {
		files[*file.Path] = file.AllocatedBytes
	}
	if len(files) != 3 || !samePointer(files["dir/sparse.bin"], &sparse) || !samePointer(files["dir/small.txt"], &small) || files["old/unknown.dat"] != nil {
		t.Errorf("largest_files allocated_bytes: %s", response.Body)
	}

	bucket, _, _, _ := memoryBucketClient(t, map[string]int64{"dir/sparse.bin": 200 * mebibyte, "dir/small.txt": 100})
	response, err = bucket.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Include: &everyUsagePart})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("bucket analysis = %v, %v", response, err)
	}
	got = response.JSON200
	measures := []apiv1.Measure{got.Timeline.Older, got.Types.Other}
	for _, groups := range [][]apiv1.UsageGroup{*got.Ages, sizeBandGroups(t, *got.SizeBands), got.Types.Top} {
		for _, group := range groups {
			measures = append(measures, group.Subtree)
		}
	}
	for _, bin := range got.Timeline.Bins {
		measures = append(measures, bin.Subtree)
	}
	for _, folder := range got.Inspection.NoDescription {
		measures = append(measures, folder.Subtree)
	}
	for _, measure := range measures {
		if measure.AllocatedBytes != nil {
			t.Errorf("bucket measure allocated_bytes: %s", response.Body)
			break
		}
	}
	for _, file := range *got.LargestFiles {
		if file.AllocatedBytes != nil {
			t.Errorf("bucket largest_files allocated_bytes: %s", response.Body)
		}
	}
	var body struct {
		LargestFiles []map[string]any `json:"largest_files"`
	}
	if err := json.Unmarshal(response.Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, file := range body.LargestFiles {
		if value, ok := file["allocated_bytes"]; !ok || value != nil {
			t.Errorf("bucket largest_files row without a null allocated_bytes: %s", response.Body)
		}
	}
	if len(body.LargestFiles) != 2 {
		t.Errorf("bucket largest_files: %s", response.Body)
	}
}

// sizeBandGroups are the size band rows as groups, after checking that
// each row has the key of its band beside its label.
func sizeBandGroups(t *testing.T, rows []apiv1.UsageSizeBandGroup) []apiv1.UsageGroup {
	t.Helper()
	keys := map[string]apiv1.UsageSizeBand{
		"0 B": apiv1.UsageSizeBandEmpty, "<16 KiB": apiv1.UsageSizeBandUnder16Kib, "16 KiB-1 MiB": apiv1.UsageSizeBandN16KibTo1Mib,
		"1-64 MiB": apiv1.UsageSizeBandN1MibTo64Mib, ">=64 MiB": apiv1.UsageSizeBandN64MibAndOver,
	}
	groups := make([]apiv1.UsageGroup, 0, len(rows))
	for _, row := range rows {
		if keys[row.Label] != row.Band {
			t.Errorf("size band %q has the key %q", row.Label, row.Band)
		}
		groups = append(groups, apiv1.UsageGroup{Label: row.Label, Subtree: row.Subtree})
	}

	return groups
}

func samePointer(got, want *int64) bool {
	return got == nil && want == nil || got != nil && want != nil && *got == *want
}

// TestUsageAnswerIsWrittenAsTheEncoderWroteIt writes usage reports a
// piece at a time (writeUsageResponse) and compares each with what
// encoding/json's Encoder wrote of the whole answer before, byte for byte:
// nil and empty slices, a null and an absent member, strings an HTML page
// would escape, numbers above 2^53, and a value with fractional numbers,
// which no usage report holds but the writer takes as any value.
func TestUsageAnswerIsWrittenAsTheEncoderWroteIt(t *testing.T) {
	large := int64(1<<53 + 1)
	most := int64(9_223_372_036_854_775_807)
	zero := int64(0)
	nullCount := (*int64)(nil)
	escaped := "<script>&amp;</script>    \"quoted\" \\ \x01 é"
	usd := "0.0000001"
	basis := apiv1.PriceBasisProvider
	kind := apiv1.EntryKindObjectAndPrefix
	observed := wire.Time{Time: time.Date(2026, 11, 24, 3, 10, 0, 192735911, time.FixedZone("east", 3*60*60))}
	raw := []byte{0xff, 0x00, '<'}
	storageClass := "STANDARD"
	hints := map[string]string{"b<": "&", "a": " "}
	cost := &apiv1.EstimatedStorageCost{BillableBytes: most, MonthlyUsd: &usd, PriceBasis: &basis, UnpricedBytes: &large, UnpricedObjects: 3}

	full := apiv1.PathUsage{
		Path:                 escaped,
		Kind:                 &kind,
		ObservedAt:           observed,
		RowObservedAt:        &observed,
		Coverage:             apiv1.CoverageTruncated,
		EstimatedStorageCost: cost,
		Subtree:              apiv1.Measure{FileCount: &large, SizeBytes: &most, AllocatedBytes: nil, UnsizedFiles: large},
		Unregistered:         apiv1.Measure{FileCount: &zero},
		Registered:           []apiv1.UsageRegisteredPath{{Path: escaped, Description: &escaped, Own: apiv1.Measure{FileCount: &zero}}},
		Classes:              []apiv1.UsageClass{{StorageClass: &storageClass, EstimatedStorageCost: *cost}, {StorageClass: nil}},
		Children: []apiv1.UsageChild{
			{DisplayName: escaped, Path: &escaped, Kind: kind, EstimatedStorageCost: cost, ObservedAt: &observed},
			{DisplayName: "�", RawKey: &raw, Children: []apiv1.UsageChild{}},
		},
		ChildrenLeftOut:  &apiv1.UsageChildrenLeftOut{FolderCount: large},
		Entry:            &apiv1.EntryFacts{LastModifiedAt: &observed, SizeBytes: &most},
		Hints:            &hints,
		LargestFiles:     &[]apiv1.UsageFile{},
		UnavailableParts: &[]apiv1.UsagePart{apiv1.UsagePartHints},
		Pricing:          &apiv1.StoragePricing{Currency: apiv1.StoragePricingCurrencyUSD, Dimensions: map[string]string{}, PriceBasis: basis, RatesAsOf: openapi_types.Date{Time: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)}, Region: "<us>", Service: "s3"},
		TotalsOnly:       true,
		UnreadEntries:    large,
	}
	full.Direct.FileCount = nullCount
	full.Direct.SizeBytes = &large

	values := map[string]any{
		"a usage report of nil slices and null members": usageResponse{},
		"an empty answer of empty slices":               usageResponse{PathUsage: apiv1.PathUsage{Children: []apiv1.UsageChild{}, Classes: []apiv1.UsageClass{}, Registered: []apiv1.UsageRegisteredPath{}}},
		"a full usage report":                           usageResponse{PathUsage: full, MedianBytes: &nullCount, LargestOnePercentSizeBytes: new(&large)},
		"a machine's usage report":                      machineUsageResponse{MachineUsage: apiv1.MachineUsage{Children: full.Children, Hints: &hints, Inputs: []apiv1.MachineUsageInput{}}, MedianBytes: new(&most)},
		"fractional and large numbers": map[string]any{
			"floats":   []float64{0.1, 0.1 + 0.2, 1e21, 1e20, 1e-7, 123456789.125, -0.0, 5e-324, 1.7976931348623157e308},
			"integers": []int64{large, most, -most - 1},
			"nil":      []string(nil),
			"empty":    []string{},
			"null":     nil,
			escaped:    escaped,
		},
	}
	for name, value := range values {
		var before bytes.Buffer
		if err := json.NewEncoder(&before).Encode(value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		written := httptest.NewRecorder()
		if err := writeUsageResponse(written, value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := written.Body.Bytes(); !bytes.Equal(got, before.Bytes()) {
			t.Errorf("%s is written\n%s\nnot as the encoder wrote it\n%s", name, got, before.Bytes())
		}
	}
}
