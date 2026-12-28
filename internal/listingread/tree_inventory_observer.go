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
)

// ObserveMany returns one result per captured path, in order. Limits are not
// accepted: an inventory is read whole.
func (observer *treeInventoryObserver) ObserveMany(ctx context.Context, _ observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if ctx == nil || observer == nil || observer.inventory == nil {
		return nil, errors.New("inventory observer: invalid tree observer")
	}
	if limits != (observation.Limits{}) {
		return nil, errors.New("inventory observer: limits are not supported")
	}

	readCtx := objfile.WithCacheMode(ctx, objfile.CacheBypass)
	results := make([]observation.TargetResult, len(paths))
	for i, path := range paths {
		res, meaningful, err := observer.observeOne(readCtx, path)
		if err != nil {
			return nil, inventoryRefreshError(ctx, err)
		}
		if meaningful && len(observer.metadata.RefreshedRanges) > 0 {
			if from, at, ok := observationRangeWindow(extid.Filesystem, observer.metadata, nil, nil, path, res.Kind); ok {
				if from != nil {
					res.StartedAt = *from
				} else {
					res.StartedAt = time.Time{}
				}
				res.ObservedAt = at
			}
		}
		results[i] = observation.TargetResult{Path: path, Meaningful: meaningful, Blocked: !meaningful, Result: res}
	}
	return results, nil
}

func (observer *treeInventoryObserver) observeOne(ctx context.Context, path string) (observation.Result, bool, error) {
	if observer.scopePrefix != "" && path != "" && path != observer.scopePrefix && !strings.HasPrefix(path, observer.scopePrefix+"/") {
		return observation.Result{}, false, nil
	}

	if path == "" {
		return observer.observeDirectory(ctx, "", observer.scopePrefix != "")
	}

	found, err := observer.inventory.Lookup(ctx, []byte(path))
	if err != nil {
		return observation.Result{}, false, err
	}
	if found.State == listing.LookupPresent && found.Entry != nil {
		return observer.observeEntry(ctx, path, *found.Entry)
	}

	// Check for an implicit directory: no explicit KindDir row at path+"/",
	// but one or more descendants exist under path+"/".
	if found.Reason == nil || !errors.Is(found.Reason, listing.ErrNotDirectory) {
		page, pageErr := observer.inventory.Page(ctx, listing.PageRequest{Prefix: []byte(path + "/"), Limit: 1})
		switch {
		case pageErr == nil && (page.Self != nil || len(page.Entries) > 0):
			return observer.observeDirectory(ctx, path, false)
		case pageErr != nil && !errors.Is(pageErr, listing.ErrNotFound) && !errors.Is(pageErr, listing.ErrNotDirectory) && !errors.Is(pageErr, listing.ErrOutOfScope):
			return observation.Result{}, false, pageErr
		}
	}

	if found.State == listing.LookupAbsent && observer.canEstablishAbsence {
		return observer.baseResult(observation.KindAbsent, observation.CoverageFull), true, nil
	}
	return observation.Result{}, false, nil
}

func (observer *treeInventoryObserver) observeEntry(ctx context.Context, path string, entry listing.Entry) (observation.Result, bool, error) {
	switch entry.Kind {
	case listing.KindFile:
		if entry.Size == nil {
			// The record cannot persist a KindFile observation without any size.
			return observation.Result{}, false, nil
		}
		res := observer.baseResult(observation.KindFile, observation.CoverageFull)
		res.Exact = &observation.Exact{
			Bytes:        *entry.Size,
			SizeBytes:    new(*entry.Size),
			ModifiedAt:   entry.LastModified,
			NoAllocation: true,
		}
		return res, true, nil
	case listing.KindDir:
		return observer.observeDirectory(ctx, path, false)
	case listing.KindSymlink:
		return observer.baseResult(observation.KindSymlink, observation.CoverageFull), true, nil
	case listing.KindHardlink, listing.KindOther:
		return observer.baseResult(observation.KindOther, observation.CoverageFull), true, nil
	default:
		return observation.Result{}, false, nil
	}
}

func (observer *treeInventoryObserver) observeDirectory(ctx context.Context, path string, aboveScope bool) (observation.Result, bool, error) {
	key := directoryKey(path)
	if aboveScope {
		key = directoryKey(observer.scopePrefix)
	}
	summaries, _, err := observer.inventory.Summarize(ctx, []listing.Target{{Key: []byte(key), Subtree: true}}, fileNames)
	if err != nil {
		return observation.Result{}, false, err
	}
	if len(summaries) != 1 {
		return observation.Result{}, false, errors.New("tree observer: unexpected summary count")
	}
	summary := summaries[0]
	if summary.BytesOverflow {
		return observation.Result{}, false, refuseInventory("the sizes overflow")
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
	stats := &observation.Stats{
		Count:        summary.Entries,
		ModifiedAt:   summary.Newest,
		UnsizedFiles: summary.SizeMissing,
		NoAllocation: true,
	}
	if summary.KnownBytes != nil {
		stats.Bytes = *summary.KnownBytes
	}
	stats.SizeBytes = observation.Known(stats.Bytes, summary.Entries-summary.SizeMissing, summary.SizeMissing)
	res.Stats = stats
	return res, true, nil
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
	if observer == nil || len(observer.metadata.RefreshedRanges) == 0 {
		return storage.ObservationWindow{}, false
	}
	from, at, ok := observationRangeWindow(extid.Filesystem, observer.metadata, baseStart, baseEnd, path, kind)
	if !ok {
		return storage.ObservationWindow{}, false
	}
	return storage.ObservationWindow{From: from, At: at}, true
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
