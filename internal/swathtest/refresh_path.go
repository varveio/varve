// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
)

// Decoded is the JSON object body holds; the test fails on any other.
func Decoded(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return value
}

// At is the member a dotted name reaches in value, nil when there is none.
func At(value any, name string) any {
	for _, member := range strings.Split(name, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[member]
	}
	return value
}

// RefreshHarness is a Filesystem over a temporary folder, served by the v1
// handler of a composed backend over a real record.
type RefreshHarness struct {
	V1   *apiv1.ClientWithResponses
	ID   extid.StorageID
	Root string
	Home string
}

// WiredRefreshHarness builds a RefreshHarness for Filesystem id at root over
// the backend open returns.
func WiredRefreshHarness(t *testing.T, home string, id extid.StorageID, root string, open func() (server.Backend, func() error, error)) RefreshHarness {
	t.Helper()
	return RefreshHarness{V1: OpenWired(t, open), ID: id, Root: root, Home: home}
}

// DatabasePath is the record database, db/varve.db in Home.
func (harness RefreshHarness) DatabasePath() string {
	return filepath.Join(harness.Home, "db", "varve.db")
}

// Write makes the files of a tree under Root, each of its size in bytes.
func (harness RefreshHarness) Write(t *testing.T, files map[string]int) {
	t.Helper()
	for name, size := range files {
		path := filepath.Join(harness.Root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Register registers each path with no first observation.
func (harness RefreshHarness) Register(t *testing.T, paths ...string) {
	t.Helper()
	off := false
	for _, path := range paths {
		response, err := harness.V1.RegisterPathWithResponse(t.Context(), harness.ID.String(), apiv1.CreatePathRequest{Path: path, Refresh: &off})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode() != http.StatusCreated {
			t.Fatalf("register %q = %d %s", path, response.StatusCode(), response.Body)
		}
	}
}

// Refresh posts body to refreshPath of path and returns the status and decoded
// JSON body.
func (harness RefreshHarness) Refresh(t *testing.T, ctx context.Context, storage, path, body string) (int, map[string]any) {
	t.Helper()
	response, err := harness.V1.RefreshPathWithBodyWithResponse(ctx, storage, &apiv1.RefreshPathParams{Path: path}, "application/json", strings.NewReader(body))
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
		return failure.HTTPStatus(), Decoded(t, wire)
	}
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode(), Decoded(t, response.Body)
}

// Path returns getPath's decoded JSON body for path.
func (harness RefreshHarness) Path(t *testing.T, path string) map[string]any {
	t.Helper()
	response, err := harness.V1.GetPathWithResponse(t.Context(), harness.ID.String(), &apiv1.GetPathParams{Path: path})
	if err != nil || response.StatusCode() != http.StatusOK {
		t.Fatalf("get %q = %v %s", path, err, response.Body)
	}
	return Decoded(t, response.Body)
}
