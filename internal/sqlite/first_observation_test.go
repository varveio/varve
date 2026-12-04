// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
)

func TestRegistrationObservationReplacementChecksGeneration(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testFilesystem(t, store)
	const path = ""
	now := time.Now().UTC()
	publishObservation(t, store, id, path, directoryObservation(now))

	if _, err := store.ClaimFirstObservation(ctx, id, path, time.Time{}); !errors.Is(err, storage.ErrAlreadyObserved) {
		t.Fatalf("first observation claim = %v, want ErrAlreadyObserved", err)
	}
	claim, err := store.ClaimRegistrationObservation(ctx, id, path, time.Time{}, true)
	if err != nil {
		t.Fatal(err)
	}

	// Publish a regular refresh after the claim but before the repeat can publish.
	winner := directoryObservation(now.Add(time.Second))
	publishObservation(t, store, id, path, winner)
	replacement := directoryObservation(now.Add(2 * time.Second))
	if published, err := store.PublishRegistrationObservation(ctx, id, path, claim, replacement, true); err != nil || published {
		t.Fatalf("stale replacement published = %t, %v, want false, nil", published, err)
	}
	row, err := store.GetRegisteredPath(ctx, id.Owner(), path)
	if err != nil || row.Observation == nil || !row.Observation.ObservedAt.Equal(winner.ObservedAt) {
		t.Fatalf("observation = %+v, %v, want refresh at %s", row.Observation, err, winner.ObservedAt)
	}

	claim, err = store.ClaimRegistrationObservation(ctx, id, path, claim.RegisteredAt, true)
	if err != nil {
		t.Fatal(err)
	}
	if published, err := store.PublishRegistrationObservation(ctx, id, path, claim, replacement, true); err != nil || !published {
		t.Fatalf("current replacement published = %t, %v, want true, nil", published, err)
	}
	if published, err := store.PublishRegistrationObservation(ctx, id, path, claim, winner, true); err != nil || published {
		t.Fatalf("reused replacement claim published = %t, %v, want false, nil", published, err)
	}
}

func TestFirstObservationRejectsReplacementWithSameRegistrationTime(t *testing.T) {
	ctx := t.Context()
	store := testStore(t)
	id := testFilesystem(t, store)
	const path = "atlas"
	registeredAt := time.Unix(1700000000, 123456700).UTC()
	register := func() {
		t.Helper()
		if created, err := store.RegisterPathWithMetadata(ctx, id, path, storage.RegisterPathInput{}, registeredAt); err != nil || !created {
			t.Fatalf("register = %t, %v, want true, nil", created, err)
		}
	}
	register()
	claim, err := store.ClaimFirstObservation(ctx, id, path, registeredAt)
	if err != nil {
		t.Fatal(err)
	}

	// Release publication only after the replacement registration commits.
	replacementCommitted := make(chan struct{})
	type publication struct {
		published bool
		err       error
	}
	result := make(chan publication, 1)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-replacementCommitted:
		}
		published, err := store.PublishFirstObservation(ctx, id, path, claim, directoryObservation(registeredAt), registeredAt)
		result <- publication{published: published, err: err}
	}()
	if _, err := store.UnregisterPath(ctx, storage.NamedStorage{ID: id}, path, true, func(storage.MetadataState) error {
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	register()
	close(replacementCommitted)

	got := <-result
	if got.published || !errors.Is(got.err, storage.ErrRegistrationGone) {
		t.Fatalf("stale first observation published = %t, %v, want false, ErrRegistrationGone", got.published, got.err)
	}
	row, err := store.GetRegisteredPath(ctx, id.Owner(), path)
	if err != nil || row.Observation != nil || !row.RegisteredAt.Equal(registeredAt) {
		t.Fatalf("replacement = %+v, %v, want unobserved with registered_at %v", row, err, registeredAt)
	}
}
