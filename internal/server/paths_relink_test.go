// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// TestRelinkAnswersEachMovedPath relinks two measured paths: the answer
// names each path moved with from_path and carries its new registration
// as getPath reads it, with no observation, since a relink measures
// nothing; the old paths answer PATH_NOT_REGISTERED. Storage's
// TestRelinkPath holds the relink's looks, retries and time, and the
// record's conformance suite what each row carries.
func TestRelinkAnswersEachMovedPath(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	ctx := t.Context()
	for _, path := range []string{"atlas", "atlas/runs/42"} {
		created := registerNew(t, client, apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"project": new("atlas")})})
		if created.Registration.Observation == nil {
			t.Fatalf("%s was not measured", path)
		}
	}
	if err := os.Rename(filepath.Join(record.root, "atlas"), filepath.Join(record.root, "atlas-2026")); err != nil {
		t.Fatal(err)
	}

	result := relinked(t, client, "atlas", "atlas-2026")
	if len(result.Paths) != 2 {
		t.Fatalf("moved = %+v, want two paths", result.Paths)
	}
	for index, want := range []struct{ from, to string }{{"atlas", "atlas-2026"}, {"atlas/runs/42", "atlas-2026/runs/42"}} {
		moved := result.Paths[index]
		if moved.FromPath != want.from || moved.Registration == nil || moved.Registration.Path != want.to || moved.Registration.Observation != nil {
			t.Fatalf("moved[%d] = %+v, want %s -> %s with no observation", index, moved, want.from, want.to)
		}
		if stored := getPath(t, client, want.to); !sameJSON(t, *moved.Registration, stored) {
			t.Fatalf("%s: answered %+v, stored %+v", want.to, *moved.Registration, stored)
		}
		_, err := client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: want.from})
		wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
	}
}

// TestRelinkRefusesABodyOutsideItsSchema sends relink bodies that are not
// one to_path member: each is refused with INVALID_REQUEST before the
// storage is looked up, naming the member at fault and none for a body at
// fault as a whole, and nothing moves.
func TestRelinkRefusesABodyOutsideItsSchema(t *testing.T) {
	record := newTestRecord(t)
	record.backend.Observer = nil
	client := localClient(t, record.backend)
	handler := NewHandler(record.backend)
	registerNew(t, client, apiv1.CreatePathRequest{Path: "atlas"})

	for _, request := range []struct{ storage, body, field string }{
		{"work", `{"to_path":"new","to_storage":"archive"}`, "to_storage"},
		{"work", `{"to_path":"new","extra":true}`, "extra"},
		{"work", `{}`, "to_path"},
		{"missing", `{}`, "to_path"},
		{"work", `{"to_path":null}`, "to_path"},
		{"missing", `{"to_path":null}`, "to_path"},
		{"work", `null`, ""},
		{"missing", ` null `, ""},
	} {
		sent := httptest.NewRequest(http.MethodPost, "/api/v1/storage/"+request.storage+"/path/relink?path=atlas", strings.NewReader(request.body))
		sent.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, sent)

		var failure apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
			t.Fatalf("%s: %s: %v", request.body, response.Body, err)
		}
		if response.Code != http.StatusBadRequest || failure.Error.Code != apiv1.ErrorCodeINVALIDREQUEST {
			t.Fatalf("%s to %s = %d %s, want 400 INVALID_REQUEST", request.body, request.storage, response.Code, response.Body)
		}
		field, named := failure.Error.Details["field"]
		if request.field == "" && named || request.field != "" && field != request.field {
			t.Fatalf("%s to %s names field %v, want %q", request.body, request.storage, field, request.field)
		}
	}

	if _, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"}); err != nil {
		t.Fatalf("atlas: %v", err)
	}
	_, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "new"})
	wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
}

// registerNew registers a path, failing the test unless it is created.
func registerNew(t *testing.T, client *apiv1.ClientWithResponses, request apiv1.CreatePathRequest) apiv1.PathWriteResult {
	t.Helper()
	response, err := client.RegisterPathWithResponse(t.Context(), "work", request)
	if err != nil || response.JSON201 == nil {
		t.Fatalf("register %s = %v %s", request.Path, err, response.Body)
	}

	return *response.JSON201
}

// relinked relinks path to toPath in work, failing the test unless it is
// done.
func relinked(t *testing.T, client *apiv1.ClientWithResponses, path, toPath string) apiv1.RelinkResult {
	t.Helper()
	response, err := client.RelinkPathWithResponse(t.Context(), "work", &apiv1.RelinkPathParams{Path: path}, apiv1.RelinkRequest{ToPath: toPath})
	if err != nil {
		t.Fatalf("relink %s: %v", path, err)
	}
	if response.JSON200 == nil {
		t.Fatalf("relink %s: %s", path, response.Body)
	}

	return *response.JSON200
}
