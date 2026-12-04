// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"testing"
)

type patch struct {
	Description Field[string]             `json:"description,omitzero"`
	Tags        Field[map[string]*string] `json:"tags,omitzero"`
}

func TestFieldRoundTripsThreeStates(t *testing.T) {
	cases := []struct {
		body              string
		descriptionSet    bool
		descriptionNull   bool
		descriptionValue  string
		tagsSet, tagsNull bool
	}{
		{body: `{}`},
		{body: `{"description":null}`, descriptionSet: true, descriptionNull: true},
		{body: `{"description":"x"}`, descriptionSet: true, descriptionValue: "x"},
		{body: `{"tags":null}`, tagsSet: true, tagsNull: true},
		{body: `{"tags":{"a":null,"b":"v"}}`, tagsSet: true},
	}

	for _, c := range cases {
		var got patch
		if err := json.Unmarshal([]byte(c.body), &got); err != nil {
			t.Fatalf("%s: decode: %v", c.body, err)
		}

		description := got.Description
		if description.Set != c.descriptionSet || description.Null != c.descriptionNull || description.Value != c.descriptionValue {
			t.Errorf("%s: description %+v", c.body, description)
		}

		if got.Tags.Set != c.tagsSet || got.Tags.Null != c.tagsNull {
			t.Errorf("%s: tags %+v", c.body, got.Tags)
		}

		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("%s: encode: %v", c.body, err)
		}

		if string(encoded) != c.body {
			t.Errorf("%s: encoded back as %s", c.body, encoded)
		}
	}
}

func TestFieldKeepsPerKeyNull(t *testing.T) {
	var got patch
	if err := json.Unmarshal([]byte(`{"tags":{"a":null,"b":"v"}}`), &got); err != nil {
		t.Fatal(err)
	}

	a, present := got.Tags.Value["a"]
	b := got.Tags.Value["b"]
	if !present || a != nil || b == nil || *b != "v" || len(got.Tags.Value) != 2 {
		t.Fatalf("tags %+v", got.Tags.Value)
	}
}

func TestFieldDecodeReplacesEarlierValue(t *testing.T) {
	got := patch{
		Description: Null[string](),
		Tags:        Of(map[string]*string{"old": nil}),
	}
	if err := json.Unmarshal([]byte(`{"description":"x","tags":{"new":null}}`), &got); err != nil {
		t.Fatal(err)
	}

	if got.Description != Of("x") {
		t.Errorf("description %+v", got.Description)
	}

	if _, kept := got.Tags.Value["old"]; kept || len(got.Tags.Value) != 1 {
		t.Errorf("tags %+v", got.Tags.Value)
	}
}

func TestFieldRefusesAbsentWithoutOmitzero(t *testing.T) {
	var untagged struct {
		Description Field[string] `json:"description"`
	}
	if encoded, err := json.Marshal(untagged); err == nil {
		t.Fatalf("absent member encoded as %s", encoded)
	}
}
