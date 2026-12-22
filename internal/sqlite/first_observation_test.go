// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// TestFirstObservationClaimRefusesAMalformedRegistrationTime claims a
// registration whose stored registered_at is not a time, by its key and by
// none: the claim fails, so nothing can be published to the row.
func TestFirstObservationClaimRefusesAMalformedRegistrationTime(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testFilesystem(t, store)
	const path = "atlas"
	registerTestPath(t, store, id, path, storage.RegisterPathInput{}, time.Now().UTC())
	state, err := store.GetMetadataState(ctx, id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE paths SET registered_at = 'not a time' WHERE path = ?", path); err != nil {
		t.Fatal(err)
	}

	for _, key := range []storage.RegistrationKey{0, state.RegistrationKey} {
		if claim, err := store.ClaimRegistrationObservation(ctx, id, path, key, false); err == nil {
			t.Fatalf("claim by key %d = %+v, want an error", key, claim)
		}
	}
}
