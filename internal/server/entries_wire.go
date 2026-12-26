// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// entryPageFromDomain is the one mapping of a page of entries to the wire.
// Unknown sizes are null. Coverage is truncated when a budget stopped the
// read, or the listing could not read entries or left one of the level out
// by design. The prices are left out of a page that is not priced, a
// Filesystem's, and null in a priced one that has none.
func entryPageFromDomain(page explore.EntryPage, priced bool) (apiv1.EntryPage, error) {
	body := apiv1.EntryPage{
		Items:      make([]apiv1.Entry, 0, len(page.Items)),
		Total:      page.Total,
		NextCursor: page.NextCursor,
		Listing: apiv1.EntryListing{
			NestedMountCount: page.NestedMountCount,
			Source:           apiv1.Source(page.Source),
			ObservedAt:       timestamp(page.ObservedAt),
			CurrentThrough:   timestamp(storage.CurrentThrough(page.ObservedAt, page.FromReport)),
			Coverage:         apiv1.CoverageFull,
		},
		Warnings: []apiv1.EntryWarning{},
	}
	if page.ObservedAt.IsZero() {
		return apiv1.EntryPage{}, unanswerable("listing.observed_at")
	}
	if priced {
		body.Pricing = applies(pricingFromDomain(page.Pricing))
	}
	if page.Truncated || page.UnreadEntries > 0 || page.ExcludedBelow {
		body.Listing.Coverage = apiv1.CoverageTruncated
		body.Listing.UnreadEntriesOnly = page.UnreadEntriesOnly
	}
	if page.Source == storage.EntrySourceInventory {
		if page.InventoryID == nil {
			return apiv1.EntryPage{}, unanswerable("listing.inventory_id")
		}
		inventory := extid.ID{Type: extid.Inventory, Payload: *page.InventoryID}.String()
		body.Listing.InventoryID = &inventory
	}
	if page.UnreadEntries > 0 {
		body.Warnings = append(body.Warnings, apiv1.EntryWarning{Code: apiv1.EntryWarningCodeUnreadEntries, Count: page.UnreadEntries})
	}
	if count := page.UnknownLengths(); count > 0 {
		body.Warnings = append(body.Warnings, apiv1.EntryWarning{Code: apiv1.EntryWarningCodeUnknownLengths, Count: count})
	}

	var multiNameLimit, notSized int64
	for _, item := range page.Items {
		entry, err := entryFromDomain(item, priced)
		if err != nil {
			return apiv1.EntryPage{}, err
		}
		body.Items = append(body.Items, entry)
		if item.SubtreeMultiNameLimit && entry.Subtree == nil {
			multiNameLimit++
		}
		if item.NotSized && entry.Subtree == nil {
			notSized++
		}
	}
	if multiNameLimit > 0 {
		body.Warnings = append(body.Warnings, apiv1.EntryWarning{Code: apiv1.EntryWarningCodeMultiNameLimit, Count: multiNameLimit})
	}
	if notSized > 0 {
		body.Warnings = append(body.Warnings, apiv1.EntryWarning{Code: apiv1.EntryWarningCodeNotSummed, Count: notSized})
	}

	return body, nil
}

func entryFromDomain(item explore.Entry, priced bool) (apiv1.Entry, error) {
	entry := apiv1.Entry{
		Path:        item.Path,
		DisplayName: strings.ToValidUTF8(string(item.Name), "�"),
		Kind:        apiv1.EntryKind(item.Kind),
	}
	if priced {
		cost := estimatedCostFromDomain(item.Cost)
		if cost != nil {
			cost.ObjectsAtMinimum = new(item.ObjectsAtMinimum)
		}
		entry.EstimatedStorageCost = applies(cost)
	}
	if item.Path == nil {
		raw := append([]byte(nil), item.Key...)
		entry.RawKey = &raw
	}
	if item.Issue != nil {
		issue := apiv1.EntryIssue(*item.Issue)
		if !issue.Valid() {
			return apiv1.Entry{}, unanswerable("entry issue")
		}
		entry.Issue = &issue
	}
	if item.LinkTarget != nil {
		target := append([]byte(nil), item.LinkTarget...)
		entry.RawLinkTarget = &target
	}

	if exact := item.Exact; exact != nil {
		entry.Entry = &apiv1.EntryFacts{
			SizeBytes:      exact.SizeBytes,
			AllocatedBytes: exact.AllocatedBytes,
			LastModifiedAt: optionalTimestamp(exact.ModifiedAt),
		}
	}
	if subtree := item.Subtree; subtree != nil && item.Issue == nil {
		entry.Subtree = &apiv1.SubtreeFacts{
			FileCount:         subtree.Files,
			SizeBytes:         subtree.SizeBytes,
			AllocatedBytes:    subtree.AllocatedBytes,
			UnsizedFiles:      subtree.UnsizedFiles,
			UnmeasuredEntries: subtree.UnmeasuredEntries,
			LastModifiedAt:    optionalTimestamp(subtree.ModifiedAt),
		}
	}
	if item.Path != nil {
		_, tags := pathTags(*item.Path, item.Tags)
		entry.EffectiveTags = &tags
	}
	if item.Registration != nil {
		registration, err := pathFromRecord(*item.Registration, item.Tags)
		if err != nil {
			return apiv1.Entry{}, err
		}
		entry.Registration = &registration
	}

	return entry, nil
}

// applies is a response member that applies here: its value, or null
// where it has none.
func applies[T any](value *T) wire.Field[T] {
	if value == nil {
		return wire.Null[T]()
	}

	return wire.Of(*value)
}
