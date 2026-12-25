// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"reflect"
	"testing"
)

func TestStoredListingError(t *testing.T) {
	failure := &InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "denied"}}
	stored, err := ListingSettlement{Status: InventoryFailed, ListingError: failure}.StoredListingError()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ListingErrorOf(InventoryFailed, stored); err != nil || !reflect.DeepEqual(got, failure) {
		t.Errorf("read back %+v, %v from %s", got, err, stored)
	}

	for _, settlement := range []ListingSettlement{{Status: InventoryFailed}, {Status: InventoryFailed, ListingError: &InventoryError{}}} {
		if _, err := settlement.StoredListingError(); err == nil {
			t.Errorf("a failed settlement with %+v is accepted", settlement.ListingError)
		}
	}
	if stored, err := (ListingSettlement{Status: InventoryCompleted}).StoredListingError(); stored != nil || err != nil {
		t.Errorf("a completed settlement stores %s, %v", stored, err)
	}
	if got, err := ListingErrorOf(InventoryCompleted, nil); got != nil || err != nil {
		t.Errorf("a completed inventory has %+v, %v", got, err)
	}
	for _, stored := range [][]byte{nil, []byte(""), []byte("{}"), []byte("[")} {
		if _, err := ListingErrorOf(InventoryFailed, stored); err == nil {
			t.Errorf("a failed inventory with %q is accepted", stored)
		}
	}

	// The refusal of a code that is not text names the stored field.
	const want = "database contains an invalid inventory listing error: json: cannot unmarshal number into Go struct field storedInventoryError.code of type string"
	if _, err := ListingErrorOf(InventoryFailed, []byte(`{"code":123,"details":{}}`)); err == nil || err.Error() != want {
		t.Errorf("a code that is a number is refused with %v, want %s", err, want)
	}
}
