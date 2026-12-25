// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// TestLimits wraps a Reads' unexported settings so external composition tests
// in package listingread_test can adjust per-test bounds without production hooks.
type TestLimits struct {
	s *settings
}

// LimitsForTest returns a TestLimits handle for reads.
func LimitsForTest(reads Reads) TestLimits {
	return TestLimits{s: reads.settings()}
}

// SetAdmission replaces the admission gate on l.
func (l TestLimits) SetAdmission(admit storage.Admission) {
	l.s.admission = admit
}

// LinkedFiles returns the current hard-linked file tracking limit.
func (l TestLimits) LinkedFiles() int {
	return l.s.linkedFiles
}

// SetLinkedFiles sets the hard-linked file tracking limit and returns its prior value.
func (l TestLimits) SetLinkedFiles(n int) int {
	prev := l.s.linkedFiles
	l.s.linkedFiles = n
	return prev
}

// SummaryRows returns the current path summary row limit.
func (l TestLimits) SummaryRows() int64 {
	return l.s.summaryRows
}

// SetSummaryRows sets the path summary row limit and returns its prior value.
func (l TestLimits) SetSummaryRows(n int64) int64 {
	prev := l.s.summaryRows
	l.s.summaryRows = n
	return prev
}

// SetRecordedIndex sets the recorded dataset key-index memory limit.
func (l TestLimits) SetRecordedIndex(n int64) {
	l.s.recordedIndex = n
}

// SetDatasetIndexMemory sets the reader dataset IndexMemory limit.
func (l TestLimits) SetDatasetIndexMemory(n int64) {
	l.s.datasets.IndexMemory = n
}

// SetLocalOnly toggles local-only mode on l.
func (l TestLimits) SetLocalOnly(v bool) {
	l.s.localOnly = v
}

// Snapshot returns a copy of the underlying settings for restoration.
func (l TestLimits) Snapshot() func() {
	saved := *l.s
	return func() { *l.s = saved }
}

// CloneWithAdmission returns a copy of l's settings with admission replaced.
func (l TestLimits) CloneWithAdmission(admit storage.Admission) TestLimits {
	copied := *l.s
	copied.admission = admit
	return TestLimits{s: &copied}
}

// SetSizeRowsForTest sets the per-prefix row limit for name-page sizing on reads.
func SetSizeRowsForTest(reads Reads, n int64) {
	reads.listingSource.sizeRows = n
}

// SetSizeTimeBatchForTest sets the sizing time budget and batch size on reads.
func SetSizeTimeBatchForTest(reads Reads, d time.Duration, batch int64) {
	reads.listingSource.sizeTime = d
	if batch > 0 {
		reads.listingSource.sizeBatch = batch
	}
}

// SetOpenLiveForTest replaces the live Bucket lister opener on both reads and
// resolver (when resolver was created from reads.Resolver).
func SetOpenLiveForTest(reads Reads, resolver storage.RefreshResolver, open func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)) {
	reads.listingSource.openLive = open
	reads.liveReads.openLive = open
	if r, ok := resolver.(*refreshObserverResolver); ok {
		r.openLive = open
	}
}

// SetResolverOpenLiveForTest replaces the live Bucket lister opener on resolver.
func SetResolverOpenLiveForTest(resolver storage.RefreshResolver, open func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)) {
	resolver.(*refreshObserverResolver).openLive = open
}

// SetVolumeProbeForTest replaces the volume probe on resolver with a fixed ID.
func SetVolumeProbeForTest(resolver storage.RefreshResolver, id *storage.VolumeID) {
	resolver.(*refreshObserverResolver).volumeProbe = fixedVolumeProbe{id: id}
}

type fixedVolumeProbe struct {
	id *storage.VolumeID
}

func (probe fixedVolumeProbe) ReadVolumeID(context.Context, *os.File) (*storage.VolumeID, error) {
	return probe.id, nil
}

// SetOpenInventoryForTest replaces reads' inventory opener hook for tests.
func SetOpenInventoryForTest(reads Reads, open func(*reader.Dataset) (swathsource.Inventory, error)) {
	reads.listingSource.openInventory = open
}

// WrapOpenInventoryForTest wraps reads' inventory opener and returns the
// previous opener.
func WrapOpenInventoryForTest(reads Reads, wrap func(func(*reader.Dataset) (swathsource.Inventory, error)) func(*reader.Dataset) (swathsource.Inventory, error)) {
	reads.listingSource.openInventory = wrap(reads.listingSource.openInventory)
}

// DefaultSortEntryLimit is sortEntryLimit for external tests.
const DefaultSortEntryLimit = sortEntryLimit

// SetSortEntriesForTest sets the level-sort entry limit on reads and returns the prior value.
func SetSortEntriesForTest(reads Reads, limit int64) int64 {
	prev := reads.listingSource.sortEntries
	reads.listingSource.sortEntries = limit
	return prev
}

// CheckInventoryForTest exposes checkInventory for external composition tests.
func CheckInventoryForTest(ctx context.Context, binding storage.RefreshBinding, location string) (storage.InventoryHandleRecord, error) {
	return checkInventory(ctx, binding, location)
}

// AttachBucketHandleForTest exposes attachBucketHandle for external composition tests.
func AttachBucketHandleForTest(ctx context.Context, databasePath string, id extid.StorageID, location string) (storage.InventoryHandleRecord, error) {
	return attachBucketHandle(ctx, databasePath, id, location)
}

// FixtureHandleForTest exposes fixtureHandle for external composition tests.
func FixtureHandleForTest(t *testing.T, directory string) storage.InventoryHandleRecord {
	t.Helper()
	return fixtureHandle(t, directory)
}

// DecodeBucketChildrenCursorPricing decodes a bucket children cursor and
// returns its pricing digest.
func DecodeBucketChildrenCursorPricing(cursor string) (string, error) {
	decoded, err := decodeBucketChildrenCursor(&cursor)
	if err != nil {
		return "", err
	}
	return decoded.Pricing, nil
}

// OpenRecordedDatasetRefusal opens handle as a recorded dataset and reports
// whether it failed with errRefusedInventory.
func OpenRecordedDatasetRefusal(ctx context.Context, handle storage.InventoryHandleRecord) (bool, error) {
	opened, err := openRecordedDataset(ctx, handle, nil, DatasetReads{})
	if err == nil {
		_ = opened.Close()
		return false, nil
	}
	return errors.Is(err, errRefusedInventory), err
}

// RecheckRemoteReadOnlyForTest tests acquiring, rechecking, and directly
// rechecking a remote inventory handle on a LocalOnly Reads' browser.
func RecheckRemoteReadOnlyForTest(ctx context.Context, reads Reads, id extid.StorageID, handle storage.InventoryHandleRecord, bucketName string) []error {
	browser := reads.listingSource.inventories
	source := bucketInventorySource(storage.BucketProviderS3, "", bucketName)
	_, acquireErr := browser.acquire(ctx, source, id, handle)
	recheckDirectErr := recheckManifest(ctx, id, handle, browser.recordedReads())
	return []error{acquireErr, browser.recheck(ctx, id, handle), reads.CheckInventoryListing(ctx, id, handle), recheckDirectErr}
}

// AcquireAndReleaseBucketForTest acquires and immediately releases a Bucket
// inventory lease on reads' browser so subsequent tests observe an open entry.
func AcquireAndReleaseBucketForTest(ctx context.Context, reads Reads, id extid.StorageID, handle storage.InventoryHandleRecord, bucketName string) error {
	browser := reads.listingSource.inventories
	source := bucketInventorySource(storage.BucketProviderS3, "", bucketName)
	lease, err := browser.acquire(ctx, source, id, handle)
	if err != nil {
		return err
	}
	lease.release()
	return nil
}

// IsEntryChangedErr reports whether err is errEntryChanged.
func IsEntryChangedErr(err error) bool {
	return errors.Is(err, errEntryChanged)
}

// IsReadNotWholeErr reports whether err is errReadNotWhole.
func IsReadNotWholeErr(err error) bool {
	return errors.Is(err, errReadNotWhole)
}

// IsWalkRefusedErr reports whether err is errWalkRefused.
func IsWalkRefusedErr(err error) bool {
	return errors.Is(err, errWalkRefused)
}

// TestVersionObserver exposes controlled test inspection of an armed
// versionObserver without exporting internal types in production builds.
type TestVersionObserver struct {
	obs *versionObserver
}

// Declined returns the observer's last decline reason.
func (o *TestVersionObserver) Declined() error {
	return o.obs.declined
}

// WrapFolderWalk wraps the armed folder capture's Walk callback.
func (o *TestVersionObserver) WrapFolderWalk(wrap func(func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)) func(context.Context, *source.Source, listing.WalkRequest, func(listing.WalkBatch) error) (listing.WalkSummary, error)) {
	capture := o.obs.armed.captured.(*localfs.FolderCapture)
	capture.Walk = wrap(capture.Walk)
}

// SpoilBaseManifest replaces the armed version's base manifest digest so swath
// declines it before walking.
func (o *TestVersionObserver) SpoilBaseManifest(digest string) {
	o.obs.armed.version.base = digest
}

// ArmedLeftOut returns the armed folder capture's LeftOut prefixes.
func (o *TestVersionObserver) ArmedLeftOut() []string {
	return o.obs.armed.captured.(*localfs.FolderCapture).LeftOut
}

// ArmedPrepared reports whether swath wrote a version for the armed read.
func (o *TestVersionObserver) ArmedPrepared() bool {
	return o.obs.armed.version.prepared
}

// ArmedPrefix returns the captured range prefix.
func (o *TestVersionObserver) ArmedPrefix() string {
	return o.obs.armed.captured.Prefix()
}

// NewTestRefreshResolver builds a refresh resolver backed by its own browser
// (logging to logOut when non-nil) and optional walk/observer hooks for
// range-version tests.
func NewTestRefreshResolver(t *testing.T, handles storage.InventoryRepository, limits TestLimits, logOut *strings.Builder, observed func(*TestVersionObserver), beforeWalk func()) storage.RefreshResolver {
	t.Helper()
	browser := newInventoryBrowser(handles)
	if logOut != nil {
		browser.logger = slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	t.Cleanup(func() { _ = browser.Close() })
	var resolved resolverOptions
	if limits.s != nil {
		resolved.limits = limits.s
	}
	base := newRefreshObserverResolver("test", browser, resolved)
	if observed == nil && beforeWalk == nil {
		return base
	}
	return testObservingResolver{refreshObserverResolver: base, observed: observed, beforeWalk: beforeWalk}
}

type testObservingResolver struct {
	*refreshObserverResolver
	observed   func(*TestVersionObserver)
	beforeWalk func()
}

func (r testObservingResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	src, err := r.refreshObserverResolver.Resolve(ctx, id, binding)
	obs, ok := src.(*versionObserver)
	if !ok {
		return src, err
	}
	if r.observed != nil {
		r.observed(&TestVersionObserver{obs: obs})
	}
	if r.beforeWalk != nil {
		return &testWalkHookObserver{versionObserver: obs, beforeWalk: sync.OnceFunc(r.beforeWalk)}, err
	}
	return src, err
}

type testWalkHookObserver struct {
	*versionObserver
	beforeWalk func()
}

var (
	_ storage.RangeVersionWriter = (*testWalkHookObserver)(nil)
	_ storage.VersionCounter     = (*testWalkHookObserver)(nil)
)

func (o *testWalkHookObserver) CaptureRange(ctx context.Context, id extid.StorageID, path string, inventory storage.InventoryInUse, mode storage.CaptureMode) (bool, error) {
	captured, err := o.versionObserver.CaptureRange(ctx, id, path, inventory, mode)
	if err != nil || !captured || o.armed == nil {
		return captured, err
	}
	if folder, ok := o.armed.captured.(*localfs.FolderCapture); ok {
		walk := folder.Walk
		folder.Walk = func(ctx context.Context, live *source.Source, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
			o.beforeWalk()
			return walk(ctx, live, request, emit)
		}
	}
	return captured, nil
}

// ResolveVersionObserverForTest resolves a live storage observer and returns it
// as a TestVersionObserver alongside its MultiSource and RangeVersionWriter views.
func ResolveVersionObserverForTest(ctx context.Context, resolver storage.RefreshResolver, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, storage.RangeVersionWriter, *TestVersionObserver, error) {
	src, err := resolver.Resolve(ctx, id, binding)
	if err != nil {
		return nil, nil, nil, err
	}
	obs := src.(*versionObserver)
	return obs, obs, &TestVersionObserver{obs: obs}, nil
}

// NewUnboundBucketResolverForTest builds a resolver with a custom live Bucket
// opener for unit-testing Bucket walk refusal without a store.
func NewUnboundBucketResolverForTest(open func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error)) storage.RefreshResolver {
	r := newRefreshObserverResolver("test", nil, resolverOptions{})
	r.openLive = open
	return r
}

// GetBrowserHandleForTest reads the inventory handle from reads' browser.
func GetBrowserHandleForTest(ctx context.Context, reads Reads, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return reads.listingSource.inventories.handles.GetInventoryHandle(ctx, id)
}

// SetBrowserStaticHandleForTest replaces reads' browser handle source with a
// static handle reader.
func SetBrowserStaticHandleForTest(reads Reads, handle storage.InventoryHandleRecord) {
	reads.listingSource.inventories.handles = staticHandleReader{handle: handle}
}

// ForgetBrowserForTest retires any cached open inventory for id in reads' browser.
func ForgetBrowserForTest(reads Reads, id extid.StorageID) {
	reads.listingSource.inventories.forget(id)
}

// AcquireLocalWithCheckHookForTest exercises inventoryBrowser.acquireWith for
// a local listing, calling beforeCheckSchema after opening the manifest and
// verifying parts exist, before CheckSchema runs.
func AcquireLocalWithCheckHookForTest(t *testing.T, ctx context.Context, store storage.InventoryRepository, id extid.StorageID, expectedLocation string, beforeCheckSchema func()) error {
	t.Helper()
	browser := newInventoryBrowser(store)
	defer browser.Close()
	handle, found, err := browser.handle(ctx, id)
	if err != nil || !found || handle.Location != expectedLocation {
		t.Fatalf("first listing handle = %v, found = %v, error = %v", handle, found, err)
	}
	lease, err := browser.acquireWith(ctx, inventorySource{}, id, handle, func(ctx context.Context, handle storage.InventoryHandleRecord, _ inventorySource, _ *objfile.ByteCache) (*swathListing, error) {
		listed, err := openLocalDataset(ctx, handle.Location, seekparquet.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		if len(listed.dataset.Metadata().Manifest.Parts) == 0 {
			_ = listed.Close()
			t.Fatal("manifest has no data part left to open")
		}
		beforeCheckSchema()
		if err := listed.dataset.CheckSchema(ctx); err != nil {
			return nil, errors.Join(err, listed.Close())
		}
		return listed, nil
	})
	if lease != nil {
		lease.release()
	}
	return err
}

// SetBucketWalkRefused marks a bucket version observer as refusing live walks.
func (o *TestVersionObserver) SetBucketWalkRefused() {
	o.obs.versionRanges.(*bucketRanges).walkRefused = true
}

// HasBucketCapture reports whether a bucket version observer has an armed capture.
func (o *TestVersionObserver) HasBucketCapture() bool {
	return o.obs.versionRanges.(*bucketRanges).capture != nil
}

// BindBucketWalkRefusedForTest binds a bucket observer on resolver and reports
// whether walkRefused is set.
func BindBucketWalkRefusedForTest(ctx context.Context, resolver storage.RefreshResolver, id extid.StorageID, cfg storage.BucketRefreshBinding) (bool, error) {
	obs, err := resolver.(*refreshObserverResolver).bindBucket(ctx, id, cfg)
	if err != nil {
		return false, err
	}
	return obs.walkRefused, nil
}

// NewTestRefreshResolverWithOpenCount builds a test refresh resolver and also
// returns a function reporting how many open inventories its browser holds.
func NewTestRefreshResolverWithOpenCount(t *testing.T, handles storage.InventoryRepository, limits TestLimits, logOut *strings.Builder, observed func(*TestVersionObserver), beforeWalk func()) (storage.RefreshResolver, func() int) {
	t.Helper()
	browser := newInventoryBrowser(handles)
	if logOut != nil {
		browser.logger = slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	t.Cleanup(func() { _ = browser.Close() })
	var resolved resolverOptions
	if limits.s != nil {
		resolved.limits = limits.s
	}
	base := newRefreshObserverResolver("test", browser, resolved)
	if observed == nil && beforeWalk == nil {
		return base, browser.openCount
	}
	return testObservingResolver{refreshObserverResolver: base, observed: observed, beforeWalk: beforeWalk}, browser.openCount
}

// ReplacedInForTest exposes replacedIn for range-version tests.
func ReplacedInForTest(replaced []reader.RefreshedRange) (string, []string, error) {
	keys, err := replacedIn(replaced, nil)
	if err != nil {
		return "", nil, err
	}
	return keys.scope, keys.exact, nil
}

// ReopenSwathListingForTest reopens handle as a read opens it and closes it.
func ReopenSwathListingForTest(ctx context.Context, binding storage.RefreshBinding, handle storage.InventoryHandleRecord) error {
	source, err := bindingInventorySource(binding)
	if err != nil {
		return err
	}
	listing, err := reopenSwathListing(ctx, handle, source, nil, DatasetReads{})
	if err == nil {
		_ = listing.Close()
	}
	return err
}

// AcquireRemovedVersionForTest acquires handle on a fresh browser backed by
// store and returns the leased handle and metadata manifest digests.
func AcquireRemovedVersionForTest(t *testing.T, ctx context.Context, store storage.InventoryRepository, binding storage.RefreshBinding, id extid.StorageID, read storage.InventoryHandleRecord) (string, string, error) {
	t.Helper()
	source, err := bindingInventorySource(binding)
	if err != nil {
		return "", "", err
	}
	browser := newInventoryBrowser(store)
	t.Cleanup(func() { _ = browser.Close() })
	lease, err := browser.acquire(ctx, source, id, read)
	if err != nil {
		return "", "", err
	}
	defer lease.release()
	return lease.handle.ManifestSHA256, ManifestSHA256(lease.listing.dataset.Metadata()), nil
}

// ReadInventoryVersionForTest invokes readInventoryVersion on a fresh listing
// source backed by store.
func ReadInventoryVersionForTest(t *testing.T, ctx context.Context, store storage.InventoryRepository, binding storage.RefreshBinding, id extid.StorageID, handle storage.InventoryHandleRecord, exact bool) (bool, error) {
	t.Helper()
	inventory, err := bindingInventorySource(binding)
	if err != nil {
		return false, err
	}
	source := newListingSource(store)
	t.Cleanup(func() { _ = source.Close() })
	called := false
	read := func(context.Context, context.Context, swathsource.Inventory, reader.Metadata, rootDevice, prefixRows) (bool, error) {
		called = true
		return false, nil
	}
	_, err = source.readInventoryVersion(ctx, inventory, id, handle, 0, exact, read)
	return called, err
}

// BucketChildrenCursorVersionForTest is bucketChildrenCursorVersion for tests.
const BucketChildrenCursorVersionForTest = bucketChildrenCursorVersion

// CursorTestFields carries the bucketChildrenCursor fields inspected by tests.
type CursorTestFields struct {
	Version        int
	Producer       string
	Bucket         string
	Inventory      string
	ProviderCursor string
	Pricing        string
	raw            bucketChildrenCursor
}

// DecodeBucketChildrenCursorFieldsForTest decodes a bucket children cursor.
func DecodeBucketChildrenCursorFieldsForTest(cursor *string) (CursorTestFields, error) {
	decoded, err := decodeBucketChildrenCursor(cursor)
	if err != nil {
		return CursorTestFields{}, err
	}
	return CursorTestFields{
		Version:        decoded.Version,
		Producer:       decoded.Producer,
		Bucket:         decoded.Bucket,
		Inventory:      decoded.Inventory,
		ProviderCursor: decoded.ProviderCursor,
		Pricing:        decoded.Pricing,
		raw:            decoded,
	}, nil
}

// EncodeBucketChildrenCursorForTest signs and encodes fields using reads' key.
func EncodeBucketChildrenCursorForTest(reads Reads, fields CursorTestFields) (string, error) {
	c := fields.raw
	c.Version = fields.Version
	c.Producer = fields.Producer
	c.Bucket = fields.Bucket
	c.Inventory = fields.Inventory
	c.ProviderCursor = fields.ProviderCursor
	c.Pricing = fields.Pricing
	return reads.listingSource.encodeCursor(c)
}

// VerifyBucketChildrenCursorForTest verifies fields' signature using reads' key.
func VerifyBucketChildrenCursorForTest(reads Reads, fields CursorTestFields) bool {
	return reads.listingSource.verifyCursor(fields.raw)
}

// WrapBrowserHandlesForTest replaces reads' browser handles repository and
// returns a function restoring the original repository.
func WrapBrowserHandlesForTest(reads Reads, wrap func(storage.InventoryRepository) storage.InventoryRepository) func() {
	orig := reads.listingSource.inventories.handles
	reads.listingSource.inventories.handles = wrap(orig)
	return func() { reads.listingSource.inventories.handles = orig }
}

// SeedBlockingInventoryForTest seeds reads' browser with a blocking part source.
func SeedBlockingInventoryForTest(t *testing.T, reads Reads, id extid.StorageID) {
	t.Helper()
	seedInventoryForTest(t, reads.listingSource.inventories, id, func(files dirSource) seekparquet.Source {
		return blockingPartSourceForTest{files}
	})
}

// SeedUnsupportedInventoryForTest seeds reads' browser with an unsupported part source.
func SeedUnsupportedInventoryForTest(t *testing.T, reads Reads, id extid.StorageID) {
	t.Helper()
	seedInventoryForTest(t, reads.listingSource.inventories, id, func(files dirSource) seekparquet.Source {
		return unsupportedPartSourceForTest{files}
	})
}

func seedInventoryForTest(t *testing.T, browser *inventoryBrowser, id extid.StorageID, wrap func(dirSource) seekparquet.Source) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	handle, found, err := browser.handle(ctx, id)
	if err != nil || !found {
		t.Fatalf("handle = (%t, %v)", found, err)
	}
	root, err := os.OpenRoot(handle.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	dataset, err := reader.Open(ctx, wrap(dirSource{root}), seekparquet.OpenOptions{})
	if err != nil {
		t.Fatalf("open seeded dataset (the seed must not read a Parquet part): %v", err)
	}
	browser.mu.Lock()
	defer browser.mu.Unlock()
	listed := &swathListing{dataset: dataset, published: handle.PublishedAt, manifest: handle.ManifestSHA256}
	browser.open[id.String()] = &inventoryEntry{openInventory: openInventory{location: handle.Location, manifestSHA256: handle.ManifestSHA256, listing: listed}}
}

type blockingPartSourceForTest struct{ dirSource }

func (s blockingPartSourceForTest) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if !strings.HasSuffix(name, ".parquet") {
		return s.dirSource.Open(ctx, name)
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

type unsupportedPartSourceForTest struct{ dirSource }

func (s unsupportedPartSourceForTest) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if !strings.HasSuffix(name, ".parquet") {
		return s.dirSource.Open(ctx, name)
	}
	return nil, fmt.Errorf("open %s: %w", name, &seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO in part " + name})
}

// openCount reports how many inventories are current.
func (browser *inventoryBrowser) openCount() int {
	browser.mu.Lock()
	defer browser.mu.Unlock()

	return len(browser.open)
}

// BrowserOpenCountForTest returns the number of open inventories in reads' browser.
func BrowserOpenCountForTest(reads Reads) int {
	return reads.listingSource.inventories.openCount()
}

// BrowserOpenLocationForTest returns the open location for id and total open count.
func BrowserOpenLocationForTest(reads Reads, id extid.StorageID) (string, int) {
	browser := reads.listingSource.inventories
	browser.mu.Lock()
	defer browser.mu.Unlock()
	count := len(browser.open)
	entry := browser.open[id.String()]
	if entry == nil {
		return "", count
	}
	return entry.location, count
}

// SetBrowserLoggerForTest replaces reads' browser logger.
func SetBrowserLoggerForTest(reads Reads, logger *slog.Logger) {
	reads.listingSource.inventories.logger = logger
}

// ComputeMountedForTest exercises computeMounted with empty scanners except
// when openMount >= 0, in which case that mount is opened from its listing.
func ComputeMountedForTest(ctx context.Context, reads Reads, mounted []usage.Mount, mounts []explore.UsageMount, selected []int, openMount int, request usage.Request, panelPath func(string) string) (usage.Result, []int, int, error) {
	var opened []usageListing
	if openMount >= 0 {
		lease, err := reads.listingSource.openMountListing(ctx, mounts[openMount])
		if err != nil {
			return usage.Result{}, nil, 0, err
		}
		defer lease.close()
		mounted[openMount].Objects = lease.run.Objects
		opened = []usageListing{lease}
	}
	return reads.listingSource.computeMounted(ctx, mounted, opened, mounts, selected, request, panelPath)
}
