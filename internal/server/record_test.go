// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/buildinfo"
)

// TestRecordNamesTheServersBuild holds getRecord to the server member: the
// stamps of the build as varve version prints them, the version of the
// contract, and null for a commit or a build time the build does not know.
func TestRecordNamesTheServersBuild(t *testing.T) {
	record := newMachineRecord(t)
	record.backend.Build = BuildStamp{Version: "1.4.2", Commit: "2f36aba415cc", Date: "2026-11-20T10:00:00+02:00"}

	answer, err := record.client(t).GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Server json.RawMessage }
	if err := json.Unmarshal(answer.Body, &got); err != nil {
		t.Fatal(err)
	}
	wantJSON(t, got.Server, wantTestServer(t))

	unknown, err := json.Marshal(serverBuild(buildinfo.Stamp{Version: buildinfo.DevelopmentVersion, Commit: "unknown", Date: "unknown"}))
	if err != nil {
		t.Fatal(err)
	}
	const wantUnknown = `{"api_version":"1.0.0","built_at":null,"commit":null,"features":null,"name":"varve","read_only":false,"version":"0.1.0-dev"}`
	if string(unknown) != wantUnknown {
		t.Errorf("server of an unstamped build = %s, want %s", unknown, wantUnknown)
	}

	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if doc.Info.Version != apiVersion {
		t.Errorf("api_version = %q, the contract's info.version is %q", apiVersion, doc.Info.Version)
	}
}
