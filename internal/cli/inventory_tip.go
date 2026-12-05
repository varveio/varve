// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

// inventoryTipMinDuration is the minimum elapsed time for a live listing to trigger the note.
const inventoryTipMinDuration = 2 * time.Second

// inventoryTip writes the last note when both streams go to the same
// terminal after a slow live listing.
func (s *session) inventoryTip(at resolved, suggested string, elapsed time.Duration) {
	if elapsed < inventoryTipMinDuration || s.app.format == formatJSON || s.app.format == formatTSV || !s.app.screen.sameTerminal {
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
