// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/swathtest"
)

// TestImportRecordsNoFailedAdmissionAsTheListings imports a listing and
// puts it in use, with each of the import's reads of it in turn not
// admitted (listingread.Options.Admit). The failure is the server's, not
// the listing's: the import fails as INTERNAL, no inventory records it as
// its use_error, and the same import, admitted, puts the listing in use.
func TestImportRecordsNoFailedAdmissionAsTheListings(t *testing.T) {
	listing := swathtest.GCSListing(t)
	var asked, failAt atomic.Int64
	hook := func(context.Context) (func(), error) {
		if asked.Add(1) == failAt.Load() {
			return nil, errors.New("no turn")
		}
		return func() {}, nil
	}
	importing := func(t *testing.T, record wiredRecord) (int, map[string]any) {
		return record.Importing(t, "fixture-gcs", map[string]any{"location": listing, "use": true})
	}

	record := newWiredRecordReading(t, listingread.Options{Admit: hook})
	record.AddGCSBucket(t, "fixture-gcs")
	if status, answer := importing(t, record); status != http.StatusCreated {
		t.Fatalf("importInventory = %d %v", status, answer)
	}
	reads := asked.Load()
	if reads < 2 {
		t.Fatalf("an import and its use asked %d admissions, want one for each read", reads)
	}

	for read := int64(1); read <= reads; read++ {
		record := newWiredRecordReading(t, listingread.Options{Admit: hook})
		record.AddGCSBucket(t, "fixture-gcs")
		asked.Store(0)
		failAt.Store(read)
		status, answer := importing(t, record)
		swathtest.WantError(t, "importInventory", status, answer, http.StatusInternalServerError, "INTERNAL", nil)

		status, answer = record.Call(t, http.MethodGet, "/api/v1/inventories?storage=fixture-gcs", "")
		if status != http.StatusOK {
			t.Fatalf("listInventories = %d %v", status, answer)
		}
		items, _ := answer["items"].([]any)
		for _, item := range items {
			if kept := item.(map[string]any); kept["use_error"] != nil {
				t.Errorf("read %d not admitted: use_error = %v, want none", read, kept["use_error"])
			}
		}

		failAt.Store(0)
		status, answer = importing(t, record)
		if inventory, _ := answer["inventory"].(map[string]any); status >= 300 || inventory["in_use"] != true {
			t.Errorf("read %d: the import once admitted = %d %v, want it in use", read, status, answer)
		}
	}
}
