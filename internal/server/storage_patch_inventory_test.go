// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
)

// Null beside other members, on a storage with no inventory in use,
// changes nothing but those members.
func TestUpdateStorageInventoryNullWithNoneInUse(t *testing.T) {
	record := newPatchRecord(t)
	want := record.get(t, "work")
	want["description"] = "Updated"

	answer := record.patch(t, "work", `{"inventory_id":null,"description":"Updated"}`)
	wantJSON(t, without(answer, "updated_at"), jsonText(t, without(want, "updated_at")))
}

func TestUpdateStorageWithoutInventoryID(t *testing.T) {
	record := newPatchRecord(t)
	want := record.get(t, "work")
	want["description"] = "Updated"

	answer := record.patch(t, "work", `{"description":"Updated"}`)
	wantJSON(t, without(answer, "updated_at"), jsonText(t, without(want, "updated_at")))
	wantJSON(t, record.get(t, "work"), jsonText(t, answer))
}
