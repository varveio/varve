// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "github.com/spf13/cobra"

// noteUnreadEntries reports counted unread entries where they alone qualify the figures.
func (a *app) noteUnreadEntries(command *cobra.Command, count int64, inInventory bool) {
	a.note(command, unreadEntriesNote(count, inInventory))
}

func unreadEntriesNote(count int64, inInventory bool) string {
	note := unreadEntriesText(count)
	if inInventory {
		note += " in this inventory"
	}
	return note
}

// unreadEntriesText is the general form of the unread note without its
// "note: ": "N entries could not be read", "entry" for one.
func unreadEntriesText(count int64) string {
	unit := "entries"
	if count == 1 {
		unit = "entry"
	}
	return FormatCount(count) + " " + unit + " could not be read"
}

// noteOtherDisks reports verified mount boundaries in the answer's scope.
func (a *app) noteOtherDisks(command *cobra.Command, count int64) {
	switch {
	case count == 1:
		a.note(command, "1 folder here is on another disk and is not counted")
	case count > 1:
		a.note(command, FormatCount(count)+" folders here are on other disks and are not counted")
	}
}
