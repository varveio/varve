// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// RefreshPaths refreshes each registered path of a Filesystem, with the
// registered paths under it, through refresher, and returns the refreshes in
// order. A refresh that fails fails the test.
func RefreshPaths(ctx context.Context, t *testing.T, refresher *storage.Refresher, id extid.StorageID, request storage.PathRefreshRequest, paths ...string) []storage.PathRefreshResult {
	t.Helper()
	results := make([]storage.PathRefreshResult, 0, len(paths))
	for _, path := range paths {
		result, err := refresher.RefreshPath(ctx, id, path, request)
		if err != nil {
			t.Fatalf("refresh %q = %v", path, err)
		}
		results = append(results, result)
	}
	return results
}

// From is a refresh request naming its source.
func From(source storage.EntrySource) storage.PathRefreshRequest {
	return storage.PathRefreshRequest{Source: &source}
}

// RefreshableDatasetAt is a local fixture recorded as a listing of root
// kept to its filesystem, as varve's own listings are: the one kind of
// Filesystem listing a refresh reads.
func RefreshableDatasetAt(t *testing.T, fixture, root string) string {
	t.Helper()
	directory := LocalAt(t, fixture, root)
	EditManifest(t, directory, func(manifest map[string]any) {
		Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	return directory
}

// AsJSON is a published value as text, so two values with unexported or
// map fields compare whole.
func AsJSON(t *testing.T, value any) string {
	t.Helper()

	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
