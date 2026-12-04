// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

// inventoryTip writes the last note when both streams go to the same
// terminal after a live listing.
func (s *session) inventoryTip(at resolved, suggested string) {
	if s.app.format == formatJSON || s.app.format == formatTSV || !s.app.screen.sameTerminal {
		return
	}

	if at.storage.Kind == apiv1.StorageKindBucket && at.storage.InventoryID != nil {
		return
	}

	slug := at.label()
	var steps []step
	if _, err := extid.ParseInventoryID(suggested); err == nil && at.storage.InventoryID == nil {
		steps = append(steps, step{"to use a completed inventory", commandLine(programName+" inventory use", suggested)})
	}
	steps = append(steps, step{"to take an inventory", commandLine(programName+" inventory create", slug)})
	s.app.note(s.command, "an inventory makes exploring "+slug+" faster", steps...)
}
