// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"testing"
	"time"
)

// A stored modification time is answered with the digits the record holds,
// and a listed one to the microsecond.
func TestStoredTimesKeepTheirDigitsAndListedTimesAreCut(t *testing.T) {
	modified := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	cut := time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)

	if got := listingTime(&modified); got == nil || !got.Equal(modified) {
		t.Errorf("stored time = %v, want %v", got, modified)
	}
	if got := listedTime(&modified); got == nil || !got.Equal(cut) {
		t.Errorf("listed time = %v, want %v", got, cut)
	}
	outside := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if listingTime(&outside) != nil || listedTime(&outside) != nil || listingTime(nil) != nil || listedTime(nil) != nil {
		t.Error("a time outside the years 1 to 9999, or none, is answered")
	}
}
