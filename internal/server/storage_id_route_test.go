// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestMixedCaseIDReturnsCanonicalResource(t *testing.T) {
	record := newDiskRecord(t, "data")
	created := record.add(t, jsonText(t, map[string]any{
		"kind": "filesystem", "settings": map[string]any{"path": record.path(t, "data")},
	}), http.StatusCreated)
	stored := created["storage"].(map[string]any)
	id := stored["id"].(string)
	if !strings.HasPrefix(id, "fs_") || id != strings.ToLower(id) {
		t.Fatalf("created storage ID = %q, want a lowercase ID with the fs_ prefix", id)
	}

	for _, spelling := range []string{id, strings.ToUpper(id), strings.ToUpper(id[:1]) + id[1:]} {
		status, answer := record.serve(t, http.MethodGet, "/api/v1/storage/"+spelling, "")
		if status != http.StatusOK {
			t.Fatalf("GET storage by ID %q = %d, want %d", spelling, status, http.StatusOK)
		}
		wantJSON(t, answer, jsonText(t, stored))
	}
}
