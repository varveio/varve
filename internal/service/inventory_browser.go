// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

var errBrowserClosed = errors.New("inventory browser is closed")

// inventoryHandleReader reads a Bucket's attached inventory handle, if any.
type inventoryHandleReader interface {
	GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error)
}

// inventoryBrowser serves Bucket contents and inventory refreshes from attached
// Swath inventories. It keeps at most one admitted inventory current per
// Bucket, keyed by the handle's location, manifest hash, and sealed snapshot,
// and replaces it when the handle changes. Callers hold a lease while they
// read: replacement, eviction, and Close retire an entry, and the last lease
// release closes it, so a reader finishes on the run it acquired. It copies no
// listing rows; each read uses the inventory's parts. A remote inventory's
// validated bytes stay in its Bucket's byte cache, which outlives the opened
// entry, so a reopen of the same run reads warm. Close prevents new admissions.
type inventoryBrowser struct {
	handles inventoryHandleReader

	// logger, if set, receives one record per inventory-backed contents page;
	// nil is silent.
	logger *slog.Logger

	// localOnly, set before the browser serves, refuses an inventory kept
	// in an object store before anything of it is read (refusal).
	localOnly bool

	mu        sync.Mutex
	open      map[string]*inventoryEntry
	caches    map[string]*objfile.ByteCache
	instances uint64
	closed    bool
}

// inventoryCacheBytes bounds each Bucket's byte cache of remote inventory
// reads, the size varveio/swath#483 measured. A revisited contents page then
// reads nothing from the store, and a reopened run only what proves each
// part's pinned version; cold reads are unchanged.
const inventoryCacheBytes = 64 << 20

// openInventory is one admitted inventory and the handle identity it was
// opened for. The listing owns the opened dataset and its source. instance
// numbers the browser's inventory openings within the process, so log
// records of one open inventory can be correlated without naming it.
type openInventory struct {
	location       string
	manifestSHA256 string
	snapshot       string
	scopePrefix    string
	listing        *swathListing
	instance       uint64
}

// inventoryEntry is one opened inventory and its lease state, guarded by the
// browser's mutex. A retired entry is no longer current and closes when refs
// reaches zero. The root device has its own gate so a scan holds no browser lock.
type inventoryEntry struct {
	openInventory
	refs    int
	retired bool
	cache   *objfile.ByteCache
	groups  inventoryGroupCache
	root    inventoryRootDeviceCache
}

// inventoryRootDeviceCache stores a successful lookup for the inventory ID
// within one admitted manifest. A nil device can be a successful result.
// The gate serializes scans while letting a waiting request honor its context.
type inventoryRootDeviceCache struct {
	init        sync.Once
	gate        chan struct{}
	inventoryID string
	device      *uint64
	cached      bool
}

func (cache *inventoryRootDeviceCache) get(ctx context.Context, inventoryID *extid.Payload, inventory swathsource.Lister) (*uint64, error) {
	cache.init.Do(func() { cache.gate = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case cache.gate <- struct{}{}:
	}
	defer func() { <-cache.gate }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var id string
	if inventoryID != nil {
		id = extid.NewInventoryID(*inventoryID).String()
	}
	if cache.cached && cache.inventoryID == id {
		return cache.device, nil
	}

	device, err := localfs.InventoryRootDevice(ctx, inventory)
	if err == nil {
		cache.inventoryID = id
		cache.device = device
		cache.cached = true
	}
	return device, err
}

// inventoryLease keeps one opened inventory open until release. Release is
// idempotent and must not be called with the browser's mutex held. handle
// is the handle it was acquired for, which names the version it holds.
type inventoryLease struct {
	openInventory
	handle  storage.InventoryHandleRecord
	browser *inventoryBrowser
	entry   *inventoryEntry
	once    sync.Once
}

func newInventoryBrowser(handles inventoryHandleReader) *inventoryBrowser {
	if handles == nil {
		return nil
	}
	return &inventoryBrowser{handles: handles, open: make(map[string]*inventoryEntry)}
}

// setLogger sets the logger of inventory-backed contents pages before the
// browser serves; a nil browser logs nothing.
func (browser *inventoryBrowser) setLogger(logger *slog.Logger) {
	if browser != nil {
		browser.logger = logger
	}
}

// handle reads the Bucket's inventory handle; a nil browser has none.
func (browser *inventoryBrowser) handle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	if browser == nil {
		return storage.InventoryHandleRecord{}, false, nil
	}
	return browser.handles.GetInventoryHandle(ctx, id)
}

// acquire leases the open inventory for handle, reopening it when the Bucket
// has none current or its handle identity changed; a replaced entry is
// retired. Open failures return their cause; see reopenSwathListing. An
// inventory already open is leased only after its manifest is proven again
// at the handle's location (recheckManifest), so each read refuses a listing
// whose manifest is gone or replaced as a reopen would. A remote part
// replaced under an unchanged manifest is refused by a read that fetches it;
// a read answered from what the entry already holds of the pinned version
// answers.
//
// A request reads the handle once and reads the version it names
// throughout. When that version's manifest is gone (errManifestMissing),
// the record may have moved the inventory to a later version and the old
// manifest been removed since the request read it: the handle is read
// again, once, and the inventory leased at the version it names now. The
// lease's handle is the one it was acquired for.
func (browser *inventoryBrowser) acquire(ctx context.Context, source inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord) (*inventoryLease, error) {
	if err := browser.refusal(id, handle); err != nil {
		return nil, err
	}
	lease, err := browser.acquireWith(ctx, source, id, handle, reopenSwathListing)
	if errors.Is(err, errManifestMissing) {
		current, attached, readErr := browser.handle(ctx, id)
		if readErr != nil || !attached || !laterVersion(handle, current) {
			return nil, err
		}
		handle = current
		lease, err = browser.acquireWith(ctx, source, id, handle, reopenSwathListing)
	}
	if err != nil {
		return nil, err
	}
	lease.handle = handle
	return lease, nil
}

// refusal is why the browser does not read the inventory handle names, the
// one storage id has in use, or nil: a browser that reads only local
// inventories refuses, with READ_ONLY, one kept in an object store, since
// reading it bills the account that hosts it.
func (browser *inventoryBrowser) refusal(id extid.StorageID, handle storage.InventoryHandleRecord) error {
	if browser == nil || !browser.localOnly || !remoteLocation(handle.Location) {
		return nil
	}

	details := map[string]any{"reason": server.ReadOnlyRemoteInventory, "storage_id": id.String()}
	if handle.InventoryID != nil {
		details["inventory_id"] = extid.NewInventoryID(*handle.InventoryID).String()
	}
	return apierr.New(apierr.CodeReadOnly, "This Varve server is read-only and reads no inventory kept in an object store.", details)
}

// laterVersion reports whether current names the same inventory at the
// same place as read, at another version.
func laterVersion(read, current storage.InventoryHandleRecord) bool {
	sameInventory := read.InventoryID != nil && current.InventoryID != nil && *read.InventoryID == *current.InventoryID
	return sameInventory && read.Location == current.Location && read.ManifestSHA256 != current.ManifestSHA256
}

func (browser *inventoryBrowser) acquireWith(ctx context.Context, source inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, reopen func(context.Context, storage.InventoryHandleRecord, inventorySource, *objfile.ByteCache) (*swathListing, error)) (*inventoryLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := id.String()
	browser.mu.Lock()
	if browser.closed {
		browser.mu.Unlock()
		return nil, errBrowserClosed
	}
	if current := browser.open[key]; current != nil {
		if current.matches(handle) {
			lease := browser.leaseLocked(current)
			browser.mu.Unlock()
			return lease.rechecked(ctx, handle)
		}
		retired := browser.retireLocked(key, current)
		defer retired.Close()
	}
	cache, err := browser.cacheLocked(key)
	browser.mu.Unlock()
	if err != nil {
		return nil, err
	}

	// Reopening can read the remote manifest and parts. Recheck the current
	// entry under the lock before publishing the result.
	listing, err := reopen(ctx, handle, source, cache)
	err = browser.admissionError(ctx, handle, err)
	browser.mu.Lock()
	if browser.closed {
		browser.mu.Unlock()
		_ = listing.Close()
		return nil, errBrowserClosed
	}
	if err != nil {
		browser.mu.Unlock()
		return nil, err
	}
	if current := browser.open[key]; current != nil {
		if current.matches(handle) {
			lease := browser.leaseLocked(current)
			browser.mu.Unlock()
			_ = listing.Close()
			return lease, nil
		}
		retired := browser.retireLocked(key, current)
		defer retired.Close()
	}

	browser.instances++
	entry := &inventoryEntry{cache: cache, openInventory: openInventory{
		location:       handle.Location,
		manifestSHA256: handle.ManifestSHA256,
		snapshot:       string(handle.Snapshot),
		scopePrefix:    handle.ScopePrefix,
		listing:        listing,
		instance:       browser.instances,
	}}
	browser.open[key] = entry
	lease := browser.leaseLocked(entry)
	browser.mu.Unlock()
	return lease, nil
}

// admissionError recognizes a missing local listing retired while it was
// being opened. Retention commits the row deletion before unlinking files,
// so an inventory still in the record keeps the original read error.
func (browser *inventoryBrowser) admissionError(ctx context.Context, handle storage.InventoryHandleRecord, err error) error {
	if err == nil || handle.InventoryID == nil || remoteLocation(handle.Location) {
		return err
	}
	if !errors.Is(err, errDatasetMissing) && seekparquet.RefusalCodeOf(err) != seekparquet.CodeMissingPart {
		return err
	}

	if reader, ok := browser.handles.(inventoryRecordReader); ok {
		if _, lookupErr := reader.GetInventoryRecord(ctx, *handle.InventoryID); errors.Is(lookupErr, storage.ErrInventoryNotFound) {
			return invalidBucketChildrenCursor()
		}
	}
	return err
}

func (entry *inventoryEntry) matches(handle storage.InventoryHandleRecord) bool {
	return entry.location == handle.Location &&
		entry.manifestSHA256 == handle.ManifestSHA256 &&
		entry.snapshot == string(handle.Snapshot) &&
		entry.scopePrefix == handle.ScopePrefix
}

// cacheLocked returns the Bucket's byte cache, creating it at its first
// open; the caller holds the mutex. It is kept across reopens: its keys
// include each file's pinned version, so a reopened run reuses what it holds
// and a replaced file misses.
func (browser *inventoryBrowser) cacheLocked(key string) (*objfile.ByteCache, error) {
	if cache, ok := browser.caches[key]; ok {
		return cache, nil
	}
	cache, err := objfile.NewByteCache(inventoryCacheBytes)
	if err != nil {
		return nil, err
	}
	if browser.caches == nil {
		browser.caches = make(map[string]*objfile.ByteCache)
	}
	browser.caches[key] = cache
	return cache, nil
}

// leaseLocked takes one lease on entry; the caller holds the mutex.
func (browser *inventoryBrowser) leaseLocked(entry *inventoryEntry) *inventoryLease {
	entry.refs++
	return &inventoryLease{openInventory: entry.openInventory, browser: browser, entry: entry}
}

// retireLocked removes entry from the current set and returns its listing when
// no lease holds it, for the caller to close after unlocking; the caller holds
// the mutex.
func (browser *inventoryBrowser) retireLocked(key string, entry *inventoryEntry) *swathListing {
	delete(browser.open, key)
	entry.retired = true
	if entry.refs > 0 {
		return nil
	}
	return entry.listing
}

// release returns the lease; the last release of a retired entry closes it.
func (lease *inventoryLease) release() {
	if lease == nil {
		return
	}
	lease.once.Do(func() {
		browser := lease.browser
		browser.mu.Lock()
		lease.entry.refs--
		closeNow := lease.entry.retired && lease.entry.refs == 0
		browser.mu.Unlock()

		if closeNow {
			_ = lease.entry.listing.Close()
		}
	})
}

// rechecked returns the lease once the manifest at handle's location is
// still the one it records, or releases it and returns why not. The entry
// stays current, so a read after the listing is back is served from it.
func (lease *inventoryLease) rechecked(ctx context.Context, handle storage.InventoryHandleRecord) (*inventoryLease, error) {
	if err := recheckManifest(ctx, handle); err != nil {
		lease.release()
		return nil, err
	}
	return lease, nil
}

// evict retires the Bucket's open inventory if it is still listing, so the next
// request re-validates the handle's location.
func (browser *inventoryBrowser) evict(id extid.StorageID, listing *swathListing) {
	key := id.String()
	browser.mu.Lock()
	var retired *swathListing
	if current, ok := browser.open[key]; ok && current.listing == listing {
		retired = browser.retireLocked(key, current)
	}
	browser.mu.Unlock()

	if retired != nil {
		_ = retired.Close()
	}
}

// forget retires the Bucket's open inventory, if any, once its handle is gone.
func (browser *inventoryBrowser) forget(id extid.StorageID) {
	if browser == nil {
		return
	}
	key := id.String()
	browser.mu.Lock()
	var retired *swathListing
	if current, ok := browser.open[key]; ok {
		retired = browser.retireLocked(key, current)
	}
	browser.mu.Unlock()

	if retired != nil {
		_ = retired.Close()
	}
}

// Close retires every open inventory, closing those no lease holds; later
// acquisitions fail.
func (browser *inventoryBrowser) Close() error {
	if browser == nil {
		return nil
	}
	browser.mu.Lock()
	browser.closed = true
	retired := make([]*swathListing, 0, len(browser.open))
	for key, current := range browser.open {
		if listing := browser.retireLocked(key, current); listing != nil {
			retired = append(retired, listing)
		}
	}
	browser.mu.Unlock()

	var err error
	for _, listing := range retired {
		err = errors.Join(err, listing.Close())
	}
	return err
}
