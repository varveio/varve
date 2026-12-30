// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// GetUsage answers the usage report of one folder or key prefix, read from
// the requested source, with the parts and filters it asks for.
func (ops *operations) GetUsage(ctx context.Context, request apiv1.GetUsageRequestObject) (apiv1.GetUsageResponseObject, error) {
	if !ops.servesExplore() {
		return nil, errNotImplemented
	}
	asked, err := usageAskedOf(request.Params)
	if err != nil {
		return nil, err
	}
	if asked.readsNow {
		keepNoAnswer(ctx)
	}

	live, budget, err := liveReadParams(request.Params.Source, request.Params.MaxDurationSeconds)
	if err != nil {
		return nil, err
	}

	if request.Params.Anonymous != nil && !live {
		return nil, invalidParameter("anonymous", "anonymous needs source live")
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if request.Params.Anonymous != nil && id.Type == extid.Filesystem {
		return nil, invalidParameter("anonymous", "only a Bucket is read with or without credentials")
	}
	path := ""
	if request.Params.Path != nil {
		path = *request.Params.Path
	}
	var summary explore.Summary
	if live {
		summary, err = ops.backend.Explore.SummarizeLive(ctx, id, path, asked.query, budget, request.Params.Anonymous != nil && *request.Params.Anonymous)
	} else {
		err = ops.readResolved(ctx, id, path, request.Params.Exact != nil && *request.Params.Exact, false, func(resolved string) (*extid.Payload, error) {
			var err error
			summary, err = ops.backend.Explore.Summarize(ctx, id, resolved, asked.query)
			return summary.InventoryID, err
		})
	}
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}
	if !live && summary.InventoryID == nil {
		return nil, unanswerable("inventory_id")
	}
	body, err := usageFromDomain(id, summary)
	if err != nil {
		return nil, err
	}

	body.TotalsOnly = summary.Undivided
	sortUsage(&body, asked.sort, summary.ShownOnDisk)
	answered, unavailable := asked.parts.available(summary)
	if len(unavailable) > 0 {
		body.UnavailableParts = &unavailable
	}
	if left := summary.ChildrenLeftOut; left != nil {
		body.ChildrenLeftOut = &apiv1.UsageChildrenLeftOut{FolderCount: left.Folders, Subtree: measureFromDomain(left.Subtree)}
	}
	parts, estimates := answered.fromDomain(summary, id.Type == extid.Filesystem, nil)
	body.PanelPath, body.Unfiltered, body.Timeline, body.Ages = parts.PanelPath, parts.Unfiltered, parts.Timeline, parts.Ages
	body.SizeBands, body.Types, body.LargestFiles = parts.SizeBands, parts.Types, parts.LargestFiles
	body.Described, body.Inspection, body.Tags, body.Hints = parts.Described, parts.Inspection, parts.Tags, parts.Hints
	body.Kinds, body.Space = parts.Kinds, parts.Space

	return usageResponse{PathUsage: body, suggestedInventory: ops.liveInventorySuggestion(ctx, id, live), MedianBytes: estimates.median, LargestOnePercentSizeBytes: estimates.largest}, nil
}

// usageResponse is a usage report with the estimates it was asked for,
// each null where it cannot be worked out and absent where not asked for.
type usageResponse struct {
	apiv1.PathUsage
	suggestedInventory         string
	MedianBytes                **int64 `json:"median_bytes,omitempty"`
	LargestOnePercentSizeBytes **int64 `json:"largest_one_percent_size_bytes,omitempty"`
}

func (response usageResponse) VisitGetUsageResponse(w http.ResponseWriter) error {
	setLiveInventorySuggestion(w, response.suggestedInventory)
	return writeUsageResponse(w, response)
}

// usageFromDomain is the one mapping of a summary to the wire.
func usageFromDomain(id extid.StorageID, summary explore.Summary) (apiv1.PathUsage, error) {
	body, err := usageReport(summary)
	body.StorageID = id.String()
	return body, err
}

func usageReport(summary explore.Summary) (apiv1.PathUsage, error) {
	if summary.ObservedAt.IsZero() {
		return apiv1.PathUsage{}, unanswerable("observed_at")
	}

	measure := measureFromDomain
	if summary.AboveScope {
		measure = func(value storage.SummaryMeasure) apiv1.Measure {
			return lowerBoundMeasure(measureFromDomain(value))
		}
	}

	body := apiv1.PathUsage{
		Path:                 summary.Path,
		ObservedAt:           timestamp(summary.ObservedAt),
		CurrentThrough:       timestamp(storage.CurrentThrough(summary.ObservedAt, summary.FromReport)),
		RowObservedAt:        optionalTimestamp(summary.RowObservedAt),
		Coverage:             apiv1.CoverageFull,
		UnreadEntries:        summary.UnreadEntries,
		NestedMountCount:     summary.NestedMountCount,
		EstimatedStorageCost: usageCost(summary.Cost, summary.ObjectsAtMinimum),
		Pricing:              pricingFromDomain(summary.Pricing),
		Classes:              make([]apiv1.UsageClass, 0, len(summary.Classes)),
		Subtree:              measure(summary.Subtree),
		FolderMarkers:        summary.FolderMarkers,
		Children:             usageChildrenFromDomain(summary.Children, measure),
		Registered:           make([]apiv1.UsageRegisteredPath, 0, len(summary.Registered)),
		Unregistered:         measure(summary.Unregistered),
	}

	if summary.InventoryID != nil {
		body.InventoryID = new(extid.NewInventoryID(*summary.InventoryID).String())
	}

	// direct is a Measure with its cost beside its own members, which the
	// generated type has no name for.
	direct := measure(summary.Direct)
	body.Direct.FileCount = direct.FileCount
	body.Direct.SizeBytes = direct.SizeBytes
	body.Direct.AllocatedBytes = direct.AllocatedBytes
	body.Direct.UnsizedFiles = direct.UnsizedFiles
	body.Direct.UnmeasuredEntries = direct.UnmeasuredEntries
	body.Direct.EstimatedStorageCost = usageCost(summary.DirectCost, summary.DirectObjectsAtMinimum)
	if summary.Undivided {
		// The stored totals do not tell the files directly in the path
		// from those in its folders: none of them is known.
		body.Direct.FileCount, body.Direct.SizeBytes, body.Direct.AllocatedBytes, body.Direct.EstimatedStorageCost = nil, nil, nil, nil
	}

	if summary.Truncated {
		body.Coverage = apiv1.CoverageTruncated
		body.UnreadEntriesOnly = summary.UnreadEntriesOnly
	}
	if summary.Kind != nil {
		kind := apiv1.EntryKind(*summary.Kind)
		body.Kind = &kind
	}
	if summary.Issue != nil {
		body.Issue = new(apiv1.EntryIssue(*summary.Issue))
	}
	if exact := summary.Entry; exact != nil {
		body.Entry = &apiv1.EntryFacts{
			SizeBytes:      exact.SizeBytes,
			AllocatedBytes: exact.AllocatedBytes,
			LastModifiedAt: optionalTimestamp(exact.ModifiedAt),
		}
	}
	for _, class := range summary.Classes {
		var name *string
		if class.Class != "" {
			name = new(class.Class)
		}
		body.Classes = append(body.Classes, apiv1.UsageClass{
			StorageClass:         name,
			Subtree:              measure(class.Subtree),
			EstimatedStorageCost: *usageCost(&class.Cost, class.ObjectsAtMinimum),
		})
	}
	for _, registered := range summary.Registered {
		body.Registered = append(body.Registered, apiv1.UsageRegisteredPath{
			Path:        registered.Path,
			Description: registered.Description,
			Own:         measure(registered.Own),
			Subtree:     measure(registered.Subtree),
		})
	}
	if summary.Largest != nil {
		body.Largest = new(usageLargestFromDomain(summary.Largest, measure))
	}

	return body, nil
}

func usageLargestFromDomain(items []explore.SummaryLargest, measure func(storage.SummaryMeasure) apiv1.Measure) []apiv1.UsageLargestEntry {
	result := make([]apiv1.UsageLargestEntry, 0, len(items))
	for _, item := range items {
		result = append(result, apiv1.UsageLargestEntry{
			Path:                 item.Path,
			Kind:                 apiv1.EntryKind(item.Kind),
			Subtree:              measure(item.Subtree),
			EntryCount:           item.Entries,
			LastModifiedAt:       optionalTimestamp(item.Newest),
			ObservedAt:           optionalTimestamp(item.ObservedAt),
			EstimatedStorageCost: usageCost(item.Cost, item.ObjectsAtMinimum),
			Registered:           item.Registered,
		})
	}

	return result
}

func usageChildrenFromDomain(children []explore.SummaryChild, measure func(storage.SummaryMeasure) apiv1.Measure) []apiv1.UsageChild {
	result := make([]apiv1.UsageChild, 0, len(children))
	for _, child := range children {
		address := usageAddress(child.Path)
		result = append(result, apiv1.UsageChild{
			Path:                 address.Path,
			RawKey:               address.RawKey,
			DisplayName:          address.DisplayName,
			Issue:                (*apiv1.EntryIssue)(child.Issue),
			ObservedAt:           optionalTimestamp(child.ObservedAt),
			Kind:                 apiv1.EntryKind(child.Kind),
			EstimatedStorageCost: usageCost(child.Cost, child.ObjectsAtMinimum),
			Children:             usageChildrenFromDomain(child.Children, measure),
			Subtree:              measure(child.Subtree),
		})
	}
	return result
}

func usageRawKey(path string) *[]byte {
	if utf8.ValidString(path) {
		return nil
	}

	return new([]byte(path))
}

// usageAddress names a child of a usage report, and a file row or a folder
// row of an analysis, as a listed entry is named: by its exact path, or,
// where its bytes are not valid UTF-8, by no path and the bytes. The name
// is for showing alone.
func usageAddress(path string) apiv1.UsageAddress {
	inside := strings.TrimSuffix(path, "/")
	address := apiv1.UsageAddress{
		DisplayName: strings.ToValidUTF8(path[strings.LastIndexByte(inside, '/')+1:], "�"),
		RawKey:      usageRawKey(path),
	}
	if address.RawKey == nil {
		address.Path = &path
	}

	return address
}

func usageChildKey(child apiv1.UsageChild) string {
	if child.Path == nil {
		return string(*child.RawKey)
	}

	return *child.Path
}

func measureFromDomain(measure storage.SummaryMeasure) apiv1.Measure {
	return apiv1.Measure{
		FileCount:         new(measure.Files),
		SizeBytes:         measure.KnownSize(),
		AllocatedBytes:    measure.AllocatedBytes,
		UnsizedFiles:      measure.UnsizedFiles,
		UnmeasuredEntries: measure.UnmeasuredEntries,
	}
}

func lowerBoundMeasure(value apiv1.Measure) apiv1.Measure {
	if value.FileCount == nil || *value.FileCount == 0 {
		return apiv1.Measure{}
	}
	if value.SizeBytes != nil && *value.SizeBytes == 0 {
		value.SizeBytes = nil
	}
	if value.AllocatedBytes != nil && *value.AllocatedBytes == 0 {
		value.AllocatedBytes = nil
	}
	return value
}

// usageOrder is the order sort names: size is the figure a row is shown
// by, space on disk where shownOnDisk says so and length elsewhere.
func usageOrder(sort apiv1.UsageSort, shownOnDisk bool) apiv1.UsageSort {
	if sort != apiv1.UsageSortSize {
		return sort
	}
	if shownOnDisk {
		return apiv1.UsageSortOnDisk
	}
	return apiv1.UsageSortFileSize
}

// sortUsage orders a usage report's children and classes by sort
// (usageOrder).
func sortUsage(body *apiv1.PathUsage, sort apiv1.UsageSort, shownOnDisk bool) {
	order := usageOrder(sort, shownOnDisk)
	sortUsageChildren(body.Children, order)
	slices.SortFunc(body.Classes, func(left, right apiv1.UsageClass) int {
		return cmp.Or(compareUsageMeasures(order, left.Subtree, right.Subtree, &left.EstimatedStorageCost, &right.EstimatedStorageCost),
			comparePresent(left.StorageClass, right.StorageClass, cmp.Compare))
	})
}

func sortUsageChildren(children []apiv1.UsageChild, order apiv1.UsageSort) {
	slices.SortFunc(children, func(left, right apiv1.UsageChild) int {
		return compareUsageChildren(order, left, right)
	})
	for _, child := range children {
		sortUsageChildren(child.Children, order)
	}
}

func compareUsageChildren(order apiv1.UsageSort, left, right apiv1.UsageChild) int {
	return cmp.Or(compareUsageMeasures(order, left.Subtree, right.Subtree, left.EstimatedStorageCost, right.EstimatedStorageCost),
		cmp.Compare(usageChildKey(left), usageChildKey(right)))
}

func compareUsageMeasures(order apiv1.UsageSort, left, right apiv1.Measure, leftCost, rightCost *apiv1.EstimatedStorageCost) int {
	switch order {
	case apiv1.UsageSortFileSize:
		return comparePresent(left.SizeBytes, right.SizeBytes, func(left, right int64) int {
			return cmp.Compare(right, left)
		})
	case apiv1.UsageSortOnDisk:
		return comparePresent(left.AllocatedBytes, right.AllocatedBytes, func(left, right int64) int {
			return cmp.Compare(right, left)
		})
	case apiv1.UsageSortFiles:
		return comparePresent(left.FileCount, right.FileCount, func(left, right int64) int {
			return cmp.Compare(right, left)
		})
	case apiv1.UsageSortCost:
		return comparePresent(monthlyAmount(leftCost), monthlyAmount(rightCost), func(left, right string) int {
			// Formatted amounts are nonnegative with six decimal places.
			return cmp.Or(cmp.Compare(len(right), len(left)), cmp.Compare(right, left))
		})
	default:
		return 0
	}
}

func monthlyAmount(cost *apiv1.EstimatedStorageCost) *string {
	if cost == nil {
		return nil
	}

	return cost.MonthlyUsd
}

func comparePresent[T any](left, right *T, compare func(T, T) int) int {
	switch {
	case left != nil && right != nil:
		return compare(*left, *right)
	case left != nil:
		return -1
	case right != nil:
		return 1
	default:
		return 0
	}
}
