// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// inventoryObserver observes registered Bucket paths from one Swath run,
// attached or imported, through its Summarize answer. Every result is
// observed at the run's publication time. checkKeys walks the whole run
// first, so an import refuses a key the reader refuses, such as one holding
// a NUL. readError maps a failed read: an attached run's refusal asks for
// another attachment, an imported one's names the directory's dataset as
// invalid. Close releases an attached run's lease.
type inventoryObserver struct {
	unreadEntriesOnly *int64
	inventory         swathsource.Inventory
	metadata          reader.Metadata
	checkKeys         bool
	publishedAt       time.Time
	version           string
	readError         func(context.Context, error) error
	release           func()
}

// CheckListing opens the listing handle names as a read of binding's inventory
// in use does (checkRecordedListing), and returns when its manifest says it was
// published (storage.ListingPublication). A failure for the index limit is marked
// so (markIndexLimit).
func (resolver *inventoryResolver) CheckListing(ctx context.Context, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (time.Time, error) {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return time.Time{}, err
	}
	if err := checkHandleShape(handle); err != nil {
		return time.Time{}, err
	}
	return admitted(ctx, resolver.limits, func(ctx context.Context) (time.Time, error) {
		listing, err := openRecordedDataset(ctx, handle, nil, resolver.limits.recordedReads())
		if err != nil {
			return time.Time{}, err
		}
		defer func() { _ = listing.Close() }()

		if err := checkRecordedListing(ctx, listing, source, handle); err != nil {
			return time.Time{}, markIndexLimit(err)
		}
		return *listing.Metadata().PublishedAt, nil
	})
}

// ListingSpace returns the pinned Filesystem listing's recorded volume space,
// or nil for a Bucket listing or one without a complete measurement.
func (resolver *inventoryResolver) ListingSpace(ctx context.Context, handle storage.InventoryHandleRecord) (*usage.FilesystemSpace, error) {
	metadata, err := resolver.pinnedListingMetadata(ctx, handle)
	if err != nil {
		return nil, err
	}
	if metadata.Source == nil || metadata.Source.Kind == nil || *metadata.Source.Kind != "local" {
		return nil, nil
	}
	return filesystemSpace(metadata, time.Now()), nil
}

// pinnedListingMetadata is pinnedListingMetadata of handle, admitted and
// with the resolver's reads.
func (resolver *inventoryResolver) pinnedListingMetadata(ctx context.Context, handle storage.InventoryHandleRecord) (reader.Metadata, error) {
	return admitted(ctx, resolver.limits, func(ctx context.Context) (reader.Metadata, error) {
		return pinnedListingMetadata(ctx, handle, resolver.limits.recordedReads())
	})
}

func pinnedListingMetadata(ctx context.Context, handle storage.InventoryHandleRecord, reads DatasetReads) (reader.Metadata, error) {
	listing, err := openRecordedDataset(ctx, handle, nil, reads)
	if err != nil {
		return reader.Metadata{}, err
	}
	defer func() { _ = listing.Close() }()

	return listing.dataset.Metadata(), nil
}

// ListingOnDevice reports whether the top level of the listing handle names
// fits a root on device (listingOnDevice), refusing a manifest other than
// the one handle names (storage.ListingVolume). A failure for the index
// limit is marked so (markIndexLimit).
func (resolver *liveResolver) ListingOnDevice(ctx context.Context, binding storage.RefreshBinding, handle storage.InventoryHandleRecord, device *uint64, rootID *storage.VolumeID) (bool, error) {
	if binding.IsRemoteFilesystem() {
		return true, nil
	}
	if storage.DifferentVolumeID(rootID, handle.VolumeID) {
		return false, nil
	}

	if handle.ScopePrefix != "" {
		if !binding.OnThisMachine() {
			return false, nil
		}
		source, err := bindingInventorySource(binding)
		if err != nil {
			return false, err
		}
		canonical, placed, placedID := placeImportFolder(ctx, source.root, handle.ScopePrefix)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if placed == nil || canonical != handle.ScopePrefix || device != nil && *placed != *device ||
			storage.DifferentVolumeID(rootID, placedID) || storage.DifferentVolumeID(handle.VolumeID, placedID) {
			return false, nil
		}
		device = placed
	}
	if device == nil {
		return resolver.ListingVolumeMatches(ctx, binding, handle.VolumeID)
	}

	return admitted(ctx, resolver.limits, func(ctx context.Context) (bool, error) {
		return resolver.listingOnDevice(ctx, handle, *device)
	})
}

// listingOnDevice is ListingOnDevice of a listing that is read, admitted.
func (resolver *liveResolver) listingOnDevice(ctx context.Context, handle storage.InventoryHandleRecord, device uint64) (bool, error) {
	opened, err := openRecordedDataset(ctx, handle, nil, resolver.limits.recordedReads())
	if err != nil {
		return false, err
	}
	defer func() { _ = opened.Close() }()

	inventory, err := opened.inventory()
	if err != nil {
		return false, err
	}
	defer func() { _ = inventory.Close() }()

	fits, err := listingOnDevice(ctx, inventory, device, scopeKey(opened.Metadata()))
	return fits, markIndexLimit(err)
}

// ListingVolumeMatches compares the recorded listing identity with an opened
// local root. Without either observation the existing checks decide.
func (resolver *liveResolver) ListingVolumeMatches(ctx context.Context, binding storage.RefreshBinding, recorded *storage.VolumeID) (bool, error) {
	if recorded == nil || !binding.OnThisMachine() || binding.IsRemoteFilesystem() {
		return true, nil
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		return false, err
	}
	root, err := localfs.OpenSearchDirectory(ctx, source.root)
	if err != nil {
		return true, ctx.Err()
	}
	defer root.Close()

	live, err := resolver.readVolumeID(ctx, root)
	return !storage.DifferentVolumeID(recorded, live), err
}

func (resolver *liveResolver) readVolumeID(ctx context.Context, root *os.File) (*storage.VolumeID, error) {
	return resolver.volumeProbe.ReadVolumeID(ctx, root)
}

// listingOnDevice reports whether the listing's top level fits a root on
// device: every entry directly in the root that is not a directory, and
// every directory there the listing entered, is on device, and when any
// entry there records a device, one is on device. A directory on another
// device that the listing did not enter may be a mount point. A listing
// that records no device at its top level fits any device.
func listingOnDevice(ctx context.Context, inventory swathsource.Lister, device uint64, prefix []byte) (bool, error) {
	recorded, matched := false, false
	request := listing.PageRequest{Prefix: prefix, Limit: 1000}
	for {
		page, err := inventory.Page(ctx, request)
		if err != nil {
			return false, err
		}

		for _, entry := range page.Entries {
			if entry.Device == nil {
				continue
			}
			recorded = true
			if *entry.Device == device {
				matched = true
				continue
			}
			if entry.Kind != listing.KindDir {
				return false, nil
			}

			held, err := inventory.Page(ctx, listing.PageRequest{Prefix: entry.Key, Limit: 1})
			if err != nil {
				return false, err
			}
			if len(held.Entries) > 0 {
				return false, nil
			}
		}

		if page.Next == "" {
			return matched || !recorded, nil
		}
		request.Token = page.Next
	}
}

// ResolveInventory leases the attached run captured before allocation from
// the inventory browser, which opens and validates it once and shares it with
// browsing. When the browser finds the version handle names gone and the
// record at a later one, nothing is read: the refresh is
// storage.ErrInventoryVersionChanged, and reads the record again. A
// Bucket's run is observed through its summary; a Filesystem's, when it
// feeds refresh (filesystemRefreshRefusal), by the live observer's rules.
func (resolver *inventoryResolver) ResolveInventory(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	if ctx == nil || resolver == nil || resolver.version == "" || id.Type != extid.Bucket && id.Type != extid.Filesystem {
		return nil, errors.New("refresh observer: invalid inventory resolver")
	}
	return admittedSource(ctx, resolver.limits, func(ctx context.Context, release func()) (observation.MultiSource, error) {
		return resolver.resolveInventory(ctx, id, binding, handle, release)
	})
}

// resolveInventory is ResolveInventory, admitted: the source it returns
// calls admitted once it is closed.
func (resolver *inventoryResolver) resolveInventory(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, handle storage.InventoryHandleRecord, admitted func()) (observation.MultiSource, error) {
	if resolver.inventories == nil {
		return nil, apierr.New(apierr.CodeCapabilityUnavailable, "inventory refresh is unavailable", nil)
	}
	if err := binding.Validate(); err != nil {
		return nil, err
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		return nil, err
	}

	browser := resolver.inventories
	if storage.UnsignedInventoryRead(ctx) && RemoteLocation(handle.Location) {
		// A shared listing can own an authenticated client. Retire this
		// private listing after acquisition. Its lease closes the client.
		browser = browser.private()
		defer browser.Close()
	}
	lease, err := browser.acquire(ctx, source, id, handle)
	if err != nil {
		return nil, inventoryRefreshError(ctx, err)
	}
	if lease.handle.ManifestSHA256 != handle.ManifestSHA256 {
		lease.release()
		return nil, storage.ErrInventoryVersionChanged
	}
	metadata := lease.listing.Metadata()
	if id.Type == extid.Filesystem && !storage.IsTreeSchema(metadata.SchemaID) {
		if err := filesystemRefreshRefusal(metadata); err != nil {
			lease.release()
			return nil, err
		}
	}
	inventory, err := lease.listing.inventory()
	if err != nil {
		lease.release()
		return nil, inventoryRefreshError(ctx, err)
	}

	if id.Type == extid.Filesystem && storage.IsTreeSchema(metadata.SchemaID) {
		provenance := swathsource.ProvenanceOf(metadata)
		return &treeInventoryObserver{
			unreadEntriesOnly:   handle.UnreadEntriesOnly,
			inventory:           inventory,
			metadata:            metadata,
			publishedAt:         handle.PublishedAt,
			version:             resolver.version,
			scopePrefix:         handle.ScopePrefix,
			canEstablishAbsence: provenance.CanEstablishAbsence(),
			release:             releasing(lease.release, admitted),
		}, nil
	}

	if id.Type == extid.Filesystem {
		var lister swathsource.Lister = inventory
		var manifestPrefix string
		if handle.ScopePrefix != "" {
			lister, err = newScopedLister(ctx, inventory, scopeKey(metadata))
			if err != nil {
				_ = inventory.Close()
				lease.release()
				return nil, inventoryRefreshError(ctx, err)
			}
			manifestPrefix = source.filesystemScope(metadata).manifestPrefix()
		}
		listed := withUnread(localfs.Inventory{
			Lister:            lister,
			Excluded:          metadata.Coverage.Exclusions,
			UnreadEntriesOnly: handle.UnreadEntriesOnly,
			ListedAt:          handle.PublishedAt,
			OpenRootDevice:    rootDeviceOpener(binding, source.root),
		}, metadata, scopedGaps(inventory, handle.ScopePrefix != ""), handle.UnreadEntriesOnly != nil)
		if handle.ScopePrefix == "" {
			listed.RootAllocatedBytes = manifestRootAllocatedBytes(metadata)
		}

		return &filesystemInventoryObserver{inventory: listed, metadata: metadata, version: resolver.version, release: releasing(lease.release, admitted), scopePrefix: handle.ScopePrefix, manifestPrefix: manifestPrefix}, nil
	}
	return &inventoryObserver{unreadEntriesOnly: handle.UnreadEntriesOnly, inventory: inventory, metadata: metadata, publishedAt: handle.PublishedAt, version: resolver.version, readError: inventoryRefreshError, release: releasing(lease.release, admitted)}, nil
}

// releasing calls each release in turn, the first time it is called
// alone, so that a source closed twice gives back what it holds once. A
// release that panics does not stop the ones after it.
func releasing(releases ...func()) func() {
	return sync.OnceFunc(func() { releaseInTurn(releases) })
}

// releaseInTurn calls each of releases in turn, each after the one before
// it returns or panics.
func releaseInTurn(releases []func()) {
	if len(releases) == 0 {
		return
	}
	defer releaseInTurn(releases[1:])
	releases[0]()
}

// rootDeviceOpener opens the Filesystem's root at root for
// localfs.Inventory.OpenRootDevice, which a refresh from a listing calls
// only when the listing shows no device for the root. It is nil for a
// Filesystem on another machine: a path on this server is not its root, so
// its device stays unknown.
func rootDeviceOpener(binding storage.RefreshBinding, root string) func(context.Context) *uint64 {
	if !binding.OnThisMachine() {
		return nil
	}
	return func(ctx context.Context) *uint64 {
		return openedRootDevice(ctx, root)
	}
}

// recheckManifest reads the manifest of the version the handle records
// again (openRecordedDataset) and refuses one that is not that version: an
// inventory the browser holds open is reused only while the manifest it was
// opened from is still the one there. Callers (inventoryBrowser.recheck and
// swathListing.recheck) enforce inventoryBrowser.refusal before calling
// recheckManifest, so it is only reached for inventories the browser is
// allowed to read.
//
// A remote inventory's manifest is not read again: its pin holds the size
// and stored version of the manifest the handle records, so opening the
// object through the pins (one metadata request) proves it is still that
// one, or fails as reading it would (objfile.ErrObjectChanged).
func recheckManifest(ctx context.Context, handle storage.InventoryHandleRecord, reads DatasetReads) error {
	if RemoteLocation(handle.Location) && len(handle.Snapshot) != 0 {
		return recheckPinnedManifest(ctx, handle)
	}
	current, err := openRecordedDataset(ctx, handle, nil, reads)
	if err != nil {
		return err
	}
	_ = current.Close()
	return nil
}

// filesystemRefreshRefusal is the one rule for which Filesystem inventory
// in use may feed a refresh: a listing that reached
// the end of its scope, which use admitted (acceptRecordedScope), kept to its root's
// filesystem, with each entry's stat read. Unreadable entries do not refuse
// it: the refresh truncates every directory it measures
// (localfs.Inventory.Unreadable). Any other is browsed and summarized only,
// and is refused here as INVALID_REQUEST with the reason, before anything is
// observed:
//
//   - a listing that crossed onto other devices holds what a live walk
//     never enters, and nothing in it tells a mount point from the tree,
//     while one kept to one filesystem entered a directory only on the
//     root's device;
//   - a listing of names alone has no space on disk, device or link count
//     to measure with.
func filesystemRefreshRefusal(metadata reader.Metadata) error {
	if metadata.Coverage == nil {
		return refusedRefreshSource("coverage absent", nil)
	}
	if !stopsAtMounts(metadata) {
		var cause error
		if collectedTier(metadata) != namesTier {
			cause = storage.ErrNotOneFilesystem
		}
		return refusedRefreshSource("the listing was not kept to one filesystem, so mount points in it cannot be told from the tree", cause)
	}
	// The producer chooses the tier. A reader interprets the persisted
	// tier without substituting the one this host would collect.
	switch tier := collectedTier(metadata); tier {
	case "stat", "statx", "links":
		return nil
	default:
		return refusedRefreshSource(fmt.Sprintf("collected.metadata %q: the listing did not read each entry's space on disk, device and links", tier), nil)
	}
}

// namesTier is the metadata tier of a local listing of names alone, which
// nothing can measure: browsing counts its names and the usage report refuses it.
const namesTier = "names"

// linksTier is the metadata tier that opens each local entry for its link
// count and device, as a Windows listing needs (swathlist); an entry whose
// open failed has neither.
const linksTier = "links"

// collectedTier is the metadata tier the manifest says the listing read,
// or "" when it says none.
func collectedTier(metadata reader.Metadata) string {
	if metadata.Collected == nil || metadata.Collected.Metadata == nil {
		return ""
	}
	return *metadata.Collected.Metadata
}

// errRefreshSourceRefused marks an inventory that may only be browsed and
// cannot take or feed a refresh.
var errRefreshSourceRefused = errors.New("attached Swath inventory cannot feed a refresh")

// refusedRefreshSource is the error of a refresh that would read an
// inventory in use that may only be browsed.
func refusedRefreshSource(reason string, cause error) error {
	wrapped := errRefreshSourceRefused
	if cause != nil {
		wrapped = errors.Join(errRefreshSourceRefused, cause)
	}
	return apierr.Wrap(apierr.CodeInvalidRequest, "attached Swath inventory cannot feed a refresh: "+reason+"; it is browsed only", map[string]any{"reasons": []string{reason}}, wrapped)
}

// filesystemInventoryObserver observes registered Filesystem paths from
// the Filesystem's inventory in use, by the live observer's rules over the
// listing (localfs.ObserveInventory). Every result is observed at the
// run's publication time. Close releases the run's lease.
type filesystemInventoryObserver struct {
	inventory      localfs.Inventory
	metadata       reader.Metadata
	version        string
	release        func()
	scopePrefix    string
	manifestPrefix string
}

// ObserveMany returns one result per captured path, in order, from one
// walk of the listing under the addressed path. Limits are not accepted:
// an inventory is read whole.
func (observer *filesystemInventoryObserver) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if ctx == nil || observer == nil || observer.inventory.Lister == nil {
		return nil, errors.New("inventory observer: invalid observer")
	}
	if limits != (observation.Limits{}) {
		return nil, errors.New("inventory observer: limits are not supported")
	}

	requested := paths
	if observer.scopePrefix != observer.manifestPrefix {
		target.Path = importManifestPath(observer.scopePrefix, observer.manifestPrefix, target.Path)
		requested = make([]string, len(paths))
		for i, path := range paths {
			requested[i] = importManifestPath(observer.scopePrefix, observer.manifestPrefix, path)
		}
	}

	// The walk reads every row under the addressed path once, so it bypasses
	// the run's byte cache rather than evicting the pages browsing revisits.
	results, err := localfs.ObserveInventory(objfile.WithCacheMode(ctx, objfile.CacheBypass), observer.inventory, target, requested, observer.version)
	if err != nil {
		return nil, inventoryRefreshError(ctx, err)
	}
	if len(observer.metadata.RefreshedRanges) > 0 {
		for i := range results {
			if !results[i].Meaningful {
				continue
			}
			applyRefreshedRangeWindow(extid.Filesystem, observer.metadata, requested[i], &results[i].Result)
		}
	}
	if observer.scopePrefix != observer.manifestPrefix {
		// The folder of a listing of its own rows has no row, as the root
		// has none: localfs.ObserveInventory left it out of its space on
		// disk.
		for i := range results {
			results[i].Path = paths[i]
		}
	}
	return results, nil
}

// LookForFile looks through the listing of a whole Filesystem
// (storage.FileLooker). Limits are not accepted: an inventory is read whole.
func (observer *filesystemInventoryObserver) LookForFile(ctx context.Context, limits observation.Limits) (storage.FileLook, error) {
	return lookThroughListing(ctx, observer.inventory.Lister, observer.scopePrefix, limits)
}

func lookThroughListing(ctx context.Context, lister swathsource.Lister, scope string, limits observation.Limits) (storage.FileLook, error) {
	if lister == nil || scope != "" || limits != (observation.Limits{}) {
		return storage.FileLook{}, errors.New("inventory observer: only the listing of a whole Filesystem is looked through, without limits")
	}
	found, err := localfs.ListsUsersFile(objfile.WithCacheMode(ctx, objfile.CacheBypass), lister)
	if err != nil {
		return storage.FileLook{}, inventoryRefreshError(ctx, err)
	}
	return storage.FileLook{Found: found}, nil
}

var _ storage.FileLooker = (*filesystemInventoryObserver)(nil)

func relativeInventoryPath(folder, path string) string {
	if path == folder {
		return ""
	}
	return strings.TrimPrefix(path, folder+"/")
}

var (
	_ storage.PathWindowObserver = (*filesystemInventoryObserver)(nil)
	_ storage.PathWindowObserver = (*inventoryObserver)(nil)
)

// PathWindow reports the honest observation window [From, At] for path when
// the listing carries surviving RefreshedRanges; false for a base-only listing
// so callers keep the inventory's recorded listing window.
func (observer *filesystemInventoryObserver) PathWindow(path string, kind observation.Kind, baseStart, baseEnd *time.Time) (storage.ObservationWindow, bool) {
	if observer == nil {
		return storage.ObservationWindow{}, false
	}
	manifestPath := path
	if observer.scopePrefix != observer.manifestPrefix {
		manifestPath = importManifestPath(observer.scopePrefix, observer.manifestPrefix, path)
	}
	return pathRangeWindow(extid.Filesystem, observer.metadata, manifestPath, kind, baseStart, baseEnd)
}

// Close closes the lister and releases the run's lease, even when closing
// panics; it is idempotent.
func (observer *filesystemInventoryObserver) Close() error {
	if observer == nil || observer.inventory.Lister == nil {
		return nil
	}
	if observer.release != nil {
		defer observer.release()
	}
	return observer.inventory.Lister.Close()
}

// ObserveMany returns one result per captured path, in order, from one
// Summarize call. Limits are not accepted: an inventory is read whole.
func (observer *inventoryObserver) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	if ctx == nil || observer == nil || observer.inventory == nil || observer.readError == nil {
		return nil, errors.New("inventory observer: invalid observer")
	}
	if limits != (observation.Limits{}) {
		return nil, errors.New("inventory observer: limits are not supported")
	}
	if len(paths) == 0 || paths[0] != target.Path {
		return nil, errors.New("inventory observer: captured targets must begin with the addressed prefix")
	}

	// The summary reads every selected row once, so it bypasses an attached
	// run's byte cache rather than evicting the pages browsing revisits.
	summaries, err := observer.summarize(objfile.WithCacheMode(ctx, objfile.CacheBypass), paths)
	if err != nil {
		return nil, observer.readError(ctx, err)
	}
	if len(summaries) != len(paths) {
		return nil, errors.New("inventory observer: summaries do not match the requested paths")
	}

	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		result, meaningful, err := inventoryResult(path, summaries[index], observer.publishedAt, observer.version)
		if result.Coverage == observation.CoverageTruncated {
			result.UnreadEntriesOnly = observer.unreadEntriesOnly
		}
		if err != nil {
			return nil, observer.readError(ctx, err)
		}
		if meaningful {
			applyRefreshedRangeWindow(extid.Bucket, observer.metadata, path, &result)
		}
		results[index] = observation.TargetResult{Path: path, Meaningful: meaningful, Result: result}
	}
	return results, nil
}

// PathWindow reports the honest observation window [From, At] for path when
// the listing carries surviving RefreshedRanges; false for a base-only listing
// so callers keep the inventory's recorded listing window.
func (observer *inventoryObserver) PathWindow(path string, kind observation.Kind, baseStart, baseEnd *time.Time) (storage.ObservationWindow, bool) {
	if observer == nil {
		return storage.ObservationWindow{}, false
	}
	return pathRangeWindow(extid.Bucket, observer.metadata, path, kind, baseStart, baseEnd)
}

// applyRefreshedRangeWindow overrides result's StartedAt and ObservedAt from
// metadata's surviving RefreshedRanges when an honest range window applies.
func applyRefreshedRangeWindow(kind extid.Type, metadata reader.Metadata, path string, result *observation.Result) {
	if len(metadata.RefreshedRanges) == 0 {
		return
	}
	from, at, ok := observationRangeWindow(kind, metadata, nil, nil, path, result.Kind)
	if !ok {
		return
	}
	if from != nil {
		result.StartedAt = *from
	} else {
		result.StartedAt = time.Time{}
	}
	result.ObservedAt = at
}

// pathRangeWindow reports the honest observation window [From, At] for path
// when metadata carries surviving RefreshedRanges; false for a base-only
// listing so callers keep the inventory's recorded listing window.
func pathRangeWindow(kind extid.Type, metadata reader.Metadata, path string, obsKind observation.Kind, baseStart, baseEnd *time.Time) (storage.ObservationWindow, bool) {
	if len(metadata.RefreshedRanges) == 0 {
		return storage.ObservationWindow{}, false
	}
	from, at, ok := observationRangeWindow(kind, metadata, baseStart, baseEnd, path, obsKind)
	if !ok {
		return storage.ObservationWindow{}, false
	}
	return storage.ObservationWindow{From: from, At: at}, true
}

// summarize asks the run for every path's summary, after the key check when
// the observer makes one. A path ending in "/", and "", is the subtree of
// that key prefix, the object at exactly the key included; any other path
// is its exact key.
func (observer *inventoryObserver) summarize(ctx context.Context, paths []string) ([]listing.TargetSummary, error) {
	if observer.checkKeys {
		ignore := func(listing.WalkBatch) error { return nil }
		if _, err := observer.inventory.Walk(ctx, listing.WalkRequest{}, ignore); err != nil {
			return nil, err
		}
	}

	targets := make([]listing.Target, len(paths))
	for index, path := range paths {
		targets[index] = listing.Target{Key: []byte(path), Subtree: storagepath.IsKeyPrefix(path)}
	}
	summaries, _, err := observer.inventory.Summarize(ctx, targets, listing.SummaryOptions{})
	return summaries, err
}

// Close closes the lister and releases the run's lease, even when closing
// panics; it is idempotent.
func (observer *inventoryObserver) Close() error {
	if observer == nil || observer.inventory == nil {
		return nil
	}
	if observer.release != nil {
		defer observer.release()
	}
	return observer.inventory.Close()
}

// inventoryResult maps one path's summary to the result the live Bucket
// observer produces for the same objects: "" is always a prefix; a path
// ending in "/" is absent when it holds no object, an object when only its
// exact key exists, object_and_prefix when the exact key has descendants,
// and otherwise a prefix; any other path is an object or absent. A path
// whose own state the run leaves unknown is not meaningful, and a summary
// that is not complete is truncated. A prefix sums the sizes that are known
// and counts the objects that have none; the exact object without a size,
// or sizes whose sum overflows, refuse the run.
func inventoryResult(path string, summary listing.TargetSummary, observedAt time.Time, version string) (observation.Result, bool, error) {
	if path != "" && summary.State == listing.LookupUnknown {
		return observation.Result{}, false, nil
	}
	exact := summary.Self
	if summary.BytesOverflow || exact != nil && exact.Size == nil {
		return observation.Result{}, false, refuseInventory("an object has no size, or the sizes overflow")
	}

	kind := observation.BucketKind(path, summary.Entries, exact != nil)
	result := observation.Result{
		Kind:            kind,
		Coverage:        observation.CoverageFull,
		Consistency:     observation.ConsistencyBestEffort,
		StartedAt:       observedAt,
		ObservedAt:      observedAt,
		Producer:        "varve",
		ProducerVersion: version,
	}
	if !summary.Complete {
		result.Coverage = observation.CoverageTruncated
	}
	if kind == observation.KindObject || kind == observation.KindObjectAndPrefix {
		result.Exact = &observation.Exact{Bytes: *exact.Size, ModifiedAt: exact.LastModified}
	}
	if kind == observation.KindPrefix || kind == observation.KindObjectAndPrefix {
		result.Stats = &observation.Stats{Count: summary.Entries, ModifiedAt: summary.Newest, UnsizedFiles: summary.SizeMissing}
		if summary.KnownBytes != nil {
			result.Stats.Bytes = *summary.KnownBytes
		}
	}
	return result, true, nil
}

// inventoryRefreshError maps an inventory refresh failure: cancellation passes
// through, as does a storage.ClientBucketError. An attached inventory the
// reader refuses, on reopening or reading,
// is INVALID_REQUEST with the cause and the recovery, one using a feature the
// reader does not read is UNAVAILABLE naming the feature, one whose key
// indexes need more memory than a read keeps (indexLimit) is UNAVAILABLE
// marked storage.ErrIndexLimit, and any other source or pin failure is a
// sanitized UNAVAILABLE.
func inventoryRefreshError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if inside, ok := errors.AsType[*storage.ClientBucketError](err); ok {
		return inside
	}
	if invalidInventory(err) {
		return refusedInventoryHandle(err)
	}
	if unsupported, ok := unsupportedFeature(err); ok {
		return unsupportedInventoryHandle(unsupported)
	}
	if indexLimit(err) {
		return apierr.Wrap(apierr.CodeUnavailable, "the key indexes of the attached Swath inventory need more memory than a read keeps", nil, storage.ErrIndexLimit)
	}
	return apierr.New(apierr.CodeUnavailable, "attached Swath inventory is unavailable", nil)
}

var (
	_ observation.MultiSource                  = (*inventoryObserver)(nil)
	_ observation.MultiSource                  = (*filesystemInventoryObserver)(nil)
	_ storage.InventoryRefreshObserverResolver = (*inventoryResolver)(nil)
)
