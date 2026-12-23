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

// TestResumeAnswersAnActiveListingBeforeAnotherMachine resumes an
// interrupted inventory of a Filesystem that both has another listing
// running and is now of another machine: resumeInventory's check 3 comes
// before its check 4, so the answer is INVENTORY_ACTIVE, not
// ON_OTHER_MACHINE.
func TestResumeAnswersAnActiveListingBeforeAnotherMachine(t *testing.T) {
	skipWithoutSIGTERM(t)
	record := newListerRecord(t)
	id := record.recordOrphan(t)
	if interrupted := record.Inventory(t, id); interrupted["status"] != "interrupted" {
		t.Fatalf("the orphan reads %v", interrupted)
	}
	t.Setenv(hangingListerVariable, "1")
	record.startListing(t)

	storageID, err := extid.ParseStorageID(record.Inventory(t, id)["storage_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	moveToMachine(t, db, storageID.Payload, "elsewhere")

	status, answer := record.attempt(t, id, "resume")
	swathtest.WantError(t, "resumeInventory of a listed Filesystem of another machine", status, answer, http.StatusConflict, "INVENTORY_ACTIVE", nil)
}
