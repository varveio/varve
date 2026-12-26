// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

var _ storage.FiguresCounter = (*listingSource)(nil)

// ReadFigures counts the pinned listing of a Bucket's inventory in use,
// as source names it, into stored totals (usage.AnalyzeInventory), in one
// read of every object in request.Workers ranges of consecutive keys, or
// the listing's walkWorkers where fewer, each in key order
// (orderedListing). It reads the listing as grouping does
// (ReadGroupOwn): a remote one through the lease, whose pins refuse a part
// replaced since admission, and a local one opened afresh, which checks
// every part. A lease of a later version than source names is a
// storage.FiguresChangedError, before anything is read. It writes
// nothing.
func (source *listingSource) ReadFigures(ctx context.Context, id extid.StorageID, figures storage.FiguresSource, request usage.FiguresRequest) (usage.Figures, error) {
	return source.readFigures(ctx, id, figures, "", request)
}

// ReadPathFigures counts, as ReadFigures counts every key, the keys at or
// under path alone (keySpan), read in their order: a read whose cost
// follows the objects there (storage.FiguresCounter).
func (source *listingSource) ReadPathFigures(ctx context.Context, id extid.StorageID, figures storage.FiguresSource, path string, request usage.FiguresRequest) (usage.Figures, error) {
	return source.readFigures(ctx, id, figures, path, request)
}

// readFigures counts the keys at or under path of the listing, admitted
// (Options.Admit).
func (source *listingSource) readFigures(ctx context.Context, id extid.StorageID, figures storage.FiguresSource, path string, request usage.FiguresRequest) (usage.Figures, error) {
	return admitted(ctx, source.limits, func(ctx context.Context) (usage.Figures, error) {
		return source.countFigures(ctx, id, figures, path, request)
	})
}

// countFigures is readFigures, admitted.
func (source *listingSource) countFigures(ctx context.Context, id extid.StorageID, figures storage.FiguresSource, path string, request usage.FiguresRequest) (usage.Figures, error) {
	binding, err := bindingInventorySource(figures.Binding)
	if err != nil {
		return usage.Figures{}, err
	}
	lease, err := source.inventories.acquire(ctx, binding, id, figures.Handle)
	if err != nil {
		return usage.Figures{}, err
	}
	defer lease.release()
	if lease.handle.ManifestSHA256 != figures.Handle.ManifestSHA256 {
		// The lease moved to a later version of the inventory: counting
		// it would be refused at publication.
		return usage.Figures{}, &storage.FiguresChangedError{Change: storage.FiguresInventoryChanged, Current: figures.Handle.InventoryID}
	}

	opened := lease.listing
	if !RemoteLocation(figures.Handle.Location) {
		opened, err = reopenSwathListing(ctx, figures.Handle, binding, lease.entry.cache, source.limits.recordedReads())
		if err != nil {
			return usage.Figures{}, source.inventories.admissionError(ctx, figures.Handle, err)
		}
		defer opened.Close()
	}
	listing, err := newOrderedListing(opened.dataset, opened.walkWorkers)
	if err != nil {
		return usage.Figures{}, err
	}
	if request.ObserveOnly {
		// A read that only observes its objects takes their lengths alone.
		shape := listing.shape
		listing.shape = bucketShape{columns: shape.columns[:1], modified: -1, class: -1, sizeRequired: shape.sizeRequired}
	}
	listing.span = keySpan(path)
	request.UnreadEntries = unreadEntries(opened.dataset.Metadata())
	return usage.AnalyzeInventory(ctx, listing, request)
}

// ReadFiguresWindows returns per-path surviving-range observation windows for
// source's inventory when its manifest carries RefreshedRanges, or nil when
// the manifest has no refreshed ranges.
func (source *listingSource) ReadFiguresWindows(ctx context.Context, id extid.StorageID, figures storage.FiguresSource, paths map[string]observation.Kind, baseStart, baseEnd *time.Time) (map[string]storage.ObservationWindow, error) {
	return admitted(ctx, source.limits, func(ctx context.Context) (map[string]storage.ObservationWindow, error) {
		binding, err := bindingInventorySource(figures.Binding)
		if err != nil {
			return nil, err
		}
		lease, err := source.inventories.acquire(ctx, binding, id, figures.Handle)
		if err != nil {
			return nil, err
		}
		defer lease.release()
		if lease.handle.ManifestSHA256 != figures.Handle.ManifestSHA256 {
			return nil, &storage.FiguresChangedError{Change: storage.FiguresInventoryChanged, Current: figures.Handle.InventoryID}
		}
		metadata := lease.listing.Metadata()
		if len(metadata.RefreshedRanges) == 0 {
			return nil, nil
		}
		windows := make(map[string]storage.ObservationWindow, len(paths))
		for path, kind := range paths {
			if from, at, ok := observationRangeWindow(id.Type, metadata, baseStart, baseEnd, path, kind); ok {
				windows[path] = storage.ObservationWindow{From: from, At: at}
			}
		}
		return windows, nil
	})
}
