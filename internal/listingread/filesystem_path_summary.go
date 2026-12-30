// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"

	"github.com/varveio/pathshape"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// FilesystemPatterns reads file names, space on disk and lengths from the
// pinned inventory, in one read admitted (Options.Admit).
// The gaps report what the read left out, and which of the entries the
// listing could not read bear on path.
// recorded is as BucketPatterns has it.
func (source *listingSource) FilesystemPatterns(ctx context.Context, filesystem storage.FilesystemRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string, recorded int64) (pathshape.Summary, explore.FilesystemPatternsGaps, error) {
	readCtx, release, err := source.limits.admit(ctx)
	if err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, err
	}
	defer release()
	summary, gaps, err := source.filesystemPatterns(readCtx, filesystem, id, handle, path, recorded)
	return summary, gaps, admittedCause(ctx, readCtx, err)
}

// filesystemPatterns is FilesystemPatterns, admitted.
func (source *listingSource) filesystemPatterns(ctx context.Context, filesystem storage.FilesystemRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string, recorded int64) (pathshape.Summary, explore.FilesystemPatternsGaps, error) {
	inventory, err := filesystemRecordInventorySource(filesystem)
	if err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, usageCause(err)
	}
	if recorded > source.limits.summaryRowLimit() {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, recordedRowsExceeded(recorded, source.limits.summaryRowLimit())
	}
	lease, err := source.inventories.acquire(ctx, inventory, id, handle)
	if err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, usageCause(inventoryListingRefusal(id, handle, err))
	}
	defer lease.release()
	if lease.handle.ManifestSHA256 != handle.ManifestSHA256 {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, explore.ErrInventoryMoved
	}

	opened := lease.openInventory.listing
	metadata := opened.dataset.Metadata()
	if collectedTier(metadata) == namesTier {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, apierr.New(apierr.CodeNotImplemented,
			"patterns are not supported for a listing of names alone", map[string]any{"storage_id": id.String(), "kind": "filesystem"})
	}

	if err := storage.CheckInventoryScope(id, handle, path); err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, err
	}

	lister, err := source.listingInventory(opened)
	if err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, usageCause(err)
	}
	defer func() { _ = lister.Close() }()

	var rows swathsource.Lister = lister
	readByKey := false
	if handle.ScopePrefix != "" {
		imported := inventory.filesystemScope(metadata)
		path = importManifestPath(handle.ScopePrefix, imported.manifestPrefix(), path)
		if !imported.folderRelative {
			scoped, err := newScopedLister(ctx, lister, scopeKey(metadata))
			if err != nil {
				return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, usageCause(inventoryListingRefusal(id, handle, err))
			}
			rows = scoped
			readByKey = true
		}
	}
	readCtx := objfile.WithCacheMode(ctx, objfile.CacheBypass)
	scope := []byte(path)
	if path != "" {
		scope = append(scope, '/')
	}
	if storage.IsTreeSchema(metadata.SchemaID) {
		result, unread, err := treePatterns(readCtx, rows, scope, source.limits.summaryRowLimit())
		if err != nil {
			return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, source.filesystemPatternsError(ctx, id, handle, opened, result.EntriesRead, true, err)
		}
		return result, explore.FilesystemPatternsGaps{Unread: unread, ScopeUnread: folderUnread(lister, metadata, scope)}, nil
	}
	discovery := patternDiscovery{Lister: rows, scope: scope, rows: source.limits.summaryRowLimit()}
	read := filesystemPatternRead{limit: source.limits.linkedFileLimit()}
	if handle.ScopePrefix == "" {
		read.rootBlocks = manifestRootAllocatedBytes(metadata)
	}
	if stopsAtMounts(metadata) {
		read.oneFilesystem = true
		if readByKey {
			// The lease keeps the root device of the listing read as it
			// is. A listing of one prefix read by its key takes the root's
			// from its own folder (scopedLister).
			read.root, err = localfs.InventoryRootDevice(readCtx, &discovery)
		} else {
			read.root, err = lease.entry.root.get(readCtx, handle.InventoryID, &discovery)
		}
		if err != nil {
			return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, source.filesystemPatternsError(ctx, id, handle, opened, discovery.entries, false, err)
		}
	}
	result, err := read.compute(readCtx, &discovery, discovery.Lister, id, handle.InventoryID)
	if err != nil {
		return pathshape.Summary{}, explore.FilesystemPatternsGaps{}, source.filesystemPatternsError(ctx, id, handle, opened, result.EntriesRead, true, err)
	}
	return result, explore.FilesystemPatternsGaps{Unread: read.unread, Omitted: read.omitted, ScopeUnread: folderUnread(lister, metadata, scope)}, nil
}

func (source *listingSource) filesystemPatternsError(ctx context.Context, id extid.StorageID, handle storage.InventoryHandleRecord, opened *swathListing, entriesRead int64, evict bool, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return &pathshape.Stopped{Entries: entriesRead, Err: ctxErr}
	}
	if refusal, limited := rowLimited(err); limited {
		return refusal
	}
	if evict && refusedUsage(err) {
		source.inventories.evict(id, opened)
	}
	return usageCause(inventoryListingRefusal(id, handle, err))
}

// treePatterns computes path patterns over an EntryTree Filesystem listing,
// emitting regular files (KindFile) by logical length without local POSIX
// block allocation or hard-link identity.
func treePatterns(ctx context.Context, rows usage.Walker, scope []byte, rowLimit int64) (pathshape.Summary, int64, error) {
	var entriesRead, maxUnread int64
	result, err := pathshape.Compute(ctx, func(emit func(string, int64) error) error {
		var entries, unread int64
		_, walkErr := rows.Walk(ctx, listing.WalkRequest{Prefix: scope, Workers: 1}, func(batch listing.WalkBatch) error {
			entries += int64(len(batch.Entries))
			unread += int64(len(batch.Unread))
			if entries > rowLimit {
				return summaryRowsExceeded(entries, rowLimit)
			}
			for _, entry := range batch.Entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				switch entry.Kind {
				case listing.KindUnknown:
					unread++
				case listing.KindFile:
					size := pathshape.UnknownLength
					if entry.Size != nil {
						size = *entry.Size
					}
					if err := emit(string(entry.Key[len(scope):]), size); err != nil {
						return err
					}
				}
			}
			return nil
		})
		entriesRead = max(entriesRead, entries)
		maxUnread = max(maxUnread, unread)
		if entries == 0 && (errors.Is(walkErr, listing.ErrNotFound) || errors.Is(walkErr, listing.ErrNotDirectory)) {
			return nil
		}
		return walkErr
	})
	result.EntriesRead = entriesRead
	return result, maxUnread, err
}

// patternDiscovery records progress before the walks. On a root cache miss,
// it counts the in-scope rows from ordered root pages and the first probe
// with a child. The last root key, probe key and scope lookup let the walks
// count each of those rows only once. Discovery refuses with
// PATH_PATTERNS_READ_LIMIT as soon as it has counted more than rows, before it asks
// for another page.
type patternDiscovery struct {
	swathsource.Lister
	scope     []byte
	rows      int64
	lastRoot  []byte
	probe     []byte
	foundSelf bool
	entries   int64
}

// count counts one distinct in-scope row and checks the row limit.
func (discovery *patternDiscovery) count() error {
	discovery.entries++
	if discovery.entries > discovery.rows {
		return summaryRowsExceeded(discovery.entries, discovery.rows)
	}
	return nil
}

func (discovery *patternDiscovery) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	page, err := discovery.Lister.Page(ctx, request)
	if err != nil {
		return page, err
	}

	for _, entry := range page.Entries {
		if !bytes.HasPrefix(entry.Key, discovery.scope) {
			continue
		}
		if directoryMayBeImplied(entry) {
			continue
		}
		if err := discovery.count(); err != nil {
			return listing.Page{}, err
		}
	}
	for _, entry := range page.Entries {
		if !bytes.HasPrefix(entry.Key, discovery.scope) || !directoryMayBeImplied(entry) {
			continue
		}

		found, err := discovery.Lister.Lookup(ctx, entry.Key)
		if err != nil {
			return listing.Page{}, err
		}
		if found.State == listing.LookupPresent {
			if err := discovery.count(); err != nil {
				return listing.Page{}, err
			}
		} else if len(request.Prefix) > 0 {
			return page, nil
		}
	}

	if len(page.Entries) > 0 {
		last := page.Entries[len(page.Entries)-1].Key
		if len(request.Prefix) == 0 {
			discovery.lastRoot = append(discovery.lastRoot[:0], last...)
		} else if bytes.HasPrefix(last, discovery.scope) {
			discovery.probe = bytes.Clone(last)
		}
	}
	return page, nil
}

// A page can supply a directory implied by its children's keys. Only an
// actual inventory row counts. A directory with metadata has such a row.
func directoryMayBeImplied(entry listing.Entry) bool {
	return entry.Kind == listing.KindDir && entry.Device == nil && entry.Inode == nil &&
		entry.Links == nil && entry.Size == nil && entry.AllocatedBytes == nil && entry.LastModified == nil
}

func (discovery *patternDiscovery) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	found, err := discovery.Lister.Lookup(ctx, key)
	if err == nil && found.State == listing.LookupPresent && bytes.Equal(found.Entry.Key, discovery.scope) && !discovery.saw(found.Entry.Key) {
		discovery.foundSelf = true
		if err := discovery.count(); err != nil {
			return listing.LookupResult{}, err
		}
	}
	return found, err
}

func (discovery *patternDiscovery) saw(key []byte) bool {
	return (discovery.foundSelf && bytes.Equal(key, discovery.scope)) ||
		(len(discovery.probe) > 0 && bytes.Equal(key, discovery.probe)) ||
		(len(discovery.lastRoot) > 0 && bytes.Compare(key, discovery.lastRoot) <= 0 &&
			bytes.IndexByte(bytes.TrimSuffix(key, []byte("/")), '/') < 0)
}

// filesystemPatternRead is one summary's read. rootBlocks is the listing
// root's blocks, as a usage report takes them (manifestRootAllocatedBytes).
type filesystemPatternRead struct {
	root          *uint64
	rootBlocks    *int64
	oneFilesystem bool
	limit         int
	names         map[[2]uint64]struct{}
	unread        int64
	omitted       bool
}

func (read *filesystemPatternRead) compute(ctx context.Context, discovery *patternDiscovery, rows usage.Walker, id extid.StorageID, inventory *extid.Payload) (pathshape.Summary, error) {
	scope := discovery.scope

	// An ordered walk sees a directory before all of its descendants, so
	// only the current stopped subtree needs to be remembered.
	reached := true
	var bounds *usage.Bounds
	if read.oneFilesystem {
		bounds = usage.NewBounds(discovery, read.root)
	}
	if read.oneFilesystem && len(scope) > 0 {
		var err error
		reached, err = bounds.Enter(ctx, scope)
		if err != nil {
			return pathshape.Summary{EntriesRead: discovery.entries}, err
		}
		read.omitted = !reached
	}

	var entriesRead int64
	result, err := pathshape.ComputeFilesystem(ctx, func(recount bool, emit func(string, int64, int64) error) (pathshape.ScopeFigures, error) {
		if !reached {
			return pathshape.ScopeFigures{}, ctx.Err()
		}
		var tally *usage.Tally
		if recount {
			tally = usage.NewTally()
			if len(scope) == 0 {
				if err := tally.AddEntries([]listing.Entry{{Kind: listing.KindDir, AllocatedBytes: read.rootBlocks}}, nil); err != nil {
					return pathshape.ScopeFigures{}, err
				}
			}
		}

		clear(read.names)
		var entries, overlap, unread int64
		var stopped []byte
		var kept []listing.Entry
		_, err := rows.Walk(ctx, listing.WalkRequest{Prefix: scope, Workers: 1}, func(batch listing.WalkBatch) error {
			entries += int64(len(batch.Entries))
			if discovery.entries > 0 {
				for _, entry := range batch.Entries {
					if discovery.saw(entry.Key) {
						overlap++
					}
				}
			}
			unread += int64(len(batch.Unread))
			if total := discovery.entries + entries - overlap; total > discovery.rows {
				return summaryRowsExceeded(total, discovery.rows)
			}
			// The tally counts every entry reached, a boundary folder's own
			// row as usage.Bounds does; the summary's files are regular files.
			kept = kept[:0]
			for _, entry := range batch.Entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(stopped) > 0 && bytes.HasPrefix(entry.Key, stopped) {
					continue
				}
				switch {
				case entry.Kind == listing.KindUnknown:
					unread++
					continue
				case !usage.Identified(entry):
					// What the listing cannot identify is left out; only
					// a file left out truncates the summary.
					read.omitted = read.omitted || entry.Kind == listing.KindFile
					continue
				}
				relative := entry
				relative.Key = entry.Key[len(scope):]
				kept = append(kept, relative)
				if read.oneFilesystem && entry.Kind == listing.KindDir && (read.root == nil || entry.Device == nil || *read.root != *entry.Device) {
					read.omitted = read.omitted || read.root == nil || entry.Device == nil
					stopped = append(stopped[:0], entry.Key...)
					continue
				}
				ok, err := read.claim(entry, id, inventory)
				if err != nil {
					return err
				}
				if ok {
					allocated, length := pathshape.UnknownLength, pathshape.UnknownLength
					if entry.AllocatedBytes != nil {
						allocated = *entry.AllocatedBytes
					}
					if entry.Size != nil {
						length = *entry.Size
					}
					if err := emit(string(entry.Key[len(scope):]), allocated, length); err != nil {
						return err
					}
				}
			}
			if tally == nil {
				return nil
			}
			err := tally.AddEntries(kept, bounds)
			if errors.As(err, new(usage.MultiNameLimitError)) {
				return multiNameLimit(id, inventory)
			}
			return err
		})
		entriesRead = max(entriesRead, entries-overlap)
		read.unread = max(read.unread, unread)
		if entries == 0 && (errors.Is(err, listing.ErrNotFound) || errors.Is(err, listing.ErrNotDirectory)) {
			if tally == nil {
				return pathshape.ScopeFigures{}, nil
			}
			return filesystemScopeFigures(tally), nil
		}
		if err != nil || tally == nil {
			return pathshape.ScopeFigures{}, err
		}
		return filesystemScopeFigures(tally), nil
	})
	result.EntriesRead = discovery.entries + entriesRead
	return result, err
}

func filesystemMeasure(m usage.Measure) pathshape.Measure {
	a := m.Allocation
	return pathshape.Measure{Count: m.Objects, Size: a.Bytes, Unsized: a.Missing, Entries: a.Known + a.Missing, Length: m.Bytes, Unlengthed: m.Unsized}
}

func filesystemScopeFigures(tally *usage.Tally) pathshape.ScopeFigures {
	figures := tally.Result()
	children := make([]pathshape.ScopeFolder, len(figures.Children))
	for i, child := range figures.Children {
		children[i] = pathshape.ScopeFolder{
			Label:      child.Label,
			Measure:    filesystemMeasure(child.Measure),
			NonFiles:   filesystemMeasure(child.NonFiles),
			SoleObject: child.SoleObject(),
		}
	}
	return pathshape.ScopeFigures{
		Total:          filesystemMeasure(figures.Total),
		Direct:         filesystemMeasure(figures.Direct),
		Others:         filesystemMeasure(figures.NonFiles),
		Children:       children,
		FoldersOverlap: tally.FoldersOverlap(),
	}
}

// claim reports whether entry is a file this pass has yet to hand on: once
// for each file, under its first name. The caller has checked that entry is
// usage.Identified.
func (read *filesystemPatternRead) claim(entry listing.Entry, id extid.StorageID, inventory *extid.Payload) (bool, error) {
	if entry.Kind != listing.KindFile {
		return false, nil
	}
	if *entry.Links == 1 {
		return true, nil
	}

	identity := [2]uint64{*entry.Device, *entry.Inode}
	if _, seen := read.names[identity]; seen {
		return false, nil
	}
	if len(read.names) >= read.limit {
		return false, multiNameLimit(id, inventory)
	}
	if read.names == nil {
		read.names = make(map[[2]uint64]struct{})
	}
	read.names[identity] = struct{}{}
	return true, nil
}
