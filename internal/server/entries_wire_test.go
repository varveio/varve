// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
)

// TestEntryPageExcludedBelowIsTruncated maps a page whose listing left an
// entry under the level out by design to truncated coverage, with its rows
// and no unread_entries warning; the same page without it is full.
func TestEntryPageExcludedBelowIsTruncated(t *testing.T) {
	name := "a.txt"
	page := explore.EntryPage{
		Items:      []explore.Entry{{Path: &name, Name: []byte(name), Kind: explore.EntryKindFile}},
		Source:     storage.EntrySourceLive,
		ObservedAt: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
	}

	full, err := entryPageFromDomain(page, false)
	if err != nil || full.Listing.Coverage != apiv1.CoverageFull {
		t.Fatalf("page = (%+v, %v), want full coverage", full.Listing, err)
	}

	page.ExcludedBelow = true
	body, err := entryPageFromDomain(page, false)
	if err != nil || body.Listing.Coverage != apiv1.CoverageTruncated || len(body.Items) != 1 || len(body.Warnings) != 0 {
		t.Fatalf("page with an excluded entry = (%+v, %v), want its row, truncated coverage and no warning", body, err)
	}
}

// TestEntryPageMembersAreLeftOutNullOrEmpty holds the page's prices and an
// entry's cost and tags to the rule of a member left out: left out where
// it does not apply, null where it applies and has no value, and {} for
// an entry that no tag applies to.
func TestEntryPageMembersAreLeftOutNullOrEmpty(t *testing.T) {
	name := "a.txt"
	page := explore.EntryPage{
		Items: []explore.Entry{
			{Path: &name, Name: []byte(name), Kind: explore.EntryKindObject},
			{Name: []byte{0xff}, Key: []byte{0xff}, Kind: explore.EntryKindObject},
		},
		Source:     storage.EntrySourceLive,
		ObservedAt: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
	}

	for _, test := range []struct {
		priced bool
		want   string
	}{
		{false, `pricing=- named=[{} -] raw=[- -]`},
		{true, `pricing=null named=[{} null] raw=[- null]`},
	} {
		body, err := entryPageFromDomain(page, test.priced)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		var top map[string]json.RawMessage
		if json.Unmarshal(encoded, &wire) != nil || json.Unmarshal(encoded, &top) != nil {
			t.Fatalf("page %s", encoded)
		}
		shown := func(object map[string]json.RawMessage, name string) string {
			if value, present := object[name]; present {
				return string(value)
			}
			return "-"
		}
		got := fmt.Sprintf("pricing=%s named=[%s %s] raw=[%s %s]", shown(top, "pricing"),
			shown(wire.Items[0], "effective_tags"), shown(wire.Items[0], "estimated_storage_cost"),
			shown(wire.Items[1], "effective_tags"), shown(wire.Items[1], "estimated_storage_cost"))
		if got != test.want {
			t.Errorf("priced %v: %s, want %s", test.priced, got, test.want)
		}
	}
}

func TestUnreadableFolderHasIssueWithoutZeroSubtree(t *testing.T) {
	item, err := entryFromDomain(explore.Entry{
		Kind: explore.EntryKindDirectory, Issue: new(storage.EntryIssueError),
		Subtree: &explore.EntrySubtree{Files: 0, SizeBytes: new(int64(0))},
	}, false)
	if err != nil || item.Issue == nil || item.Subtree != nil {
		t.Fatalf("unreadable folder = %+v, %v", item, err)
	}
}
