// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAnUnfinishedCommittedInventoryIsShown records inventories a client
// commits, received and external, in each status without a result, and reads
// each one alone, in the list and in the list of its status. No process carries
// one that is active, so the first read settles it: interrupted, or canceled
// when that was asked for. Each is then shown with no attempt and no result.
func TestAnUnfinishedCommittedInventoryIsShown(t *testing.T) {
	record := newListerRecord(t)
	_, inUseFolder := record.CompletedListing(t)
	db, err := sql.Open("sqlite", record.home.DatabasePath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, status := range []struct {
		name                                     string
		started, finished, canceled, interrupted any
		listingError                             any
		ends, member                             string
	}{
		{name: "pending", ends: "interrupted", member: "interruption_reason"},
		{name: "running", started: 1, ends: "interrupted", member: "interruption_reason"},
		{name: "canceling", started: 1, canceled: 1, ends: "canceled", member: "cancel_requested_at"},
		{name: "interrupted", started: 1, finished: 2, interrupted: "process_lost", member: "interruption_reason"},
		{name: "failed", started: 1, finished: 2, listingError: `{"code":"LISTING_FAILED","details":{"reason":"incomplete"}}`, member: "error"},
		{name: "canceled", started: 1, finished: 2, canceled: 1, member: "cancel_requested_at"},
	} {
		if status.ends == "" {
			status.ends = status.name
		}
		for _, kept := range []struct {
			ownership, origin string
			location          any
		}{{"received", "client", nil}, {"received", "imported", nil}, {"external", "imported", inUseFolder}} {
			t.Run(status.name+" "+kept.ownership+" "+kept.origin, func(t *testing.T) {
				id := extid.Payload{0: 0xc0, 11: 1}
				if _, err := db.ExecContext(t.Context(), `INSERT INTO inventories
					(inventory_id, storage_pk, origin, ownership, location, created_at, status, attempt_started_at, finished_at, cancel_requested_at, interruption_reason, listing_error)
					SELECT ?, storage_pk, ?, ?, ?, 1, ?, ?, ?, ?, ?, ? FROM storages WHERE slug = 'work'`,
					id[:], kept.origin, kept.ownership, kept.location, status.name, status.started, status.finished, status.canceled, status.interrupted, status.listingError); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if _, err := db.ExecContext(t.Context(), `DELETE FROM inventories WHERE inventory_id = ?`, id[:]); err != nil {
						t.Error(err)
					}
				}()

				named := extid.NewInventoryID(id).String()
				code, shown := record.serve(http.MethodGet, "/api/v1/inventories/"+named, "")
				if code != http.StatusOK || shown["status"] != status.ends || shown["origin"] != kept.origin || shown["attempt"] != nil || shown["result"] != nil {
					t.Fatalf("getInventory = %d %v, want it %s without an attempt or a result", code, shown, status.ends)
				}
				if shown[status.member] == nil {
					t.Errorf("getInventory = %v, want its %s", shown, status.member)
				}
				if status.ends == "interrupted" {
					code, answer := record.serve(http.MethodPost, "/api/v1/inventories/"+named+"/resume", "")
					swathtest.WantError(t, "resumeInventory", code, answer, http.StatusConflict, "INVENTORY_NOT_RESUMABLE", map[string]any{"inventory_id": named, "status": "interrupted", "reason": "committed_listing"})
				}
				for route, count := range map[string]int{
					"/api/v1/inventories":                                    2,
					"/api/v1/inventories?storage=work":                       2,
					"/api/v1/inventories?storage=work&status=" + status.ends: 1,
				} {
					code, listed := record.serve(http.MethodGet, route, "")
					items, _ := listed["items"].([]any)
					if code != http.StatusOK || len(items) != count {
						t.Fatalf("GET %s = %d %v, want %d inventories", route, code, listed, count)
					}
					found := false
					for _, item := range items {
						item := item.(map[string]any)
						found = found || item["id"] == named && item["status"] == status.ends
					}
					if !found {
						t.Errorf("GET %s = %v, want %s %s", route, listed, named, status.ends)
					}
				}
			})
		}
	}
}
