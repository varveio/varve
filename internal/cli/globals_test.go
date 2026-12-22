// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"
	"testing"
)

// TestCompletionOffersTakenGlobals completes a flag of status, which
// takes neither TSV nor wide, so neither --no-header nor --no-truncate, and of
// ls, which takes both.
func TestCompletionOffersTakenGlobals(t *testing.T) {
	if got, want := completions(t, "status", "--no"), []string{"--no-color"}; !slices.Equal(got, want) {
		t.Errorf("varve status --no completes %q, want %q", got, want)
	}

	want := []string{"--no-color", "--no-header", "--no-truncate"}
	if got := completions(t, "ls", "--no"); !slices.Equal(got, want) {
		t.Errorf("varve ls --no completes %q, want %q", got, want)
	}
}
