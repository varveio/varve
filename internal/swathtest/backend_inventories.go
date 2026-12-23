// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "testing"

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
	got, _ := failure["details"].(map[string]any)
	for key, want := range details {
		if got[key] != want {
			t.Errorf("%s: details.%s = %v, want %v (%v)", what, key, got[key], want, got)
		}
	}
}
