// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshHarness is a Filesystem over a temporary folder, served by the v1
// handler of the production backend over a real record.
type refreshHarness struct {
	v1   *apiv1.ClientWithResponses
	id   extid.StorageID
	root string
	home Home
}

// register registers each path with no first observation.
func (harness refreshHarness) register(t *testing.T, paths ...string) {
	t.Helper()
	off := false
	for _, path := range paths {
		response, err := harness.v1.RegisterPathWithResponse(t.Context(), harness.id.String(), apiv1.CreatePathRequest{Path: path, Refresh: &off})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode() != http.StatusCreated {
			t.Fatalf("register %q = %d %s", path, response.StatusCode(), response.Body)
		}
	}
}

// refresh posts body to refreshPath of path and answers the status and the
// decoded body.
func (harness refreshHarness) refresh(t *testing.T, ctx context.Context, storage, path, body string) (int, map[string]any) {
	t.Helper()
	response, err := harness.v1.RefreshPathWithBodyWithResponse(ctx, storage, &apiv1.RefreshPathParams{Path: path}, "application/json", strings.NewReader(body))
	var failure *apierr.Error
	if errors.As(err, &failure) {
		details := map[string]any{}
		for key, value := range failure.Details() {
			details[key] = value
		}
		// The client gives the error's details as Go values; the wire's
		// numbers are decoded as JSON decodes them.
		wire, err := json.Marshal(map[string]any{"error": map[string]any{"code": string(failure.Code()), "details": details}})
		if err != nil {
			t.Fatal(err)
		}
		return failure.HTTPStatus(), swathtest.Decoded(t, wire)
	}
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode(), swathtest.Decoded(t, response.Body)
}

// path is getPath's body for path.
func (harness refreshHarness) path(t *testing.T, path string) map[string]any {
	t.Helper()
	response, err := harness.v1.GetPathWithResponse(t.Context(), harness.id.String(), &apiv1.GetPathParams{Path: path})
	if err != nil || response.StatusCode() != http.StatusOK {
		t.Fatalf("get %q = %v %s", path, err, response.Body)
	}
	return swathtest.Decoded(t, response.Body)
}
