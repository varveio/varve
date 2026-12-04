// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"bytes"
	"errors"

	"github.com/varveio/varve/internal/wire"
)

// UnmarshalJSON refuses a null body or member and rejects unknown request
// members. Every member is optional: an absent one was not given. An
// omitted body never reaches it.
func (request *RefreshRequest) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return errors.New("the body is null")
	}

	body := struct {
		Source              optionalMember `json:"source"`
		InventoryID         optionalMember `json:"inventory_id"`
		ExpectedInventoryID optionalMember `json:"expected_inventory_id"`
		RequireFull         optionalMember `json:"require_full"`
		MaxDurationSeconds  optionalMember `json:"max_duration_seconds"`
		MaxEntryCount       optionalMember `json:"max_entry_count"`
		Anonymous           optionalMember `json:"anonymous"`
	}{
		Source:              optionalMember{"source", &request.Source},
		InventoryID:         optionalMember{"inventory_id", &request.InventoryID},
		ExpectedInventoryID: optionalMember{"expected_inventory_id", &request.ExpectedInventoryID},
		RequireFull:         optionalMember{"require_full", &request.RequireFull},
		MaxDurationSeconds:  optionalMember{"max_duration_seconds", &request.MaxDurationSeconds},
		MaxEntryCount:       optionalMember{"max_entry_count", &request.MaxEntryCount},
		Anonymous:           optionalMember{"anonymous", &request.Anonymous},
	}
	return wire.UnmarshalClosed(data, &body)
}
