// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/server"
)

// TestABodyGivingAMemberTwiceIsRefused sends bodies that give one member
// name twice, at the top, in a tag map, in an array item's attributes and
// spelled with an escape, to updatePath, registerPath and applyPathBatch
// through the backend the command line composes. Each is refused with
// INVALID_REQUEST naming the member whose second occurrence comes first,
// before a member the operation does not take, and the record is unchanged.
func TestABodyGivingAMemberTwiceIsRefused(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	client := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(ctx, home, "test")
	})
	created, err := client.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug": "archive", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-archive"}}`))
	if err != nil || created.StatusCode() != http.StatusCreated {
		t.Fatalf("createStorage = %v %s", err, created.Body)
	}
	patch := `{"tags": {"project": "atlas"}}`
	if response, err := client.UpdatePathWithBodyWithResponse(ctx, "archive", &apiv1.UpdatePathParams{Path: "atlas/2026/"}, "application/merge-patch+json", strings.NewReader(patch)); err != nil {
		t.Fatalf("updatePath = %v %s", err, response.Body)
	}
	before := listedPaths(t, client)

	for _, refused := range []struct {
		operation, body, field string
	}{
		{"updatePath", `{"tags": {"project": "one", "project": "two"}}`, "tags.project"},
		{"updatePath", `{"description": "a", "description": "b"}`, "description"},
		{"updatePath", `{"description": "a", "tags": {"a": "1", "a": "2"}, "description": "b"}`, "tags.a"},
		{"updatePath", `{"description": "a", "description": "b", "tags": {"a": "1", "a": "2"}}`, "description"},
		{"updatePath", `{"bogus": 1, "tags": {"a": "1", "\u0061": "1"}}`, "tags.a"},
		{"updatePath", `{"": {"x": 1, "x": 2}}`, ".x"},
		{"updatePath", `{"tags": {"": {"x": 1, "x": 2}}}`, "tags..x"},
		{"registerPath", `{"path": "atlas/2027/", "tags": {"a": "1", "a": "2"}}`, "tags.a"},
		{"applyPathBatch", `{"items": [{"path": "a/"}, {"path": "b/"}, {"path": "c/", "attributes": {"seed": 1, "seed": 2}}]}`, "items[2].attributes.seed"},
	} {
		var err error
		switch body := strings.NewReader(refused.body); refused.operation {
		case "updatePath":
			_, err = client.UpdatePathWithBodyWithResponse(ctx, "archive", &apiv1.UpdatePathParams{Path: "atlas/2026/"}, "application/merge-patch+json", body)
		case "registerPath":
			_, err = client.RegisterPathWithBodyWithResponse(ctx, "archive", "application/json", body)
		case "applyPathBatch":
			_, err = client.ApplyPathBatchWithBodyWithResponse(ctx, "archive", "application/json", body)
		}

		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.HTTPStatus() != http.StatusBadRequest || failure.Details()["field"] != refused.field {
			t.Errorf("%s %s = %v, want 400 INVALID_REQUEST naming %s", refused.operation, refused.body, err, refused.field)
		}
	}

	if after := listedPaths(t, client); after != before {
		t.Fatalf("paths after the refusals = %s, before %s", after, before)
	}
}

// listedPaths is listPaths of archive as the wire carries it.
func listedPaths(t *testing.T, client *apiv1.ClientWithResponses) string {
	t.Helper()
	response, err := client.ListPathsWithResponse(t.Context(), "archive", nil)
	if err != nil || response.StatusCode() != http.StatusOK {
		t.Fatalf("listPaths = %v", err)
	}
	return string(response.Body)
}
