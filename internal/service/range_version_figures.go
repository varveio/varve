// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// versionFigures are the saved figures a new version of an inventory
// settles: the read of the refreshed path, the registered paths above it,
// and the inventory's own totals.
type versionFigures struct {
	read      storage.PathRead
	ancestors []storage.AncestorObservation
	totals    storage.InventoryTotals
	coverage  storage.InventoryCoverage

	// unreadOnly counts the entries the listing could not read when they
	// alone truncate coverage (storage.InventoryVersionUpdate).
	unreadOnly *int64

	// keepsOthers is whether a registered path that holds none of the
	// replaced keys keeps its figure in the new version
	// (versionRanges.keepsOthers).
	keepsOthers bool

	// totalsSummed is whether the totals were summed again from every row
	// of the new version, not settled from those the record holds.
	totalsSummed bool

	// counted is the count of the range the version replaced, where the
	// capture was asked for one (storage.VersionCounter), nil otherwise.
	counted *storage.VersionCount
}

// figures prepares what version, the one swath wrote of the read's walk,
// publishes. The read is the walk's, at the listing's time precision and
// ended when the walk ended (endedWithWalk). Each registered path above it
// and the inventory's totals are settled from the rows the version
// replaces when the guards of settleSaved hold, and are otherwise measured
// again from the new version's rows, as a refresh from the inventory
// measures them.
func (capture *versionCapture) figures(ctx context.Context, read storage.PathRead, ancestors []storage.SavedAncestor, version refresh.Result, ranges versionRanges) (versionFigures, error) {
	read = endedWithWalk(atListingPrecision(read), version.Summary)
	handle := capture.handle
	handle.ManifestSHA256, handle.PublishedAt = version.ManifestSHA256, version.PublishedAt
	next, err := openRecordedDataset(ctx, handle, nil)
	if err != nil {
		return versionFigures{}, err
	}
	defer func() { _ = next.Close() }()
	rows, err := swathsource.OpenInventory(next.dataset)
	if err != nil {
		return versionFigures{}, err
	}
	defer func() { _ = rows.Close() }()

	measure := versionMeasure{capture: capture, ranges: ranges, next: next.dataset, metadata: next.Metadata(), rows: rows, readAt: read.EndedAt, replaced: version.Replaced}
	measure.gaps = gapsOf(capture.lease.listing.Metadata(), measure.metadata, handle.UnreadEntriesOnly)
	if err := measure.sameEntries(ctx, read); err != nil {
		return versionFigures{}, err
	}

	keys := []string{""}
	for _, ancestor := range ancestors {
		if ancestor.Path != "" {
			keys = append(keys, ranges.key(ancestor.Path))
		}
	}
	hidden, patch, err := ranges.replaced(ctx, measure, capture.captured.Prefix(), keys)
	if err != nil {
		return versionFigures{}, err
	}

	figures := versionFigures{read: read}
	if err := measure.totals(ctx, hidden, patch, &figures); err != nil {
		return versionFigures{}, err
	}
	measure.unreadOnly = figures.unreadOnly
	if figures.ancestors, err = measure.ancestors(ctx, ancestors, hidden, patch); err != nil {
		return versionFigures{}, err
	}
	if figures.keepsOthers, err = ranges.keepsOthers(ctx, measure); err != nil {
		return versionFigures{}, err
	}
	if capture.count != nil {
		if figures.counted, err = capture.countRange(ctx, next.dataset); err != nil {
			return versionFigures{}, err
		}
	}
	figures.keepsOthers = figures.keepsOthers && capture.coverageKept(figures)
	return figures, nil
}

// coverageKept reports whether figures judges the inventory's coverage,
// and the unread entries that alone truncate it, as its record has them.
// A figure read from the inventory takes its own coverage and that count
// from the judgment, so one judged otherwise is not the new version's:
// no figure is carried to such a version, and each keeps naming the
// version it was read from (storage.InventoryVersionUpdate.KeepsOthers).
func (capture *versionCapture) coverageKept(figures versionFigures) bool {
	recorded := storage.InventoryCoverageFull
	if capture.inventory.Truncated {
		recorded = storage.InventoryCoverageTruncated
	}
	was := capture.handle.UnreadEntriesOnly
	is := figures.unreadOnly
	sameUnread := (was == nil) == (is == nil) && (was == nil || *was == *is)

	return figures.coverage == recorded && sameUnread
}

// versionMeasure measures a new version of an inventory, opened as next
// with metadata and read through rows, for the capture it was written
// from, by the rules of the storage's kind (ranges).
type versionMeasure struct {
	capture  *versionCapture
	ranges   versionRanges
	next     *reader.Dataset
	metadata reader.Metadata
	rows     swathsource.Inventory
	readAt   time.Time

	// replaced are the key ranges the version replaced, as swath names
	// them (refresh.Result.Replaced).
	replaced []reader.RefreshedRange

	// gaps is what the listing says of the entries it could not read and
	// does not place (gapsOf).
	gaps unreadGaps

	// unreadOnly counts those entries when they alone truncate the new
	// version's coverage (versionFigures.unreadOnly), which a path measured
	// again from its rows then says of itself, as a read of the inventory
	// in use does; nil until the totals are judged.
	unreadOnly *int64
}

// sameEntries checks each entry the read found and took its own figure of
// (ObservationRecord.Exact) against the row the walk wrote at its key in
// the new version: the read looked each registered path up before the
// walk, so an entry that changed in between would have one figure in the
// version and another in its observation (errEntryChanged).
//
// Each Filesystem entry found is also checked for its kind: a registered
// folder that became a file between its lookup and the walk would
// otherwise be published as a folder beside a row of a file. Each
// registered path a Filesystem read found nothing at is checked too
// (noneCreated).
func (measure versionMeasure) sameEntries(ctx context.Context, read storage.PathRead) error {
	for path, found := range read.Found {
		kind, local := listedKind(found.Kind)
		if found.Exact == nil && (!local || path == "") {
			continue
		}
		row, err := measure.rows.Lookup(ctx, []byte(path))
		if err != nil {
			return err
		}
		if row.State != listing.LookupPresent || row.Entry == nil {
			return errEntryChanged
		}
		if local && row.Entry.Kind != kind || found.Exact != nil && !sameEntry(*found.Exact, *row.Entry) {
			return errEntryChanged
		}
	}
	return measure.noneCreated(ctx, read)
}

// noneCreated checks that the new version has no row at a registered path
// a Filesystem read looked up and found nothing at, which the read, having
// left nothing out, settles absent (storage.PathRead.Settle): an entry
// created there between the lookup and the walk would be published absent
// beside its row in the version (errEntryChanged). A path the read did not
// reach (storage.PathRead.Blocked) is not settled absent. A Bucket's read
// finds what lies under its prefix by the walk that wrote the version, so
// its absences hold there.
func (measure versionMeasure) noneCreated(ctx context.Context, read storage.PathRead) error {
	if measure.capture.source.kind != "local" || read.LeftOut {
		return nil
	}
	for path := range read.Captured {
		if _, found := read.Found[path]; found || read.Blocked[path] {
			continue
		}
		row, err := measure.rows.Lookup(ctx, []byte(path))
		if err != nil {
			return err
		}
		if row.State == listing.LookupPresent {
			return errEntryChanged
		}
	}
	return nil
}

// listedKind is the kind a Filesystem listing's row of an entry of kind
// has; local is false for a kind no Filesystem entry has, such as a
// Bucket's or an absent one.
func listedKind(kind observation.Kind) (listed listing.Kind, local bool) {
	switch kind {
	case observation.KindDirectory:
		return listing.KindDir, true
	case observation.KindFile:
		return listing.KindFile, true
	case observation.KindSymlink:
		return listing.KindSymlink, true
	case observation.KindOther:
		return listing.KindOther, true
	}
	return 0, false
}

// sameEntry reports whether the figure exact, at the listing's time
// precision, is the one entry gives its length, space on disk and time,
// where both know it.
func sameEntry(exact storage.ExactRecord, entry listing.Entry) bool {
	return sameKnown(exact.SizeBytes, entry.Size) &&
		sameKnown(exact.AllocatedBytes, entry.AllocatedBytes) &&
		sameTime(exact.ModifiedAt, cutToMicrosecond(entry.LastModified))
}

// sameKnown reports whether two optional values agree where both are known.
func sameKnown(left, right *int64) bool {
	return left == nil || right == nil || *left == *right
}

// sameTime reports whether two optional times agree where both are known.
func sameTime(left, right *time.Time) bool {
	return left == nil || right == nil || left.Equal(*right)
}

// ancestors is the observation the version publishes for each registered
// path above the read: settled from its saved figure where every guard
// holds (settleSaved), by the unread entries the listing does not place
// (versionMeasure.gaps), and measured again otherwise.
func (measure versionMeasure) ancestors(ctx context.Context, ancestors []storage.SavedAncestor, hidden, patch replacedRows) ([]storage.AncestorObservation, error) {
	capture := measure.capture
	version := storage.InventoryVersion{InventoryID: capture.inventory.ID, ManifestSHA256: capture.handle.ManifestSHA256}

	settled := make([]storage.AncestorObservation, 0, len(ancestors))
	var again []string
	for _, ancestor := range ancestors {
		record, err := settleSaved(ancestor.Observation, version, measure.gaps, hidden, patch, measure.ranges.key(ancestor.Path))
		if err != nil || (ancestor.Path == "" && record.Stats.AllocatedBytes == nil && measure.hasRootAllocation()) {
			again = append(again, ancestor.Path)
			continue
		}
		settled = append(settled, storage.AncestorObservation{Path: ancestor.Path, Record: record, FromSaved: true})
	}

	if len(again) == 0 {
		return settled, nil
	}
	slices.SortFunc(again, func(left, right string) int { return len(left) - len(right) })
	measured, err := measure.ranges.measured(ctx, measure, again)
	if err != nil {
		return nil, err
	}
	return append(settled, measured...), nil
}

// measuredAncestors is the observation each of results, a measure of
// registered paths above the read from the new version, publishes: a path
// the version does not hold keeps the one it has.
func measuredAncestors(results []observation.TargetResult) []storage.AncestorObservation {
	measured := make([]storage.AncestorObservation, len(results))
	for index, result := range results {
		measured[index] = storage.AncestorObservation{Path: result.Path, Unchanged: !result.Meaningful}
		if result.Meaningful {
			measured[index].Record = storage.ObservationOf(result.Result)
		}
	}
	return measured
}

// totals sets, on figures, the inventory's own totals and coverage in the
// new version. Where the guards hold (settleTotals), the totals are
// settled from those its record holds, and the coverage, with the unread
// entries that alone truncate it, stays as the record has it. A full
// inventory stays full when the new version counts no unread entry: the
// replaced rows held no gap, and the read that replaced them met none. A
// truncated one whose totals settle stays truncated: the new version
// counts the same unread entries as the one replaced (unreadGaps). When
// the new version counts its unread entries otherwise, as when a refresh
// of a folder that is not registered recorded places it could not read
// or read again places an earlier one could not (unreadGaps.changed), or
// a guard fails, all are judged again from every row, as when a listing
// is first read (walkFigures, listingCoverage with versionCoverage), so
// that a gap the refresh removed, such as a nested mount since unmounted,
// leaves the inventory full; totalsSummed reports that. The dataset's size
// is always the new manifest's.
func (measure versionMeasure) totals(ctx context.Context, hidden, patch replacedRows, figures *versionFigures) error {
	inventory := measure.capture.inventory

	totals, err := settleTotals(inventory.Totals, inventory.Truncated, measure.gaps, hidden, patch)
	figures.totals = totals
	figures.coverage = storage.InventoryCoverageFull
	if inventory.Truncated {
		figures.coverage = storage.InventoryCoverageTruncated
		figures.unreadOnly = measure.capture.handle.UnreadEntriesOnly
	}
	if err != nil || measure.gaps.changed || (inventory.Totals.AllocatedBytes == nil && measure.hasRootAllocation()) {
		figures.totalsSummed = true
		if err := measure.walkTotals(ctx, figures); err != nil {
			return err
		}
	}

	figures.totals.DatasetBytes = datasetBytes(measure.metadata)
	return nil
}

// hasRootAllocation identifies versions whose older saved totals may have
// omitted root allocation even though the manifest records it.
func (measure versionMeasure) hasRootAllocation() bool {
	return measure.capture.source.kind == "local" && usage.RootAllocation(manifestRootAllocatedBytes(measure.metadata)).Recorded()
}

// walkTotals sums the new version's totals again from every row, and
// judges whether it left something out, and whether only entries it
// could not read did, as when a listing is first read.
func (measure versionMeasure) walkTotals(ctx context.Context, figures *versionFigures) error {
	source := measure.capture.source
	metadata := measure.metadata
	walked, err := walkFigures(ctx, measure.next, source.kind == "local", nil, source.root, manifestRootAllocatedBytes(metadata))
	if err != nil {
		return err
	}

	figures.totals = storage.InventoryTotals{ObjectCount: &walked.files, TotalBytes: walked.size, AllocatedBytes: walked.allocated, LeftOut: walked.leftOut}

	figures.coverage = storage.InventoryCoverageTruncated
	figures.unreadOnly = nil
	if metadata.Coverage == nil {
		return nil
	}

	handle := measure.capture.handle
	if handle.Managed && source.kind == "local" && wholeScope(metadata.Scope) {
		metadata = managedRunCoverage(metadata, source.root, handle.Location)
	}
	full, unreadOnly, err := versionListingCoverage(ctx, metadata, walked, source, true, false, handle.VolumeID)
	if err != nil {
		return err
	}
	if full {
		figures.coverage = storage.InventoryCoverageFull
	}
	figures.unreadOnly = unreadOnly
	return nil
}

// datasetBytes is a dataset's space on disk from its manifest: each file
// its entries name, counted once, and the manifest itself.
func datasetBytes(metadata reader.Metadata) *int64 {
	files := metadata.Manifest.Files()
	sizes := make([]int64, len(files))
	for index, file := range files {
		sizes[index] = file.Bytes
	}
	return swathrun.DatasetSize(len(metadata.Manifest.Manifest), sizes)
}

// endedWithWalk is read ended when the walk swath wrote into the version
// finished, cut to the microsecond, when that is earlier than the read's
// end: the read's figures are those of the version, which swath publishes
// after its walk, so a figure written into the inventory in use is never
// newer than that inventory's publication.
func endedWithWalk(read storage.PathRead, walk listing.WalkSummary) storage.PathRead {
	finished := walk.Evidence.Finished
	if finished == nil {
		return read
	}
	ended := finished.UTC().Truncate(time.Microsecond)
	if ended.Before(read.EndedAt) && !ended.Before(read.BeganAt) {
		read.EndedAt = ended
	}
	return read
}

// atListingPrecision is read with every file time cut to the microsecond,
// the precision an inventory stores: a figure settled into the inventory
// is then never newer than the one a reader of the inventory computes for
// a directory above it.
func atListingPrecision(read storage.PathRead) storage.PathRead {
	found := make(map[string]storage.ObservationRecord, len(read.Found))
	for path, record := range read.Found {
		if record.Exact != nil {
			exact := *record.Exact
			exact.ModifiedAt = cutToMicrosecond(exact.ModifiedAt)
			record.Exact = &exact
		}
		if record.Stats != nil {
			stats := *record.Stats
			stats.ModifiedAt = cutToMicrosecond(stats.ModifiedAt)
			record.Stats = &stats
		}
		found[path] = record
	}
	read.Found = found
	return read
}

// cutToMicrosecond is value cut to the microsecond, nil for nil.
func cutToMicrosecond(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cut := value.Truncate(time.Microsecond)
	return &cut
}

// countRange counts the keys of the range the version replaced, those
// that begin with the capture's prefix, in the version replaced and in
// next, as capture.count asks (storage.VersionCountRequest), each counting
// as registered the paths that begin with the prefix. A listing that
// cannot be counted so gives no count, and the version clears the stored
// totals it changed; cancellation is the context's error.
func (capture *versionCapture) countRange(ctx context.Context, next *reader.Dataset) (*storage.VersionCount, error) {
	prefix := capture.captured.Prefix()
	count := func(dataset *reader.Dataset, request usage.FiguresRequest) (usage.Figures, error) {
		listing, err := newOrderedListing(dataset)
		if err != nil {
			return usage.Figures{}, err
		}
		listing.span = keySpan(prefix)
		request.Paths = slices.DeleteFunc(slices.Clone(request.Paths), func(path string) bool { return !strings.HasPrefix(path, prefix) })
		request.UnreadEntries = unreadEntries(dataset.Metadata())
		return usage.AnalyzeInventory(ctx, listing, request)
	}
	old, err := count(capture.lease.listing.dataset, capture.count.Old)
	if err == nil {
		var counted usage.Figures
		if counted, err = count(next, capture.count.New); err == nil {
			return &storage.VersionCount{Prefix: prefix, Old: old, New: counted}, nil
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return nil, nil
}
