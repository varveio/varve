// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// TestUsageIncludeIsTheParameterOncePerPart writes include of getUsage and
// getMachineUsage in the address the generated client builds: once per
// part, in order, and the empty list as one empty value. The generated
// server binds each back, and Parts reads the parts asked for, none for
// the empty list.
func TestUsageIncludeIsTheParameterOncePerPart(t *testing.T) {
	for _, test := range []struct {
		name    string
		include []UsagePart
		query   string
		parts   []UsagePart
	}{
		{"one", []UsagePart{UsagePartTags}, "include=tags", []UsagePart{UsagePartTags}},
		{"several", []UsagePart{UsagePartTimeline, UsagePartTags}, "include=timeline&include=tags", []UsagePart{UsagePartTimeline, UsagePartTags}},
		{"none", []UsagePart{}, "include=", []UsagePart{}},
	} {
		usage, err := NewGetUsageRequest("http://example.org/api/v1/", "archive", &GetUsageParams{Include: &test.include})
		if err != nil {
			t.Fatal(err)
		}
		machine, err := NewGetMachineUsageRequest("http://example.org/api/v1/", "-", &GetMachineUsageParams{Include: &test.include})
		if err != nil {
			t.Fatal(err)
		}
		for _, request := range []*http.Request{usage, machine} {
			if got := request.URL.RawQuery; got != test.query {
				t.Errorf("%s: %s query = %s, want %s", test.name, request.URL.Path, got, test.query)
			}
		}

		usage.SetPathValue("storage", "archive")
		capture := &usageCapture{}
		wrapper := ServerInterfaceWrapper{Handler: capture, ErrorHandlerFunc: func(_ http.ResponseWriter, _ *http.Request, err error) {
			t.Errorf("%s: %s refused: %v", test.name, usage.URL, err)
		}}
		wrapper.GetUsage(httptest.NewRecorder(), usage)
		if got := capture.params.Parts(); !reflect.DeepEqual(got, test.parts) {
			t.Errorf("%s: %s read back %q, want %q", test.name, usage.URL, got, test.parts)
		}
	}
}

// usageCapture keeps the parameters of the one getUsage it takes.
type usageCapture struct {
	ServerInterface
	params GetUsageParams
}

func (capture *usageCapture) GetUsage(_ http.ResponseWriter, _ *http.Request, _ StorageParam, params GetUsageParams) {
	capture.params = params
}
