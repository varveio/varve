// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// resumeAttempt makes the interrupted inventory id pending at attempt,
// carrying on from the checkpoint when carriesOn.
func resumeAttempt(t *testing.T, store *Store, storageID extid.StorageID, id extid.Payload, attempt int64, carriesOn bool) {
	t.Helper()
	resume := storage.ListingResume{ID: id, StorageID: storageID, Attempt: attempt - 1, CarriesOn: carriesOn}
	if _, changed, err := store.ResumeListing(context.Background(), resume); err != nil || !changed {
		t.Fatalf("resume to attempt %d = (%t, %v)", attempt, changed, err)
	}
}
