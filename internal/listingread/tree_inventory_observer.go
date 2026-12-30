// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// treeInventoryObserver observes registered paths of a remote or imported tree
// Filesystem (EntryTree schemas such as swath/hdfs-entries/v1 and
// swath/external-entries/v1) from its inventory in use.
//
// Unlike localfs.ObserveInventory, EntryTree schemas carry logical sizes
// without POSIX block allocation or link-count identity, may contain implicit
// directories (ancestors with no KindDir row), and may originate from external
// datasets (ProvenanceExternal) that cannot establish absence.
type treeInventoryObserver struct {
	unreadEntriesOnly   *int64
	inventory           swathsource.Inventory
	metadata            reader.Metadata
	publishedAt         time.Time
	version             string
	scopePrefix         string
	canEstablishAbsence bool
	release             func()
}

var (
	_ observation.MultiSource    = (*treeInventoryObserver)(nil)
	_ storage.PathWindowObserver = (*treeInventoryObserver)(nil)
	_ storage.FileLooker         = (*treeInventoryObserver)(nil)
)

// LookForFile looks through the listing as filesystemInventoryObserver's does.
func (observer *treeInventoryObserver) LookForFile(ctx context.Context, limits observation.Limits) (storage.FileLook, error) {
	return lookThroughListing(ctx, observer.inventory, observer.scopePrefix, limits)
}

type pendingTreeDir struct {
	index      int
	path       string
	key        string
	aboveScope bool
}

// ObserveMany returns one result per captured path, in order, batching all
// directory summaries into a single Summarize call. Limits are not accepted:
// an inventory is read whole.
func (observer *treeInventoryObserver) ObserveMany(ctx context.Context, _ observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if ctx == nil || observer == nil || observer.inventory == nil {
		return nil, errors.New("inventory observer: invalid tree observer")
	}
	if limits != (observation.Limits{}) {
		return nil, errors.New("inventory observer: limits are not supported")
	}

	readCtx := objfile.WithCacheMode(ctx, objfile.CacheBypass)
	results := make([]observation.TargetResult, len(paths))
	var pendingDirs []pendingTreeDir

	for i, path := range paths {
		res, meaningful, pendingDir, err := observer.classifyPath(readCtx, i, path)
		if err != nil {
			return nil, inventoryRefreshError(ctx, err)
		}
		if pendingDir != nil {
			pendingDirs = append(pendingDirs, *pendingDir)
			continue
		}
		if meaningful {
			applyRefreshedRangeWindow(extid.Filesystem, observer.metadata, path, &res)
		}
		results[i] = observation.TargetResult{Path: path, Meaningful: meaningful, Blocked: !meaningful, Result: res}
	}

	if len(pendingDirs) > 0 {
		targets := make([]listing.Target, len(pendingDirs))
		for i, dir := range pendingDirs {
			targets[i] = listing.Target{Key: []byte(dir.key), Subtree: true}
		}
		summaries, _, err := observer.inventory.Summarize(readCtx, targets, fileNames)
		if err != nil {
			return nil, inventoryRefreshError(ctx, err)
		}
		if len(summaries) != len(pendingDirs) {
			return nil, errors.New("tree observer: unexpected summary count")
		}
		for i, dir := range pendingDirs {
			res, err := observer.directoryResult(dir.key, dir.aboveScope, summaries[i])
			if err != nil {
				return nil, inventoryRefreshError(ctx, err)
			}
			applyRefreshedRangeWindow(extid.Filesystem, observer.metadata, dir.path, &res)
			results[dir.index] = observation.TargetResult{Path: dir.path, Meaningful: true, Result: res}
		}
	}

	return results, nil
}

func (observer *treeInventoryObserver) classifyPath(ctx context.Context, index int, path string) (observation.Result, bool, *pendingTreeDir, error) {
	if observer.scopePrefix != "" && path != "" && path != observer.scopePrefix && !strings.HasPrefix(path, observer.scopePrefix+"/") {
		return observation.Result{}, false, nil, nil
	}

	if path == "" {
		aboveScope := observer.scopePrefix != ""
		key := directoryKey("")
		if aboveScope {
			key = directoryKey(observer.scopePrefix)
		}
		return observation.Result{}, false, &pendingTreeDir{index: index, path: path, key: key, aboveScope: aboveScope}, nil
	}

	found, err := observer.inventory.Lookup(ctx, []byte(path))
	if err != nil {
		return observation.Result{}, false, nil, err
	}
	if found.State == listing.LookupPresent && found.Entry != nil {
		if found.Entry.Kind == listing.KindDir {
			return observation.Result{}, false, &pendingTreeDir{index: index, path: path, key: directoryKey(path)}, nil
		}
		res, meaningful := observer.observeNonDirEntry(*found.Entry)
		return res, meaningful, nil, nil
	}

	// Check for an implicit directory: no explicit KindDir row at path+"/",
	// but one or more descendants exist under path+"/".
	if found.Reason == nil || !errors.Is(found.Reason, listing.ErrNotDirectory) {
		page, pageErr := observer.inventory.Page(ctx, listing.PageRequest{Prefix: []byte(path + "/"), Limit: 1})
		switch {
		case pageErr == nil && (page.Self != nil || len(page.Entries) > 0):
			return observation.Result{}, false, &pendingTreeDir{index: index, path: path, key: directoryKey(path)}, nil
		case pageErr != nil && !errors.Is(pageErr, listing.ErrNotFound) && !errors.Is(pageErr, listing.ErrNotDirectory) && !errors.Is(pageErr, listing.ErrOutOfScope):
			return observation.Result{}, false, nil, pageErr
		}
	}

	if found.State == listing.LookupAbsent && observer.canEstablishAbsence {
		return observer.baseResult(observation.KindAbsent, observation.CoverageFull), true, nil, nil
	}
	return observation.Result{}, false, nil, nil
}

func (observer *treeInventoryObserver) observeNonDirEntry(entry listing.Entry) (observation.Result, bool) {
	switch entry.Kind {
	case listing.KindFile:
		if entry.Size == nil {
			// The record cannot persist a KindFile observation without any size.
			return observation.Result{}, false
		}
		res := observer.baseResult(observation.KindFile, observation.CoverageFull)
		res.Exact = &observation.Exact{
			Bytes:                 *entry.Size,
			SizeBytes:             new(*entry.Size),
			ModifiedAt:            entry.LastModified,
			AllocationUnavailable: true,
		}
		return res, true
	case listing.KindSymlink:
		return observer.baseResult(observation.KindSymlink, observation.CoverageFull), true
	case listing.KindHardlink, listing.KindOther:
		return observer.baseResult(observation.KindOther, observation.CoverageFull), true
	default:
		return observation.Result{}, false
	}
}

func (observer *treeInventoryObserver) directoryResult(key string, aboveScope bool, summary listing.TargetSummary) (observation.Result, error) {
	if summary.BytesOverflow {
		return observation.Result{}, refuseInventory("the sizes overflow")
	}

	exclusions := excludesBelow(observer.metadata, []byte(key))
	unread := unreadEntries(observer.metadata)
	var full bool
	if observer.canEstablishAbsence {
		full = !aboveScope && summary.Complete && !exclusions
	} else {
		full = !aboveScope && swathsource.ReadEverything(observer.metadata.Coverage) && !exclusions && unread == 0
	}

	coverage := observation.CoverageFull
	if !full {
		coverage = observation.CoverageTruncated
	}
	res := observer.baseResult(observation.KindDirectory, coverage)
	if coverage == observation.CoverageTruncated && !aboveScope && !exclusions {
		res.UnreadEntriesOnly = observer.unreadEntriesOnly
	}
	bytes, sizeBytes := treeSummarySize(summary)
	res.Stats = &observation.Stats{
		Count:                 summary.Entries,
		Bytes:                 bytes,
		SizeBytes:             sizeBytes,
		ModifiedAt:            summary.Newest,
		UnsizedFiles:          summary.SizeMissing,
		AllocationUnavailable: true,
	}
	return res, nil
}

func (observer *treeInventoryObserver) baseResult(kind observation.Kind, coverage observation.Coverage) observation.Result {
	return observation.Result{
		Kind:            kind,
		Coverage:        coverage,
		Consistency:     observation.ConsistencyBestEffort,
		StartedAt:       observer.publishedAt,
		ObservedAt:      observer.publishedAt,
		Producer:        "varve",
		ProducerVersion: observer.version,
	}
}

// PathWindow reports the honest observation window [From, At] for path when
// the listing carries surviving RefreshedRanges.
func (observer *treeInventoryObserver) PathWindow(path string, kind observation.Kind, baseStart, baseEnd *time.Time) (storage.ObservationWindow, bool) {
	if observer == nil {
		return storage.ObservationWindow{}, false
	}
	return pathRangeWindow(extid.Filesystem, observer.metadata, path, kind, baseStart, baseEnd)
}

// Close closes the lister and releases the run's lease; it is idempotent.
func (observer *treeInventoryObserver) Close() error {
	if observer == nil || observer.inventory == nil {
		return nil
	}
	if observer.release != nil {
		defer observer.release()
	}
	return observer.inventory.Close()
}
