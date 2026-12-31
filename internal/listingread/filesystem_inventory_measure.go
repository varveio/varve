// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// maxLinkedFiles is how many hard-linked files one contents page holds
// back to count in key order, the limit a refresh's tally sets on the
// files it remembers, unless a composition's settings say less.
const maxLinkedFiles = 1_000_000

// settings are what every read New builds shares: the bounds of what a
// read of a listing holds, and whether an inventory kept in an object
// store may be read at all. nil, or a zero field, is the default.
type settings struct {
	// localOnly refuses an inventory kept in an object store before
	// anything of it is read (Options.LocalOnly).
	localOnly bool
	// checkRemote is Options.CheckRemote.
	checkRemote func(ctx context.Context, location string) error
	// openRemote is Options.OpenRemote.
	openRemote RemoteOpener
	// linkedFiles is how many hard-linked files a read holds back to
	// count once (maxLinkedFiles).
	linkedFiles int
	// summaryRows is the most entries a summary reads under its path
	// (summaryRowLimit).
	summaryRows int64
	// importIndex is the key indexes an import keeps
	// (importIndexCeiling).
	importIndex int64
	// recordedIndex is the key indexes a read of a recorded dataset,
	// opened again, keeps (recordedIndexCeiling).
	recordedIndex int64
	// datasets are the reader's limits of the listings a read opens
	// (Options.Datasets, datasetLimits).
	datasets seekparquet.Limits
	// admission admits the reads of a saved listing that ask
	// (Options.Admit, admit); nil admits every read at once.
	admission storage.Admission
	// listingHome and listingHomeFolder, when both are set, anchor reads and
	// version locks of managed and received inventories under listingHome to
	// listingHomeFolder without reopening listingHome by path.
	listingHome       string
	listingHomeFolder *localfs.Folder
}

// datasetLimits are the reader's limits of a listing that limits' reads
// open (Options.Datasets), with IndexMemory at most allowance, a read's
// own bound on the key indexes it keeps; a zero allowance adds none.
func (limits *settings) datasetLimits(allowance int64) seekparquet.Limits {
	var set seekparquet.Limits
	if limits != nil {
		set = limits.datasets
	}
	if allowance != 0 && (set.IndexMemory == 0 || allowance < set.IndexMemory) {
		set.IndexMemory = allowance
	}
	return set
}

// linkedFileLimit is limits' bound on the hard-linked files a read holds
// back.
func (limits *settings) linkedFileLimit() int {
	if limits == nil || limits.linkedFiles == 0 {
		return maxLinkedFiles
	}
	return limits.linkedFiles
}

// summaryRowLimit is limits' bound on the entries a summary reads under
// its path.
func (limits *settings) summaryRowLimit() int64 {
	if limits == nil || limits.summaryRows == 0 {
		return summaryRowLimit
	}
	return limits.summaryRows
}

// importIndexLimit is limits' bound on the key indexes an import keeps.
func (limits *settings) importIndexLimit() int64 {
	if limits == nil || limits.importIndex == 0 {
		return importIndexCeiling
	}
	return limits.importIndex
}

func (limits *settings) recordedIndexLimit() int64 {
	if limits == nil || limits.recordedIndex == 0 {
		return recordedIndexCeiling
	}
	return limits.recordedIndex
}

// errTooManyLinkedFiles stops a page's totals past maxLinkedFiles.
var errTooManyLinkedFiles = errors.New("local: more hard-linked files than a refresh remembers")

// fileNames counts the files beneath a Filesystem page's directories by
// name, for a listing of names alone, which du's rules cannot measure.
var fileNames = listing.SummaryOptions{Kinds: []listing.Kind{listing.KindFile}}

// directoryTotal is a directory's totals: what a refresh of it publishes,
// Bytes its space on disk, and length, the sum of its files' lengths, a
// hard-linked file once, nil where a file's length is unknown or a file
// was left out of the count.
type directoryTotal struct {
	storage.ListingStats
	length         *int64
	multiNameLimit bool
}

// inventorySourcePrefix is the recorded folder's path in the manifest.
func inventorySourcePrefix(source inventorySource, handle storage.InventoryHandleRecord, metadata reader.Metadata) string {
	if handle.ScopePrefix == "" {
		return ""
	}
	if storage.IsTreeSchema(source.schema) {
		return handle.ScopePrefix
	}
	return source.filesystemScope(metadata).manifestPrefix()
}

// translateInventoryKey maps a listing key between the recorded and manifest
// scopes, preserving directory keys and the implicit root key.
func translateInventoryKey(from, to string, key []byte) []byte {
	if from == to {
		return key
	}
	path, directory := strings.CutSuffix(string(key), "/")
	path = importManifestPath(from, to, path)
	if directory || len(key) == 0 {
		path = directoryKey(path)
	}
	return []byte(path)
}

// treeSummarySize converts an EntryTree TargetSummary's known byte sum and
// missing-size counts into (bytes, SizeBytes), treating KnownBytes == nil as
// unknown (except when Entries == 0, whose sum is 0).
func treeSummarySize(summary listing.TargetSummary) (int64, *int64) {
	if summary.BytesOverflow {
		return 0, nil
	}
	if summary.KnownBytes != nil {
		return *summary.KnownBytes, observation.Known(*summary.KnownBytes, summary.Entries-summary.SizeMissing, summary.SizeMissing)
	}
	if summary.Entries == 0 {
		return 0, new(int64)
	}
	return 0, nil
}

// directoryTotals are the totals of a page's directories, aligned with the
// page and nil for any other entry: what a refresh of each directory from
// the listing publishes (directoryMeasures), or, for a listing of names
// alone, its files counted by name with unknown bytes and length. Every
// directory is nil when the time limit ends before they are counted. scope
// is the key of the directory the page lists.
func directoryTotals(ctx, limited context.Context, inventory swathsource.Inventory, scope []byte, page []listing.Entry, metadata reader.Metadata, root rootDevice, linkedFiles int) ([]*directoryTotal, error) {
	if storage.IsTreeSchema(metadata.SchemaID) {
		summaries, err := folderSummaries(ctx, limited, inventory, page, fileNames)
		if err != nil {
			return nil, err
		}
		totals := make([]*directoryTotal, len(page))
		for index, counted := range summaries {
			if counted == nil {
				continue
			}
			_, length := treeSummarySize(*counted)
			totals[index] = &directoryTotal{
				ListingStats: storage.ListingStats{
					Count:      counted.Entries,
					ModifiedAt: counted.Newest,
					LeftOut:    storage.LeftOut{UnsizedFiles: counted.SizeMissing},
				},
				length: length,
			}
		}
		return totals, nil
	}
	if collectedTier(metadata) != namesTier {
		bounds, err := measureBounds(limited, inventory, metadata, scope, root)
		switch {
		case err != nil && timeLimitEnded(ctx, limited):
			return make([]*directoryTotal, len(page)), nil
		case err != nil:
			return nil, err
		}
		return directoryMeasures(ctx, limited, inventory, page, bounds, linkedFiles)
	}

	summaries, err := folderSummaries(ctx, limited, inventory, page, fileNames)
	if err != nil {
		return nil, err
	}
	totals := make([]*directoryTotal, len(page))
	for index, counted := range summaries {
		if counted != nil {
			// A listing of names alone records no space on disk, of the
			// folder's own entry either.
			leftOut := storage.LeftOut{UnsizedFiles: counted.SizeMissing, UnmeasuredEntries: counted.AllocatedMissing + 1}
			totals[index] = &directoryTotal{ListingStats: storage.ListingStats{Count: counted.Entries, ModifiedAt: counted.Newest, LeftOut: leftOut}}
		}
	}
	return totals, nil
}

// measureBounds finds the mount boundaries for a one-filesystem listing.
// A caller can supply a cached unscoped root lookup when the listing is unscoped.
func measureBounds(ctx context.Context, inventory swathsource.Inventory, metadata reader.Metadata, scope []byte, root rootDevice) (*usage.Bounds, error) {
	if !stopsAtMounts(metadata) {
		return nil, nil
	}

	var boundsReader swathsource.Lister = inventory
	if prefix := scopeKey(metadata); len(prefix) > 0 {
		scoped, err := newScopedLister(ctx, inventory, prefix)
		if err != nil {
			return nil, err
		}
		boundsReader = scoped
		root = nil
	}
	if root == nil {
		root = func(ctx context.Context) (*uint64, error) {
			return localfs.InventoryRootDevice(ctx, boundsReader)
		}
	}
	device, err := root(ctx)
	if err != nil {
		return nil, err
	}

	bounds := usage.NewBounds(boundsReader, device)
	if _, err := bounds.Enter(ctx, scope); err != nil {
		return nil, err
	}
	return bounds, nil
}

// listingMounts counts verified mount boundaries and reports unresolved
// directories in the scope before its entries are paginated.
func listingMounts(ctx context.Context, inventory swathsource.Inventory, metadata reader.Metadata, scope []byte, root rootDevice) (*int64, bool, error) {
	bounds, err := measureBounds(ctx, inventory, metadata, scope, root)
	if err != nil || bounds == nil || !bounds.Reaches(scope) {
		return nil, false, err
	}

	var kept []listing.Entry
	for {
		var count int64
		var uncertain bool
		scan, err := inventory.Walk(ctx, listing.WalkRequest{Prefix: scope}, func(batch listing.WalkBatch) error {
			kept = bounds.Keep(batch.Entries, kept[:0])
			for _, entry := range kept {
				if bounds.NestedMount(entry) {
					count++
				}
				uncertain = uncertain || entry.Kind == listing.KindUnknown || bounds.Uncertain(entry)
			}
			return nil
		})
		if err != nil {
			return nil, false, err
		}
		again, err := bounds.Settle(ctx)
		if err != nil {
			return nil, false, err
		}
		if !again {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if count > 0 || !uncertain && (scan.Complete || scan.Unread == 0 && mountCoverageComplete(metadata, scope)) {
				return &count, uncertain, nil
			}
			return nil, uncertain, nil
		}
	}
}

// mountCoverageComplete accounts for the one_file_system filter, which
// prevents Swath from reporting a complete walk but retains boundary rows.
func mountCoverageComplete(metadata reader.Metadata, scope []byte) bool {
	coverage := metadata.Coverage
	return coverage != nil &&
		coverage.Complete != nil && *coverage.Complete &&
		coverage.StopReason != nil && *coverage.StopReason == "end_of_scope" &&
		coverage.Unreadable != nil && unreadEntries(metadata) == 0 &&
		stopsAtMounts(metadata) && (inventorySource{kind: "local"}).acceptsFilters(coverage.Filters) &&
		!excludesBelow(metadata, scope)
}

// directoryMeasures sums each directory of a page by du's rules, with the
// tally a refresh uses (package du), fed by one walk of each directory
// (measurePage): its files, a hard-linked file once under its smallest
// name, their lengths, their space on disk with its own and every
// directory's, symlink's and other entry's blocks beneath it, and the
// newest file's time, unknown when a counted name has none. A walk stops
// where a refresh's does (bounds), and runs again when it learns it went
// past such a place; a directory below such a place is not counted, as a
// refresh does not reach it. Bytes are unknown when an entry lacks what
// the measure needs, where a refresh truncates; the length when a file is
// left out or has none (listingMeasure). Every directory is uncounted
// when the time limit ends, or when the page holds more hard-linked files
// than a refresh remembers (linkedFiles).
func directoryMeasures(ctx, limited context.Context, inventory swathsource.Inventory, page []listing.Entry, bounds *usage.Bounds, linkedFiles int) ([]*directoryTotal, error) {
	totals := make([]*directoryTotal, len(page))
	var keys []string
	for _, entry := range page {
		if entry.Kind == listing.KindDir && (bounds == nil || bounds.Reaches(entry.Key)) {
			keys = append(keys, string(entry.Key))
		}
	}
	if len(keys) == 0 {
		return totals, nil
	}

	var measured *pageMeasure
	for {
		var err error
		measured, err = measurePage(limited, inventory, keys, bounds, linkedFiles)
		if err == nil && bounds != nil {
			var again bool
			again, err = bounds.Settle(limited)
			if err == nil && again {
				continue
			}
		}
		switch {
		case err != nil && timeLimitEnded(ctx, limited):
			return totals, nil
		case errors.Is(err, du.ErrInodeLimit) || errors.Is(err, errTooManyLinkedFiles):
			omitted := &directoryTotal{multiNameLimit: true}
			for index, entry := range page {
				if entry.Kind == listing.KindDir && (bounds == nil || bounds.Reaches(entry.Key)) {
					totals[index] = omitted
				}
			}
			return totals, nil
		case err != nil:
			return nil, err
		}
		break
	}

	sums := make(map[string]du.Totals, len(keys))
	for _, total := range measured.tally.Result() {
		sums[total.Prefix] = total
	}
	for index, entry := range page {
		key := string(entry.Key)
		if total, ok := sums[key]; ok && entry.Kind == listing.KindDir {
			// A folder with no row of its own, as the folder of a listing
			// of its own rows, has its own blocks left out once.
			if !measured.ownRow[key] {
				total.AllocatedMissing++
			}
			totals[index] = listingMeasure(total, measured.unresolved[key])
		}
	}
	return totals, nil
}

// pageMeasure is one count of a page's directories: the du tally, the
// directories that hold an entry whose kind the listing did not read or a
// file without its space on disk, those whose own row the listing holds,
// and the names of hard-linked files held back, of inodes distinct files.
type pageMeasure struct {
	tally      *du.Tally
	unresolved map[string]bool
	ownRow     map[string]bool
	linked     []listing.Entry
	inodes     map[[2]uint64]struct{}
	plain      []listing.Entry

	// linkedFiles is how many distinct hard-linked files it holds back.
	linkedFiles int
}

// measurePage walks each directory of keys and feeds the tally. The names
// of hard-linked files are held back and fed last, in key order, so that
// each directory counts a file under its smallest name, as a refresh
// reading the listing in key order does, whatever order the walk hands
// them over in. It holds back at most linkedFiles distinct files.
func measurePage(ctx context.Context, inventory swathsource.Inventory, keys []string, bounds *usage.Bounds, linkedFiles int) (*pageMeasure, error) {
	tally, err := du.New(du.Options{Prefixes: keys, MaxInodes: linkedFiles})
	if err != nil {
		return nil, err
	}
	measured := &pageMeasure{tally: tally, unresolved: map[string]bool{}, ownRow: map[string]bool{}, inodes: map[[2]uint64]struct{}{}, linkedFiles: linkedFiles}

	var kept []listing.Entry
	for _, key := range keys {
		_, err := inventory.Walk(ctx, listing.WalkRequest{Prefix: []byte(key)}, func(batch listing.WalkBatch) error {
			entries := batch.Entries
			if bounds != nil {
				kept = bounds.Keep(entries, kept[:0])
				entries = kept
			}
			return measured.add(key, entries, bounds)
		})
		if err != nil {
			return nil, err
		}
	}

	slices.SortFunc(measured.linked, func(left, right listing.Entry) int {
		return bytes.Compare(left.Key, right.Key)
	})
	if err := tally.Add(measured.linked); err != nil {
		return nil, err
	}
	return measured, nil
}

// add feeds the tally the entries of one walk of the directory key, but
// for the names of hard-linked files the tally can identify, which it
// copies and holds back. An entry other than a file is fed without its
// length, which du would add to the sum of the files' lengths.
func (measured *pageMeasure) add(key string, entries []listing.Entry, bounds *usage.Bounds) error {
	measured.plain = measured.plain[:0]
	for _, entry := range entries {
		if string(entry.Key) == key {
			measured.ownRow[key] = true
		}
		if entry.Kind != listing.KindFile {
			entry.Size = nil
		}

		switch {
		case entry.Kind == listing.KindUnknown:
			measured.unresolved[key] = true
		case bounds.Uncertain(entry):
			entry.AllocatedBytes = new(int64)
		case entry.Kind == listing.KindFile && entry.AllocatedBytes == nil:
			// The tally leaves such a file out of every figure, which a
			// refresh truncates.
			measured.unresolved[key] = true
		case linkedFile(entry):
			if err := measured.holdBack(entry); err != nil {
				return err
			}
			continue
		}
		measured.plain = append(measured.plain, entry)
	}
	return measured.tally.Add(measured.plain)
}

// linkedFile reports whether entry is a name of a hard-linked file the
// tally counts, once: not a directory, its space on disk, several links,
// a device and an inode. Any other entry the tally counts or leaves out by
// name, whatever order it arrives in.
func linkedFile(entry listing.Entry) bool {
	return entry.Kind != listing.KindDir && entry.Kind != listing.KindHardlink && entry.AllocatedBytes != nil && entry.Links != nil && *entry.Links > 1 && entry.Device != nil && entry.Inode != nil
}

// holdBack copies a hard-linked file's name to count later, refusing more
// distinct files than linkedFiles.
func (measured *pageMeasure) holdBack(entry listing.Entry) error {
	id := [2]uint64{*entry.Device, *entry.Inode}
	if _, remembered := measured.inodes[id]; !remembered {
		if len(measured.inodes) >= measured.linkedFiles {
			return errTooManyLinkedFiles
		}
		measured.inodes[id] = struct{}{}
	}

	measured.linked = append(measured.linked, keptEntry(entry))
	return nil
}

// keptEntry copies what the tally reads of an entry a walk lends.
func keptEntry(entry listing.Entry) listing.Entry {
	return listing.Entry{
		Key:            bytes.Clone(entry.Key),
		Kind:           entry.Kind,
		Size:           clonePointer(entry.Size),
		AllocatedBytes: clonePointer(entry.AllocatedBytes),
		LastModified:   clonePointer(entry.LastModified),
		Links:          clonePointer(entry.Links),
		Device:         clonePointer(entry.Device),
		Inode:          clonePointer(entry.Inode),
	}
}

func clonePointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

// listingMeasure is a directory's du totals as a refresh publishes them
// (localfs), with its files' length: each the sum of the values the
// listing records, beside the count of what it leaves out (reconcile.Known).
// Both sizes are unknown where an entry lacks its identity, is of a kind
// the listing did not read or is a file without its space on disk, which
// the tally leaves out of every figure (unresolved).
func listingMeasure(sums du.Totals, unresolved bool) *directoryTotal {
	leftOut := storage.LeftOut{UnsizedFiles: min(sums.SizeMissing, sums.Files), UnmeasuredEntries: sums.AllocatedMissing}
	stats := &directoryTotal{ListingStats: storage.ListingStats{Count: sums.Files, LeftOut: leftOut}}
	if sums.Unidentified == 0 && !unresolved {
		stats.Bytes = observation.Known(sums.Allocated, sums.Files, leftOut.UnmeasuredEntries)
		stats.length = observation.Known(sums.Size, sums.Files-leftOut.UnsizedFiles, leftOut.UnsizedFiles)
	}
	if sums.Newest != nil && sums.NewestMissing == 0 {
		newest := sums.Newest.UTC()
		stats.ModifiedAt = &newest
	}
	return stats
}
