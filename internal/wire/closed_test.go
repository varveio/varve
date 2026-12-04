// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"testing"
)

type closedSettings struct {
	Bucket string `json:"bucket"`
}

func (settings *closedSettings) UnmarshalJSON(data []byte) error {
	type closed closedSettings
	return UnmarshalClosed(data, (*closed)(settings))
}

type closedRequest struct {
	Slug string         `json:"slug"`
	S3   closedSettings `json:"s3"`
}

func (request *closedRequest) UnmarshalJSON(data []byte) error {
	type closed closedRequest
	return UnmarshalClosed(data, (*closed)(request))
}

func TestUnmarshalClosed(t *testing.T) {
	cases := []struct {
		body string
		ok   bool
	}{
		{`{"slug":"b","s3":{"bucket":"x"}}`, true},
		{`{"slug":"b","region":"eu"}`, false},
		{`{"slug":"b","s3":{"bucket":"x","container":"c"}}`, false},
	}

	for _, c := range cases {
		var request closedRequest
		err := json.Unmarshal([]byte(c.body), &request)
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.body, err)
		}

		if !c.ok && err == nil {
			t.Errorf("%s: accepted as %+v", c.body, request)
		}
	}

	var request closedRequest
	if err := json.Unmarshal([]byte(`{"slug":"b","s3":{"bucket":"x"}}`), &request); err != nil || request.Slug != "b" || request.S3.Bucket != "x" {
		t.Fatalf("decoded %+v, %v", request, err)
	}
}

func TestUnmarshalClosedRefusesTrailingData(t *testing.T) {
	var settings closedSettings
	if err := UnmarshalClosed([]byte(`{"bucket":"x"} {}`), &settings); err == nil {
		t.Fatal("trailing value accepted")
	}

	if err := UnmarshalClosed([]byte(" {\"bucket\":\"x\"}\n"), &settings); err != nil {
		t.Fatalf("surrounding space refused: %v", err)
	}
}

func TestUnmarshalClosedRefusesAMemberInAnotherCase(t *testing.T) {
	for _, body := range []string{`{"SLUG":"b"}`, `{"slug":"b","S3":{"bucket":"x"}}`, `{"slug":"b","s3":{"Bucket":"x"}}`} {
		var request closedRequest
		if err := json.Unmarshal([]byte(body), &request); err == nil {
			t.Errorf("%s: accepted as %+v", body, request)
		}
	}
}
