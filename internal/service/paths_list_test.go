// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/server"
)

// TestListPathsThroughTheComposedBackend lists a Bucket's registered paths
// through the backend the command line composes, and a read of a home with
// no record creates nothing in it.
func TestListPathsThroughTheComposedBackend(t *testing.T) {
	home := Home(filepath.Join(t.TempDir(), "home"))
	client := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(t.Context(), home, "test")
	})
	ctx := t.Context()

	created, err := client.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug": "results", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-results"}}`))
	if err != nil || created.StatusCode() != http.StatusCreated {
		t.Fatalf("createStorage = %v %s", err, created.Body)
	}
	for _, key := range []string{"runs/", "runs/42", "run"} {
		registered, err := client.RegisterPathWithResponse(ctx, "results", apiv1.CreatePathRequest{Path: key})
		if err != nil || registered.StatusCode() != http.StatusCreated {
			t.Fatalf("createPath %q = %v %s", key, err, registered.Body)
		}
	}

	ancestor, nearest := "runs", true
	page, err := client.ListPathsWithResponse(ctx, "results", &apiv1.ListPathsParams{UnderPath: &ancestor, NearestDescendants: &nearest})
	if err != nil || page.JSON200 == nil {
		t.Fatalf("listPaths = %v %s", err, page.Body)
	}
	if len(page.JSON200.Items) != 1 || page.JSON200.Items[0].Path != "runs/" || page.JSON200.Total != 1 || page.JSON200.NextCursor != nil {
		t.Fatalf("listPaths = %s", page.Body)
	}

	empty := Home(filepath.Join(t.TempDir(), "empty"))
	reader := openWired(t, func() (server.Backend, func() error, error) {
		return OpenReadBackend(t.Context(), empty, "test")
	})
	_, err = reader.ListPathsWithResponse(ctx, "results", nil)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotFound || failure.HTTPStatus() != http.StatusNotFound {
		t.Fatalf("listPaths of an empty home = %v", err)
	}
	if _, err := os.Stat(string(empty)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the read created the home: %v", err)
	}
}
