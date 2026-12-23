// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/swathtest"
)

func TestNamesOnlyInventoryEntryPages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	record := openV1Record(t)
	created, base := record.InventoryFilesystem(t)
	id := swathtest.StorageIDOf(t, created)
	seedGroupInventory(t, record.backend, id, swathtest.LocalAt(t, swathtest.LocalNames, base))

	below, err := record.backend.Explore.ListEntries(ctx, id, "dir", explore.EntriesRequest{Sort: explore.EntrySortName, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(below.Items) != 2 || below.UnknownLengths() != 2 {
		t.Fatalf("dir page = %+v", below)
	}
	subtree := below.Items[1].Subtree
	if subtree == nil || subtree.Files != 1 || subtree.SizeBytes != nil || subtree.AllocatedBytes != nil {
		t.Fatalf("nested subtree = %+v", subtree)
	}

	for _, direction := range []apiv1.Direction{apiv1.DirectionAsc, apiv1.DirectionDesc} {
		params := apiv1.ListEntriesParams{Source: new(apiv1.SourceInventory), Limit: new(1), Sort: new(apiv1.EntrySortFileSize), Direction: &direction}
		for _, name := range []string{"empty", "a.txt"} {
			response, err := record.Client.ListEntriesWithResponse(ctx, id.String(), &params)
			if err != nil {
				t.Fatal(err)
			}
			page := response.JSON200
			if page == nil || page.Listing.Coverage != apiv1.CoverageFull || len(page.Items) != 1 || page.Items[0].DisplayName != name || page.NextCursor == nil {
				t.Fatal(string(response.Body))
			}
			item := page.Items[0]
			if name == "empty" {
				if len(page.Warnings) != 0 || item.Subtree == nil || item.Subtree.SizeBytes == nil || *item.Subtree.SizeBytes != 0 || item.Subtree.AllocatedBytes != nil {
					t.Fatal(string(response.Body))
				}
			} else if len(page.Warnings) != 1 || page.Warnings[0] != (apiv1.EntryWarning{Code: apiv1.EntryWarningCodeUnknownLengths, Count: 1}) || item.Entry == nil || item.Entry.SizeBytes != nil || item.Entry.AllocatedBytes != nil {
				t.Fatal(string(response.Body))
			}
			params.Cursor = page.NextCursor
		}
	}
}
