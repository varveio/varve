// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sync"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// errInventoryDeleted wraps invalidBucketChildrenCursor when a local inventory
// was deleted while being opened, so client patch refreshes decline it cleanly.
type errInventoryDeleted struct{ err error }

func (e errInventoryDeleted) Error() string { return e.err.Error() }
func (e errInventoryDeleted) Unwrap() error { return e.err }

var errBrowserClosed = errors.New("inventory browser is closed")

// errOpeningStopped is an opening that panicked, to the callers that joined it.
var errOpeningStopped = errors.New("the opening of the inventory stopped")

// inventoryBrowser serves Bucket contents and inventory refreshes from attached
// Swath inventories. It keeps at most one admitted inventory current per
// Bucket, keyed by the handle's location, manifest hash, and sealed snapshot,
// and replaces it when the handle changes. Callers hold a lease while they
// read: replacement, eviction, and Close retire an entry, and the last lease
// release closes it, so a reader finishes on the run it acquired. At most
// maxOpenInventories entries stay open: past it the least recently leased
// one that no lease holds is retired. It copies no listing rows; each read
// uses the inventory's parts. Remote inventories' validated bytes stay in
// one byte cache the browser shares among its storages, which outlives the
// opened entries, so a reopen of the same run reads warm. Callers that ask
// at once for one inventory that is not open wait for one opening of it
// (inventoryOpening). Close prevents new admissions and ends the openings.
type inventoryBrowser struct {
	handles storage.InventoryRepository

	// logger, if set, receives one record per inventory-backed contents page;
	// nil is silent.
	logger *slog.Logger

	// limits give the reads of the inventories the browser opens
	// (settings.recordedReads), and whether it refuses an inventory kept
	// in an object store (refusal); nil is the default.
	limits *settings

	mu        sync.Mutex
	open      map[string]*inventoryEntry
	openings  map[string]*inventoryOpening
	cache     *objfile.ByteCache
	instances uint64
	leases    uint64
	closed    bool
}

// inventoryCacheBytes bounds the byte cache of remote inventory reads that
// every storage shares, the size varveio/swath#483 measured for one. A
// revisited contents page then reads nothing from the store, and a reopened
// run only what proves each part's pinned version; cold reads are
// unchanged.
const inventoryCacheBytes = 64 << 20

// maxOpenInventories is the most inventories the browser keeps open with no
// lease on them. Each holds what its reader keeps of the dataset (its
// footers, and the key indexes, page locations and page index bytes its
// limits bound), so a server that reads many storages holds that many at
// most, and more only while reads lease them.
const maxOpenInventories = 4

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
// reaches zero; cancel, set while it is being opened, then ends that. The root
// device has its own gate so a scan holds no browser lock.
type inventoryEntry struct {
	openInventory
	refs    int
	cancel  context.CancelFunc
	used    uint64
	retired bool
	cache   *objfile.ByteCache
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

func newInventoryBrowser(handles storage.InventoryRepository) *inventoryBrowser {
	if handles == nil {
		return nil
	}
	return &inventoryBrowser{handles: handles, open: make(map[string]*inventoryEntry), openings: make(map[string]*inventoryOpening)}
}

// private is a browser of its own over browser's handles, which shares no
// open inventory with it, for a read that must not share a listing's
// client, and reads as browser does: with its limits, refusing what it
// refuses, and logging where it logs.
func (browser *inventoryBrowser) private() *inventoryBrowser {
	private := newInventoryBrowser(browser.handles)
	if private != nil {
		private.limits, private.logger = browser.limits, browser.logger
	}
	return private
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
// retired. An inventory the browser does not read is refused before
// anything of it is read (refusal). Open failures return their cause; see
// reopenSwathListing. An inventory already open is leased only after its
// manifest is found again at the handle's location (swathListing.recheck),
// once in each client request (storage.CheckInventoryOnce), so a request
// refuses a listing whose manifest was gone or replaced before it as a
// reopen would, and one begun before can finish on the version it is
// reading. A remote part replaced under an unchanged manifest is
// refused by a read that fetches it; a read answered from what the entry
// already holds of the pinned version answers.
//
// A request reads the handle once and reads the version it names
// throughout. When that version's manifest is gone (errManifestMissing),
// the record may have moved the inventory to a later version and the old
// manifest been removed since the request read it: the handle is read
// again, once, and the inventory leased at the version it names now. The
// lease's handle is the one it was acquired for.
func (browser *inventoryBrowser) acquire(ctx context.Context, source inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord) (*inventoryLease, error) {
	lease, err := browser.acquireWith(ctx, source, id, handle, browser.reopen)
	if errors.Is(err, errManifestMissing) {
		current, attached, readErr := browser.handle(ctx, id)
		if readErr != nil || !attached || !laterVersion(handle, current) {
			return nil, err
		}
		handle = current
		lease, err = browser.acquireWith(ctx, source, id, handle, browser.reopen)
	}
	if err != nil {
		return nil, err
	}
	lease.handle = handle
	return lease, nil
}

// reopen opens the inventory handle names again, as reopenSwathListing
// does, read as the browser's limits say. acquireWith enforces refusal
// (including LocalOnly) before calling reopen, and recordedReads already
// carries limits.localOnly.
func (browser *inventoryBrowser) reopen(ctx context.Context, handle storage.InventoryHandleRecord, source inventorySource, cache *objfile.ByteCache) (*swathListing, error) {
	return reopenSwathListing(ctx, handle, source, cache, browser.limits.recordedReads())
}

// recordedReads are the browser's limits' reads of a recorded dataset
// opened again (settings.recordedReads). A nil browser has no limits.
func (browser *inventoryBrowser) recordedReads() DatasetReads {
	if browser == nil {
		return (*settings)(nil).recordedReads()
	}
	return browser.limits.recordedReads()
}

// refusal is why the browser reads nothing of the inventory handle names,
// the one id has in use, or nil: a browser that reads only local
// inventories (localOnly) refuses one kept in an object store with
// READ_ONLY, since each read of it can bill the account that hosts it.
// Options.CheckRemote can refuse one too.
// Every acquisition and recheck asks it before the store is asked
// anything (acquireWith, recheck), a retry at a later version included.
func (browser *inventoryBrowser) refusal(ctx context.Context, id extid.StorageID, handle storage.InventoryHandleRecord) error {
	if !browser.localOnly() || !RemoteLocation(handle.Location) {
		return browser.recordedReads().check(ctx, handle.Location)
	}

	return remoteInventoryRefusal(id, handle.InventoryID)
}

// localOnly reports whether the browser reads only local inventories
// (Options.LocalOnly).
func (browser *inventoryBrowser) localOnly() bool {
	return browser != nil && browser.limits != nil && browser.limits.localOnly
}

// laterVersion reports whether current names the same inventory at the
// same place as read, at another version.
func laterVersion(read, current storage.InventoryHandleRecord) bool {
	sameInventory := read.InventoryID != nil && current.InventoryID != nil && *read.InventoryID == *current.InventoryID
	return sameInventory && read.Location == current.Location && read.ManifestSHA256 != current.ManifestSHA256
}

func (browser *inventoryBrowser) acquireWith(ctx context.Context, source inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, reopen func(context.Context, storage.InventoryHandleRecord, inventorySource, *objfile.ByteCache) (*swathListing, error)) (*inventoryLease, error) {
	if err := browser.refusal(ctx, id, handle); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := id.String()
	browser.mu.Lock()
	if browser.closed {
		browser.mu.Unlock()
		return nil, errBrowserClosed
	}
	current := browser.open[key]
	if current != nil && current.matches(handle) {
		lease := browser.leaseLocked(current)
		browser.mu.Unlock()
		return lease.rechecked(ctx, handle)
	}
	if opening := browser.openings[key]; opening != nil && opening.entry.refs > 0 && opening.source == source && reflect.DeepEqual(opening.handle, handle) {
		lease := browser.leaseLocked(opening.entry)
		browser.mu.Unlock()
		lease, err := opening.wait(ctx, lease)
		if err != nil {
			return nil, browser.admissionError(ctx, handle, err)
		}
		// The opening can have read the manifest before this call began.
		return lease.rechecked(ctx, handle)
	}
	var replaced *swathListing
	if current != nil {
		replaced = browser.retireLocked(key, current)
	}
	cache, err := browser.cacheLocked()
	if err != nil {
		browser.mu.Unlock()
		return nil, errors.Join(err, replaced.Close())
	}
	openCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	opening := &inventoryOpening{source: source, handle: handle, done: make(chan struct{}), entry: &inventoryEntry{
		cache: cache, cancel: cancel,
		openInventory: openInventory{
			location:       handle.Location,
			manifestSHA256: handle.ManifestSHA256,
			snapshot:       string(handle.Snapshot),
			scopePrefix:    handle.ScopePrefix,
		},
	}}
	browser.openings[key] = opening
	lease := browser.leaseLocked(opening.entry)
	browser.mu.Unlock()
	// The inventory replaced is closed as the new one is read, not held
	// until the store answers, nor in the read's way.
	if replaced != nil {
		go func() { _ = replaced.Close() }()
	}

	stop := context.AfterFunc(ctx, lease.release)
	func() {
		listing, err := (*swathListing)(nil), errOpeningStopped
		defer func() { browser.finish(key, opening, listing, err) }()
		listing, err = reopen(openCtx, handle, source, cache)
	}()
	stop()
	lease, err = opening.wait(ctx, lease)
	if err != nil {
		return nil, browser.admissionError(ctx, handle, err)
	}
	storage.InventoryChecked(ctx, handle)
	return lease, nil
}

// inventoryOpening is one opening of an inventory. The first caller reads
// it, on a context that ends when every caller has left or the browser
// closes; those that ask for the same handle meanwhile lease entry and wait.
// It is the storage's while browser.openings holds it: another opening or
// forget takes its place, and then it does not become the storage's open
// inventory.
type inventoryOpening struct {
	source inventorySource
	handle storage.InventoryHandleRecord
	entry  *inventoryEntry
	done   chan struct{} // closed once err, or entry's listing, is set
	err    error
}

// wait returns lease, taken on the opening's entry, once the opening is
// over, or releases it and returns why there is none.
func (opening *inventoryOpening) wait(ctx context.Context, lease *inventoryLease) (*inventoryLease, error) {
	select {
	case <-opening.done:
	case <-ctx.Done():
	}
	err := ctx.Err()
	if err == nil {
		err = opening.err
	}
	if err != nil {
		lease.release()
		return nil, err
	}
	lease.openInventory = opening.entry.openInventory
	return lease, nil
}

// finish ends opening with listing or err. The listing is closed when no
// caller is left or the browser is closed.
func (browser *inventoryBrowser) finish(key string, opening *inventoryOpening, listing *swathListing, err error) {
	entry := opening.entry
	var unused []*swathListing

	browser.mu.Lock()
	entry.cancel()
	entry.cancel = nil
	current := browser.openings[key] == opening
	if current {
		delete(browser.openings, key)
	}
	if browser.closed {
		err = errBrowserClosed
	}
	if err != nil || entry.refs == 0 {
		unused = append(unused, listing)
	} else {
		browser.instances++
		entry.listing, entry.instance, entry.retired = listing, browser.instances, !current
		if current {
			if replaced := browser.open[key]; replaced != nil {
				unused = append(unused, browser.retireLocked(key, replaced))
			}
			browser.open[key] = entry
			unused = append(unused, browser.trimLocked()...)
		}
	}
	browser.mu.Unlock()

	closeAll(unused)
	opening.err = err
	close(opening.done)
}

// trimLocked retires, least recently leased first, the open inventories no
// lease holds while more than maxOpenInventories are open, and returns them
// for the caller to close after unlocking; the caller holds the mutex.
func (browser *inventoryBrowser) trimLocked() []*swathListing {
	var idle []*swathListing
	for len(browser.open) > maxOpenInventories {
		var oldest string
		for key, entry := range browser.open {
			if entry.refs == 0 && (oldest == "" || entry.used < browser.open[oldest].used) {
				oldest = key
			}
		}
		if oldest == "" {
			break
		}
		idle = append(idle, browser.retireLocked(oldest, browser.open[oldest]))
	}
	return idle
}

func closeAll(listings []*swathListing) {
	for _, listing := range listings {
		_ = listing.Close()
	}
}

// admissionError recognizes a missing local listing retired while it was
// being opened. Retention commits the row deletion before unlinking files,
// so an inventory still in the record keeps the original read error.
func (browser *inventoryBrowser) admissionError(ctx context.Context, handle storage.InventoryHandleRecord, err error) error {
	if err == nil || handle.InventoryID == nil || RemoteLocation(handle.Location) {
		return err
	}
	if !errors.Is(err, errDatasetMissing) && seekparquet.RefusalCodeOf(err) != seekparquet.CodeMissingPart {
		return err
	}

	if _, lookupErr := browser.handles.GetInventoryRecord(ctx, *handle.InventoryID); errors.Is(lookupErr, storage.ErrInventoryNotFound) {
		return errInventoryDeleted{err: invalidBucketChildrenCursor()}
	}
	return err
}

func (entry *inventoryEntry) matches(handle storage.InventoryHandleRecord) bool {
	return entry.location == handle.Location &&
		entry.manifestSHA256 == handle.ManifestSHA256 &&
		entry.snapshot == string(handle.Snapshot) &&
		entry.scopePrefix == handle.ScopePrefix
}

// cacheLocked returns the byte cache every storage shares, creating it at
// the first open; the caller holds the mutex. It is kept across reopens:
// its keys include each file's location and pinned version, so a reopened
// run reuses what it holds, a replaced file misses, and two storages never
// read each other's bytes.
func (browser *inventoryBrowser) cacheLocked() (*objfile.ByteCache, error) {
	if browser.cache != nil {
		return browser.cache, nil
	}
	cache, err := objfile.NewByteCache(inventoryCacheBytes)
	if err != nil {
		return nil, err
	}
	browser.cache = cache
	return cache, nil
}

// leaseLocked takes one lease on entry; the caller holds the mutex.
func (browser *inventoryBrowser) leaseLocked(entry *inventoryEntry) *inventoryLease {
	browser.leases++
	entry.used = browser.leases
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

// release returns the lease; the last release of a retired entry closes it,
// and that of one still being opened ends its opening.
func (lease *inventoryLease) release() {
	if lease == nil {
		return
	}
	lease.once.Do(func() {
		browser := lease.browser
		browser.mu.Lock()
		lease.entry.refs--
		closeNow := lease.entry.retired && lease.entry.refs == 0
		if lease.entry.refs == 0 && lease.entry.cancel != nil {
			lease.entry.cancel()
		}
		idle := browser.trimLocked()
		browser.mu.Unlock()

		if closeNow {
			_ = lease.entry.listing.Close()
		}
		closeAll(idle)
	})
}

// rechecked returns the lease once the manifest at handle's location is
// still the one it records, or releases it and returns why not. The entry
// stays current, so a read after the listing is back is served from it.
func (lease *inventoryLease) rechecked(ctx context.Context, handle storage.InventoryHandleRecord) (*inventoryLease, error) {
	if err := storage.CheckInventoryOnce(ctx, handle, func() error {
		return lease.listing.recheck(ctx, handle, lease.browser.recordedReads())
	}); err != nil {
		lease.release()
		return nil, err
	}
	return lease, nil
}

// recheck proves the manifest at handle's location is still the one
// listing, opened for handle, records. A managed or received listing's is
// Varve's own and never written again, so it only has to be there
// (findRecordedVersion). Another's owner can replace it, so it is checked as
// recheckManifest does: a remote one through listing's own source, its pins
// and its store's client, with one metadata request. Callers enforce
// inventoryBrowser.refusal first.
func (listing *swathListing) recheck(ctx context.Context, handle storage.InventoryHandleRecord, reads DatasetReads) error {
	if handle.Managed || handle.Received {
		return findRecordedVersion(ctx, handle, listing.Metadata(), reads)
	}
	if listing.objects == nil {
		return recheckManifest(ctx, handle, reads)
	}
	manifest, err := listing.objects.Open(ctx, seekparquet.ManifestName)
	if err != nil {
		return missingDataset(err)
	}
	return manifest.Close()
}

// recheck proves the manifest of the inventory handle names, the one id
// has in use, is still the one it records: through the open inventory
// when the browser holds it (swathListing.recheck), else as
// recheckManifest does. An inventory the browser does not read (refusal) is
// refused first.
func (browser *inventoryBrowser) recheck(ctx context.Context, id extid.StorageID, handle storage.InventoryHandleRecord) error {
	if err := browser.refusal(ctx, id, handle); err != nil {
		return err
	}
	var lease *inventoryLease
	if browser != nil {
		browser.mu.Lock()
		if current := browser.open[id.String()]; current != nil && current.matches(handle) {
			lease = browser.leaseLocked(current)
		}
		browser.mu.Unlock()
	}
	defer lease.release()
	return storage.CheckInventoryOnce(ctx, handle, func() error {
		reads := browser.recordedReads()
		if lease == nil {
			return recheckManifest(ctx, handle, reads)
		}
		return lease.listing.recheck(ctx, handle, reads)
	})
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

// forget retires the Bucket's open inventory, if any, once its handle is
// gone, and keeps one being opened from taking its place.
func (browser *inventoryBrowser) forget(id extid.StorageID) {
	if browser == nil {
		return
	}
	key := id.String()
	browser.mu.Lock()
	var retired *swathListing
	delete(browser.openings, key)
	if current, ok := browser.open[key]; ok {
		retired = browser.retireLocked(key, current)
	}
	browser.mu.Unlock()

	if retired != nil {
		_ = retired.Close()
	}
}

// Close retires every open inventory, closing those no lease holds, and ends
// each storage's opening; acquisitions still opening, and later ones, fail.
func (browser *inventoryBrowser) Close() error {
	if browser == nil {
		return nil
	}
	browser.mu.Lock()
	browser.closed = true
	for _, opening := range browser.openings {
		opening.entry.cancel()
	}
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
