// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// inventoryTipMinDuration is the minimum elapsed time for a live listing to trigger the note.
const inventoryTipMinDuration = 2 * time.Second

// inventoryTip writes the last note when both streams go to the same
// terminal after a slow live listing.
func (s *session) inventoryTip(at resolved, suggested string, elapsed time.Duration) {
	if elapsed < inventoryTipMinDuration || s.app.format == formatJSON || s.app.format == formatTSV || !s.app.screen.sameTerminal {
		return
	}

	if at.storage.InventoryID != nil {
		if at.storage.Kind == apiv1.StorageKindFilesystem {
			s.app.note(s.command, "the inventory in use of "+at.label()+" answers faster",
				step{"to read it from that inventory", s.readAgain(at.address(), "")})
		}
		return
	}

	slug := at.label()
	if at.public != nil && at.public.recordedID == nil {
		add := s.app.commandLine(programName+" storage add", at.storage.URI) + " --anonymous"
		if at.public.region != nil && storage.ValidAWSRegion(*at.public.region) {
			add += " --s3-region " + *at.public.region
		}
		s.app.note(s.command, "an inventory makes exploring "+slug+" faster", step{"to add the Bucket", add}, step{"then use the slug printed by storage add", programName + " inventory create SLUG"})
		return
	}
	if at.public != nil {
		slug = *at.public.recordedID
	}
	var steps []step
	if _, err := extid.ParseInventoryID(suggested); err == nil {
		steps = append(steps, step{"to use a completed inventory", s.app.commandLine(programName+" inventory use", suggested)})
	}
	steps = append(steps, step{"to take an inventory", s.app.commandLine(programName+" inventory create", slug)})
	s.app.note(s.command, "an inventory makes exploring "+slug+" faster", steps...)
}
