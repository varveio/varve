// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"net/http"
	"testing"
)

// GCSListing is a copy of the committed listing of the bucket fixture-gcs,
// in a folder of its own.
func GCSListing(t *testing.T) string {
	t.Helper()
	return Copy(t, Dataset(t, GCSObjects))
}

// WantError fails the test unless the answer to what has status wantStatus
// and an error of code whose details hold each of details.
func WantError(t *testing.T, what string, status int, answer map[string]any, wantStatus int, code string, details map[string]any) {
	t.Helper()
	failure, _ := answer["error"].(map[string]any)
	if status != wantStatus || failure == nil || failure["code"] != code {
		t.Fatalf("%s = %d %v, want %d %s", what, status, answer, wantStatus, code)
	}
	wantDetails(t, what, failure, details)
}

// WantImportFailed fails the test unless the answer to what, an import
// (Importing), is a new inventory that failed for its listing (INVALID_INVENTORY),
// and the details of its error hold each of details.
func WantImportFailed(t *testing.T, what string, status int, answer map[string]any, details map[string]any) {
	t.Helper()
	inventory, _ := answer["inventory"].(map[string]any)
	failure, _ := inventory["error"].(map[string]any)
	if status != http.StatusCreated || inventory["status"] != "failed" || failure["code"] != "INVALID_INVENTORY" {
		t.Fatalf("%s = %d %v, want 201 and a failed inventory with INVALID_INVENTORY", what, status, answer)
	}
	wantDetails(t, what, failure, details)
}

func wantDetails(t *testing.T, what string, failure, details map[string]any) {
	t.Helper()
	got, _ := failure["details"].(map[string]any)
	for key, want := range details {
		if got[key] != want {
			t.Errorf("%s: details.%s = %v, want %v (%v)", what, key, got[key], want, got)
		}
	}
}
