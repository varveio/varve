// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestQueryPathsGetParamsReadBackTheBody writes bodies as the parameters
// of queryPathsGet, sends them in the address the generated client builds
// and binds them as the generated server does: each reads back as the body
// it was, odd characters, empty lists, list elements that are empty,
// repeated or hold a comma, false and zero values included, and an empty
// filter as none.
func TestQueryPathsGetParamsReadBackTheBody(t *testing.T) {
	odd := "a+b %41 & c=d #e ;f, g\th é 文"
	for name, body := range map[string]PathQuery{
		"nothing":              {},
		"empty filter as none": {Filter: &PathFilter{}},
		"one storage":          {Filter: &PathFilter{StorageIds: &[]StorageID{"bk_d6jc2u0fctc5g3p2m7hg"}}},
		"every member": {
			Filter: &PathFilter{
				StorageIds:    &[]StorageID{"bk_d6jc2u0fctc5g3p2m7hg", "fs_d6jc2s8fctc5g3p2m7g0"},
				UnderPath:     new(odd),
				StrictlyUnder: new(true),
				IncludeVarve:  new(true),
				Query:         new("project:sigma " + odd),
			},
			Include:             &[]PathQueryInclude{PathQueryIncludeItems, PathQueryIncludeGroups, PathQueryIncludeFacets},
			Sort:                new("my-core"),
			Direction:           new(DirectionDesc),
			Limit:               new(50),
			Cursor:              new("eyJhZnRlciI6IiJ9+/="),
			ItemAttributes:      &[]Key{"cpu-hours"},
			GroupBy:             &[]Key{"project", "area"},
			GroupSort:           new(PathQueryGroupSortFiles),
			GroupLimit:          new(5),
			GroupUnfilteredKeys: new(true),
			GroupAttributes:     &[]Key{"cpu-hours"},
			GroupFigures:        new(PathQueryGroupFiguresRecord),
			GroupColumns:        new("area"),
			Facets:              &[]Key{"format", "organism"},
			FacetLimit:          new(25),
		},
		"odd elements": {
			Filter:          &PathFilter{StorageIds: &[]StorageID{"bk_d6jc2u0fctc5g3p2m7hg,fs_d6jc2s8fctc5g3p2m7g0", "", odd}},
			Include:         &[]PathQueryInclude{"items,groups", "", "items"},
			ItemAttributes:  &[]Key{"", ""},
			GroupBy:         &[]Key{"project,area", "a&b=c", "project", "project", ""},
			GroupAttributes: &[]Key{odd, "cpu-hours"},
			Facets:          &[]Key{"format,organism", "", odd},
		},
		"empty lists": {
			Filter:          &PathFilter{StorageIds: &[]StorageID{}},
			Include:         &[]PathQueryInclude{},
			ItemAttributes:  &[]Key{},
			GroupBy:         &[]Key{},
			GroupAttributes: &[]Key{},
			Facets:          &[]Key{},
		},
		"false and zero": {
			Filter:              &PathFilter{UnderPath: new(""), StrictlyUnder: new(false), IncludeVarve: new(false), Query: new("")},
			Limit:               new(0),
			GroupLimit:          new(0),
			GroupUnfilteredKeys: new(false),
			FacetLimit:          new(0),
			Cursor:              new(""),
		},
		"a machine": {Filter: &PathFilter{Machine: &MachineScope{ID: "mch_d6jc2rofctc5g3p2m7f0", Path: new("/srv/" + odd)}}},
	} {
		params, ok := QueryPathsGetParamsOf(body)
		if !ok {
			t.Fatalf("%s: no parameters", name)
		}
		request, err := NewQueryPathsGetRequest("http://example.org/api/v1", &params)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		capture := &pathsGetCapture{}
		wrapper := ServerInterfaceWrapper{Handler: capture, ErrorHandlerFunc: func(_ http.ResponseWriter, _ *http.Request, err error) {
			t.Errorf("%s: %s refused: %v", name, request.URL, err)
		}}
		wrapper.QueryPathsGet(httptest.NewRecorder(), request)
		want := body
		if want.Filter != nil && *want.Filter == (PathFilter{}) {
			want.Filter = nil
		}
		if got := capture.params.Body(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %s read back %+v, want %+v", name, request.URL, got, want)
		}
	}
}

// TestQueryPathsGetRepeatsAListParameter writes a list as its parameter
// once per element, in order, an empty element as an empty value, and the
// empty list as one empty value.
func TestQueryPathsGetRepeatsAListParameter(t *testing.T) {
	params, ok := QueryPathsGetParamsOf(PathQuery{GroupBy: &[]Key{"project,area", "", "a&b=c"}, ItemAttributes: &[]Key{}})
	if !ok {
		t.Fatal("no parameters")
	}
	request, err := NewQueryPathsGetRequest("http://example.org/api/v1", &params)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := request.URL.RawQuery, "item_attributes=&group_by=project%2Carea&group_by=&group_by=a%26b%3Dc"; got != want {
		t.Errorf("query = %s, want %s", got, want)
	}
}

// TestABodyWithoutParametersSaysSo writes bodies with a list that is
// exactly [""], whose one empty value would be read as the empty list:
// each has no parameters, and is asked with queryPaths.
func TestABodyWithoutParametersSaysSo(t *testing.T) {
	for name, body := range map[string]PathQuery{
		"an empty storage":   {Filter: &PathFilter{StorageIds: &[]StorageID{""}}},
		"an empty part":      {Include: &[]PathQueryInclude{""}},
		"an empty attribute": {ItemAttributes: &[]Key{""}},
		"an empty key":       {GroupBy: &[]Key{""}, Include: &[]PathQueryInclude{PathQueryIncludeGroups}},
		"an empty sum":       {GroupAttributes: &[]Key{""}},
		"an empty facet":     {Facets: &[]Key{""}, Include: &[]PathQueryInclude{PathQueryIncludeFacets}},
	} {
		if _, ok := QueryPathsGetParamsOf(body); ok {
			t.Errorf("%s: has parameters", name)
		}
	}
}

// pathsGetCapture keeps the parameters of the one queryPathsGet it takes.
type pathsGetCapture struct {
	ServerInterface
	params QueryPathsGetParams
}

func (capture *pathsGetCapture) QueryPathsGet(_ http.ResponseWriter, _ *http.Request, params QueryPathsGetParams) {
	capture.params = params
}
