// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// ResolveNamedListing opens the listing of an inventory a refresh names
// for a Filesystem (storage.NamedListingResolver), apart from the
// inventory in use and the browser that holds that one open. The listing
// must be the one handle records: its manifest's SHA-256, in this
// Filesystem's schema. It is admitted as a listing in use is, of the
// whole Filesystem or of one prefix of it, which the record holds and the
// caller checks the path against; the observer reads it by the live
// observer's rules over the listing (localfs.ObserveInventory). Any
// root device information comes from the listing itself. A failure for
// the index limit is marked so (markIndexLimit).
func (resolver *inventoryResolver) ResolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	return admittedSource(ctx, resolver.limits, func(ctx context.Context, release func()) (observation.MultiSource, error) {
		observer, err := resolver.resolveNamedListing(ctx, id, binding, handle, release)
		return observer, markIndexLimit(err)
	})
}

// resolveNamedListing is ResolveNamedListing, admitted: the source it
// returns calls admitted once it is closed.
func (resolver *inventoryResolver) resolveNamedListing(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord, admitted func()) (observation.MultiSource, error) {
	if ctx == nil || resolver == nil || resolver.version == "" || id.Type != extid.Filesystem {
		return nil, errors.New("refresh observer: invalid named listing resolver")
	}
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		return nil, err
	}
	if err := checkHandleShape(handle); err != nil {
		return nil, err
	}

	listing, err := openRecordedDataset(ctx, handle, nil, resolver.limits.recordedReads().forInventory(id, handle.InventoryID))
	if err != nil {
		return nil, err
	}
	metadata := listing.Metadata()
	if err := admitNamedListing(ctx, listing, source, handle); err != nil {
		return nil, errors.Join(err, listing.Close())
	}
	inventory, err := listing.inventory()
	if err != nil {
		return nil, errors.Join(err, listing.Close())
	}

	lister, err := newScopedLister(ctx, inventory, scopeKey(metadata))
	if err != nil {
		return nil, errors.Join(err, inventory.Close(), listing.Close())
	}

	listed := withUnread(localfs.Inventory{
		Lister:            lister,
		Excluded:          metadata.Coverage.Exclusions,
		UnreadEntriesOnly: handle.UnreadEntriesOnly,
		ListedAt:          handle.PublishedAt,
	}, metadata, scopedGaps(inventory, len(scopeKey(metadata)) > 0), handle.UnreadEntriesOnly != nil)
	release := releasing(func() { _ = listing.Close() }, admitted)
	manifestPrefix := handle.ScopePrefix
	if handle.ScopePrefix != "" {
		manifestPrefix = source.filesystemScope(metadata).manifestPrefix()
	}
	return &filesystemInventoryObserver{inventory: listed, metadata: metadata, version: resolver.version, release: release, scopePrefix: handle.ScopePrefix, manifestPrefix: manifestPrefix}, nil
}

// admitNamedListing refuses a listing that is not the one handle records,
// or that a refresh may not read: of another source or schema, with
// another manifest, of a scope that is neither the whole Filesystem nor
// one prefix of it, or one that only browsing may read
// (filesystemRefreshRefusal). Every part is then checked against the
// schema, as an opening for use checks them (checkOpenedParts). What use
// requires of a listing before it is put in use (that it reached the end
// of its scope, unfiltered: inventorySource.acceptWhole) is not asked: the
// record holds the listing completed, and a refresh from one whose result
// is truncated leaves out what it did not reach (storage.Refresher.RefreshNamed).
// One refused all the same is refused as incomplete (incompleteCoverage) where
// it is, as putting it in use is.
func admitNamedListing(ctx context.Context, listing *swathListing, source inventorySource, handle storage.InventoryHandleRecord) error {
	metadata := listing.Metadata()
	if err := admitNamedManifest(metadata, source, handle); err != nil {
		return cmp.Or(incompleteCoverage(metadata), err)
	}
	return checkOpenedParts(ctx, listing, handle)
}

// admitNamedManifest is what admitNamedListing asks of the manifest.
func admitNamedManifest(metadata reader.Metadata, source inventorySource, handle storage.InventoryHandleRecord) error {
	switch {
	case !metadata.Swath:
		return refuseInventory("the manifest has no extensions.swath")
	case metadata.SchemaID != source.schema:
		return refuseInventory("schema %s, expected %s", metadata.SchemaID, source.schema)
	}
	scope := source.filesystemScope(metadata)
	if handle.ScopePrefix != "" && (scope.folderRelative || scope.rootAlias != "" || scope.prefix != handle.ScopePrefix) {
		if err := source.acceptRecordedScope(metadata, handle.ScopePrefix); err != nil {
			return err
		}
	} else {
		if err := source.acceptSource(metadata); err != nil {
			return err
		}
		if err := acceptNamedScope(metadata.Scope); err != nil {
			return err
		}
	}
	return filesystemRefreshRefusal(metadata)
}

// acceptNamedScope accepts the scope of a listing of the whole source, or
// of one prefix of it named by its folder's key.
func acceptNamedScope(scope *reader.Scope) error {
	switch {
	case scope == nil || scope.Kind == nil:
		return missingMember("scope.kind")
	case *scope.Kind == "whole" && (scope.Prefix == nil || *scope.Prefix == ""):
		return nil
	case *scope.Kind == "prefix" && scope.Prefix != nil && strings.HasSuffix(*scope.Prefix, "/"):
		return nil
	case *scope.Kind == "prefix":
		return refuseInventory("scope.kind %q without a folder's key in scope.prefix", *scope.Kind)
	}
	return refuseInventory("scope.kind %q", *scope.Kind)
}

// scopeKey is the key of the folder a listing of one prefix lists, as its
// manifest names it, and nil for a listing of the whole source.
func scopeKey(metadata reader.Metadata) []byte {
	scope := metadata.Scope
	if scope == nil || scope.Kind == nil || *scope.Kind != "prefix" || scope.Prefix == nil {
		return nil
	}
	return []byte(*scope.Prefix)
}

// scopedLister is the lister of a listing of one prefix as a refresh from
// it reads the tree. The listing holds nothing outside its folder, and
// refuses any question above it. A refresh asks two: the page of a folder
// on the way to the scope, for the device of the root
// (localfs.InventoryRootDevice), and the lookup of each folder on the way
// to a path, for the device of each (crossing a mount). Both are answered
// from the scoped folder's own row: every folder above it holds the next
// on the way, on the folder's device, which is the root's as far as the
// listing can tell, since it was kept to the folder's filesystem. The
// lookup of the folder by its path is the lookup of its key. Every other
// request is the listing's own.
type scopedLister struct {
	swathsource.Lister
	scope []byte

	// folder is the scoped folder's own row, nil for a listing of the
	// whole source or one that holds no directory row at its scope.
	folder *listing.Entry
}

// newScopedLister is the lister of inventory read as a listing of the
// folder scope, or of the whole source when scope is nil.
func newScopedLister(ctx context.Context, inventory swathsource.Lister, scope []byte) (scopedLister, error) {
	lister := scopedLister{Lister: inventory, scope: scope}
	if scope == nil {
		return lister, nil
	}

	found, err := inventory.Lookup(ctx, scope)
	if err != nil {
		return scopedLister{}, err
	}
	if found.State == listing.LookupPresent && found.Entry.Kind == listing.KindDir {
		lister.folder = found.Entry
	}
	return lister, nil
}

// above reports whether key is the root or a folder's key above the scope.
func (lister scopedLister) above(key []byte) bool {
	return lister.scope != nil && len(key) < len(lister.scope) && bytes.HasPrefix(lister.scope, key) && (len(key) == 0 || key[len(key)-1] == '/')
}

// toward is the entry of the folder directly in prefix, a folder above the
// scope, on the way to it: the scoped folder's own row when it is that
// one, and otherwise a folder on its device.
func (lister scopedLister) toward(prefix []byte) listing.Entry {
	next := bytes.IndexByte(lister.scope[len(prefix):], '/')
	key := lister.scope[:len(prefix)+next+1]
	if len(key) == len(lister.scope) {
		return *lister.folder
	}
	return listing.Entry{Key: bytes.Clone(key), Kind: listing.KindDir, Device: lister.folder.Device}
}

// Page answers a page of a folder above the scope with the one folder in
// it on the way to the scope.
func (lister scopedLister) Page(ctx context.Context, request listing.PageRequest) (listing.Page, error) {
	if !lister.above(request.Prefix) {
		return lister.Lister.Page(ctx, request)
	}
	if lister.folder == nil || request.Token != "" {
		return listing.Page{}, nil
	}
	return listing.Page{Entries: []listing.Entry{lister.toward(request.Prefix)}}, nil
}

// Lookup answers the folder's path as its key, which ends in a slash, and
// a folder above the scope as one on the folder's device.
func (lister scopedLister) Lookup(ctx context.Context, key []byte) (listing.LookupResult, error) {
	switch {
	case lister.scope != nil && len(key)+1 == len(lister.scope) && bytes.HasPrefix(lister.scope, key):
		key = lister.scope
	case lister.above(key) && len(key) > 0:
		if lister.folder == nil {
			return listing.LookupResult{}, nil
		}
		above := lister.toward(key[:bytes.LastIndexByte(key[:len(key)-1], '/')+1])
		return listing.LookupResult{State: listing.LookupPresent, Entry: &above}, nil
	}
	return lister.Lister.Lookup(ctx, key)
}
