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
// it was, odd characters, empty lists, false and zero values included, and
// an empty filter as none.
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
			Include:             &[]PathQueryInclude{PathQueryIncludeItems, PathQueryIncludeGroups},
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
		},
		"empty lists": {
			Filter:          &PathFilter{StorageIds: &[]StorageID{}},
			Include:         &[]PathQueryInclude{},
			ItemAttributes:  &[]Key{},
			GroupBy:         &[]Key{},
			GroupAttributes: &[]Key{},
		},
		"false and zero": {
			Filter:              &PathFilter{UnderPath: new(""), StrictlyUnder: new(false), IncludeVarve: new(false), Query: new("")},
			Limit:               new(0),
			GroupLimit:          new(0),
			GroupUnfilteredKeys: new(false),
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

// TestABodyWithoutParametersSaysSo writes bodies whose lists hold an
// empty element or a comma, which a comma-separated value cannot carry:
// each has no parameters, and is asked with queryPaths.
func TestABodyWithoutParametersSaysSo(t *testing.T) {
	for name, body := range map[string]PathQuery{
		"a key with a comma":     {GroupBy: &[]Key{"project,area"}},
		"an empty key":           {GroupBy: &[]Key{""}},
		"an empty attribute":     {ItemAttributes: &[]Key{""}},
		"a comma in attributes":  {GroupAttributes: &[]Key{"a,b"}},
		"an empty part":          {Include: &[]PathQueryInclude{""}},
		"an empty storage":       {Filter: &PathFilter{StorageIds: &[]StorageID{""}}},
		"a comma among storages": {Filter: &PathFilter{StorageIds: &[]StorageID{"bk_d6jc2u0fctc5g3p2m7hg,fs_d6jc2s8fctc5g3p2m7g0"}}},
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
