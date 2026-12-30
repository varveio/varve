// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// listingSettlementRules are the rules of the settlements no store may
// write (storage.ListingSettlement.Check). What a store writes of the
// others is Inventories/ListingSettlement's.
var listingSettlementRules = []rule{
	{"Arguments", testSettlementArguments, core},
}

// testSettlementArguments settles a completed listing with both a use and a
// use refusal, and one without a result. Each is refused and nothing is
// written.
func testSettlementArguments(t *testing.T, s *suite) {
	r := newRecord(t, s)
	lake := r.addBucket(r.gcsBucket("lake", "lake"))
	listing := r.running(lake, 1)
	before := r.everything()

	result := listingResult(1, 2)
	settled, _, err := r.settle(storage.ListingSettlement{
		ID:         listing.ID,
		StorageID:  lake,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: at(3),
		Result:     result,
		Use: &storage.InventoryUse{
			StorageID:   lake,
			InventoryID: listing.ID,
			Handle: storage.InventoryHandleRecord{
				Location:       "listing",
				ManifestSHA256: result.ManifestSHA256,
				PublishedAt:    at(2),
				Snapshot:       []byte("{}"),
			},
			Read: storage.PathRead{
				StorageID:   lake,
				Source:      storage.ObservationSourceInventory,
				InventoryID: &listing.ID,
				Run:         result.ManifestSHA256,
				BeganAt:     at(2),
				EndedAt:     at(2),
				Captured:    map[string]bool{"": true},
				Found:       map[string]storage.ObservationRecord{"": subtree(observation.KindPrefix, 2, 2, 20, nil, 0)},
			},
		},
		UseRefusal: &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable}},
	})
	if err == nil || settled {
		t.Errorf("SettleListing with a use and a use refusal = (%t, %v), want a refusal", settled, err)
	}
	wantHeld(t, "after the refusal", r.everything(), before)

	settled, _, err = r.settle(storage.ListingSettlement{ID: listing.ID, StorageID: lake, Attempt: 1, Status: storage.InventoryCompleted, FinishedAt: at(3)})
	if err == nil || settled {
		t.Errorf("SettleListing of a completed listing without a result = (%t, %v), want a refusal", settled, err)
	}
	wantHeld(t, "after the refusal of no result", r.everything(), before)
}

// externalInventoryRules are the rules of the external inventories no
// store may record or look up (storage.ExternalInventory.Check,
// storage.CheckManifestSHA256).
var externalInventoryRules = []rule{
	{"ManifestDigest", testExternalManifestDigest, core},
}

// testExternalManifestDigest records and looks up an external inventory by a
// manifest that is not 64 lowercase hexadecimal digits. Each is refused and
// writes nothing.
func testExternalManifestDigest(t *testing.T, s *suite) {
	for _, test := range []struct{ name, digest string }{
		{"Uppercase", strings.Repeat("AB", 32)},
		{"NotHexadecimal", strings.Repeat("xy", 32)},
		{"Prefixed", "sha256:" + manifest(1)},
		{"Short", "abc"},
		{"Empty", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := newRecord(t, s)
			lake := r.addBucket(r.gcsBucket("lake", "lake"))
			held := r.everything()
			if _, found, err := r.store.FindExternalInventory(r.ctx(), lake, "gs://inventories/lake", test.digest); err == nil {
				t.Errorf("FindExternalInventory = (%t, nil), want a refusal", found)
			}
			_, created, err := r.store.InsertExternalInventory(r.ctx(), storage.ExternalInventory{
				ID:         r.payload('i'),
				StorageID:  lake,
				Location:   "gs://inventories/lake",
				ImportedAt: at(1),
				Snapshot:   []byte("{}"),
				Result: storage.InventoryResult{
					Coverage:          storage.InventoryCoverageFull,
					FileCount:         new(int64(3)),
					SizeBytes:         new(int64(30)),
					ListingStartedAt:  new(at(1)),
					ListingFinishedAt: at(1),
					ManifestSHA256:    test.digest,
				},
			})
			if err == nil {
				t.Errorf("InsertExternalInventory = (%t, nil), want a refusal", created)
			}
			if _, total, err := r.store.ListInventoryRecords(r.ctx(), storage.InventoryFilter{}, nil, 10); err != nil || total != 0 {
				t.Errorf("ListInventoryRecords after the refusals = (%d, %v), want no inventory", total, err)
			}
			wantHeld(t, "after the refusals", r.everything(), held)
		})
	}
}
