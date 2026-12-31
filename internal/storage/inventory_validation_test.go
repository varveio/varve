// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func TestCheckReceivedListingEnforcesDomainRules(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Minute)
	finished := now
	sid := extid.StorageID{Type: extid.Bucket, Payload: extid.Payload{1}}
	digest := strings.Repeat("a", 64)

	base := storage.ImportedListing{
		ManifestSHA256:    digest,
		OfStorage:         true,
		Whole:             true,
		ListingStartedAt:  &started,
		ListingFinishedAt: &finished,
		Provenance:        storage.ProvenanceListing,
		TimeBasis:         storage.TimeBasisListing,
		StatedBytes:       1024,
	}

	// Valid client whole-storage listing passes.
	if err := storage.CheckReceivedListing(sid, base, storage.ReceivedListingTerms{
		ManifestSHA256: digest,
		MaxBytes:       4096,
		Now:            now,
	}); err != nil {
		t.Fatalf("valid listing rejected: %v", err)
	}

	// Scoped client listing is refused with INVALID_INVENTORY (reason: scoped).
	scoped := base
	scoped.Whole = false
	scoped.ScopePrefix = "logs/"
	err := storage.CheckReceivedListing(sid, scoped, storage.ReceivedListingTerms{
		ManifestSHA256: digest,
		Imported:       false,
		MaxBytes:       4096,
		Now:            now,
	})
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInvalidInventory || apiErr.Details()["reason"] != string(storage.InventoryScoped) {
		t.Fatalf("scoped client listing error = %v, want INVALID_INVENTORY scoped", err)
	}
	invErr, known := storage.CommitFailureError(err)
	if !known || invErr.Code != string(apierr.CodeInvalidInventory) {
		t.Fatalf("CommitFailureError = (%+v, %v), want known INVALID_INVENTORY", invErr, known)
	}

	// Future timestamp is refused with ends_in_future.
	future := base
	futureEnd := now.Add(30 * time.Minute)
	future.ListingFinishedAt = &futureEnd
	err = storage.CheckReceivedListing(sid, future, storage.ReceivedListingTerms{
		ManifestSHA256: digest,
		MaxBytes:       4096,
		Now:            now,
	})
	if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInvalidInventory || apiErr.Details()["reason"] != string(storage.InventoryEndsInFuture) {
		t.Fatalf("future listing error = %v, want INVALID_INVENTORY ends_in_future", err)
	}

	// Repeat digest mismatch returns INVALID_INVENTORY digest_mismatch.
	rec := storage.InventoryRecord{
		StorageID:               sid,
		CommittedManifestSHA256: digest,
	}
	_, err = storage.CheckCommitRepeat(sid, rec, storage.InventoryCommitRequest{
		ManifestSHA256: strings.Repeat("b", 64),
	})
	if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInvalidInventory || apiErr.Details()["reason"] != string(storage.InventoryDigestMismatch) {
		t.Fatalf("repeat digest mismatch error = %v, want INVALID_INVENTORY digest_mismatch", err)
	}
}
