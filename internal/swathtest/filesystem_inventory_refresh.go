// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"encoding/json"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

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
