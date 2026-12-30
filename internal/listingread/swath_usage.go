// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// BucketUsage computes a summary from the Bucket's attached inventory, on
// the dataset its lease holds. A Bucket with no attachment fails rather than
// reading the provider. An inventory the reader refuses, when it
// is reopened or read, fails with the cause and the recovery, and a refused
// open inventory is evicted, as for a contents page.
func (source *listingSource) BucketUsage(ctx context.Context, bucket storage.BucketRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return source.inventoryUsage(ctx, recordInventorySource(bucket), request)
}

// FilesystemUsage computes a summary from the Filesystem's attached
// inventory.
// A listing of names alone is refused as unsummable, and is not evicted.
func (source *listingSource) FilesystemUsage(ctx context.Context, filesystem storage.FilesystemRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	inventory, err := filesystemRecordInventorySource(filesystem)
	if err != nil {
		return usage.Result{}, usage.Run{}, apierr.New(apierr.CodeUnavailable, "storage usage report could not read the attached inventory", nil)
	}
	return source.inventoryUsage(ctx, inventory, request)
}

// inventoryUsage is the usage report of inventory, in one read admitted
// (Options.Admit).
func (source *listingSource) inventoryUsage(ctx context.Context, inventory inventorySource, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	readCtx, release, err := source.limits.admit(ctx)
	if err != nil {
		return usage.Result{}, usage.Run{}, err
	}
	defer release()
	result, run, err := source.countInventoryUsage(readCtx, inventory, request)
	return result, run, admittedCause(ctx, readCtx, err)
}

// countInventoryUsage is inventoryUsage, admitted.
func (source *listingSource) countInventoryUsage(ctx context.Context, inventory inventorySource, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	handle, attached, err := source.givenHandle(ctx, request.ID, request.Handle)
	if err != nil {
		return usage.Result{}, usage.Run{}, err
	}
	if !attached {
		return usage.Result{}, usage.Run{}, storage.InventoryRequired(request.ID.Owner(), storage.ReasonNoInventory, "storage usage report requires an attached inventory")
	}

	operationCtx, cancel := context.WithTimeout(ctx, explore.UsageTimeout)
	defer cancel()

	listing, err := source.openUsageListing(operationCtx, inventory, request.ID, handle, request.Usage)
	if err != nil {
		return usage.Result{}, usage.Run{}, usageFailure(ctx, inventoryListingRefusal(request.ID, handle, err))
	}
	defer listing.close()
	if listing.namesOnly {
		return usage.Result{}, usage.Run{}, usageFailure(ctx, usage.ErrLengthUnknown)
	}

	if listing.recorded == "" && request.ID.Type == extid.Filesystem {
		listing.run.ScopeUnreadEntries = folderUnread(listing.lister, listing.metadata, []byte(request.Usage.Scope))
	}
	result, err := source.computeUsage(operationCtx, listing.run, request.Usage, []usageListing{listing})
	if err == nil && len(listing.metadata.RefreshedRanges) > 0 {
		err = listing.readRowEvidence(operationCtx, request.Usage, &result)
	}
	if err != nil {
		return usage.Result{}, usage.Run{}, usageFailure(ctx, inventoryListingRefusal(request.ID, handle, err))
	}

	return result, listing.run, nil
}

// usageListing is one attached inventory leased and opened for a
// usage report: its run, whose Objects count it as usageObjects does, unless
// it is a Filesystem listing of names alone. close releases what it holds.
type usageListing struct {
	metadata           reader.Metadata
	id                 extid.StorageID
	inventory          *extid.Payload
	opened             *swathListing
	run                usage.Run
	namesOnly          bool
	lister             swathsource.Inventory
	scope              []byte
	recorded, manifest string
	close              func()
}

// openUsageListing leases the inventory handle names and opens it for a
// usage report read. A lease of a later version than handle's
// (inventoryBrowser.acquire) is refused with explore.ErrInventoryMoved, so
// one version's facts are never joined to another's rows. The run counts
// request, by its key prefixes where the listing answers for every one of
// them.
func (source *listingSource) openUsageListing(ctx context.Context, inventory inventorySource, id extid.StorageID, handle storage.InventoryHandleRecord, request usage.Request) (usageListing, error) {
	lease, err := source.inventories.acquire(ctx, inventory, id, handle)
	if err != nil {
		return usageListing{}, inventoryListingRefusal(id, handle, err)
	}
	if lease.handle.ManifestSHA256 != handle.ManifestSHA256 {
		lease.release()
		return usageListing{}, explore.ErrInventoryMoved
	}
	opened := lease.openInventory.listing
	lister, err := source.openInventory(opened)
	if err != nil {
		lease.release()
		return usageListing{}, err
	}
	listing := usageListing{id: id, inventory: handle.InventoryID, opened: opened, close: func() {
		_ = lister.Close()
		lease.release()
	}}

	listing.lister = lister
	metadata := opened.Metadata()
	listing.metadata = metadata
	if id.Type == extid.Filesystem && collectedTier(metadata) == namesTier {
		listing.namesOnly = true
		return listing, nil
	}
	objects, err := usageObjects(ctx, lister, metadata, request.FilesystemMeasures)
	if err != nil {
		listing.close()
		return usageListing{}, inventoryListingRefusal(id, handle, err)
	}
	objects = indexLimitedScan{Scanner: objects, id: id, handle: handle}
	scope := scopeKey(metadata)
	var recorded, manifest string
	if id.Type == extid.Filesystem && handle.ScopePrefix != "" {
		recorded = handle.ScopePrefix
		manifest = inventorySourcePrefix(inventory, handle, metadata)
		scope = []byte(directoryKey(recorded))
	}
	listing.scope, listing.recorded, listing.manifest = scope, recorded, manifest
	if len(scope) > 0 {
		objects = scopedUsageScan{objects: objects, scope: scope, recorded: recorded, manifest: manifest}
	}
	listing.run = usage.Run{
		Objects:       objects,
		ID:            opened.manifest,
		PublishedAt:   opened.published,
		UnreadEntries: unreadEntries(metadata),
		BelowRoot:     recorded != "",
	}

	if id.Type == extid.Filesystem && len(scope) == 0 && !storage.IsTreeSchema(metadata.SchemaID) {
		listing.run.RootAllocatedBytes = manifestRootAllocatedBytes(metadata)
	}
	// A Bucket's inventory counts a summary by key prefix at or under the
	// prefix it lists. One of a path above that has no such level to read,
	// and is scanned through scopedUsageScan.
	if id.Type == extid.Bucket && strings.HasPrefix(request.Scope, string(scope)) {
		listing.run.Summaries = inventorySummaries{Inventory: lister, rows: datasetPrefixRows(opened.dataset)}
		listing.run.SummaryTargetRows = usage.SummaryTargetRows
	}

	return listing, nil
}

// inventorySummaries is the usage.Summarizer of a Bucket's inventory: its
// lister, and the rows of the dataset the lister reads.
type inventorySummaries struct {
	swathsource.Inventory
	rows prefixRows
}

func (summaries inventorySummaries) Rows(ctx context.Context, prefix []byte) (int64, error) {
	counts, err := summaries.rows(ctx, [][]byte{prefix})
	if err != nil {
		return 0, err
	}
	return counts[0], nil
}

// manifestRootAllocatedBytes reads the allocation of the source root itself.
// A prefix listing counts its addressed directory through its own row.
func manifestRootAllocatedBytes(metadata reader.Metadata) *int64 {
	if metadata.RootDirectory == nil || len(scopeKey(metadata)) != 0 {
		return nil
	}

	return metadata.RootDirectory.AllocatedBytes
}

// readRowEvidence dates the requested tree in one Summarize that counts
// nothing. The existing usage report tally still supplies the figures,
// including its bounds and hard-link rules.
func (input usageListing) readRowEvidence(ctx context.Context, request usage.Request, result *usage.Result) error {
	var targets []listing.Target
	var finishes []**time.Time
	add := func(key []byte, finish **time.Time) {
		if !bytes.HasPrefix(key, input.scope) {
			if !bytes.HasPrefix(input.scope, key) {
				return
			}
			key = input.scope
		}
		key = translateInventoryKey(input.recorded, input.manifest, key)
		targets = append(targets, listing.Target{Key: key, Subtree: true})
		finishes = append(finishes, finish)
	}

	add([]byte(request.Scope), &result.RowObservedAt)
	floor := usage.LargestFloor(request.Ranking.Bytes(result.Scoped))
	var addChildren func(string, []usage.Folder, int)
	addChildren = func(scope string, children []usage.Folder, depth int) {
		if depth <= 0 && !request.Largest {
			return
		}

		for i := range children {
			child := &children[i]
			if depth <= 0 && request.Ranking.Bytes(child.Measure) < floor {
				continue
			}

			key := []byte(scope + child.Label)
			if request.Largest && !request.Components && child.Exact && child.Objects == 1 {
				child.ObservedAt = input.keyReadFinish(key)
			} else {
				add(key, &child.ObservedAt)
			}
			addChildren(scope, child.Children, depth-1)
		}
	}
	if tree := result.RequestedTree; tree != nil {
		addChildren(request.Scope, tree.Children, request.ChildDepth)
	} else {
		addChildren(result.Scope, result.Children, request.ChildDepth)
	}
	if input.id.Type == extid.Bucket && result.Heaviest != nil {
		for i := range result.Heaviest.Files {
			file := &result.Heaviest.Files[i]
			file.ObservedAt = input.keyReadFinish([]byte(file.Key))
		}
	}

	if len(targets) == 0 {
		return nil
	}

	// Only the evidence is used, which the manifest gives. No row of kind
	// KindPrefix is counted, so asking for that kind alone reads no totals.
	options := listing.SummaryOptions{Kinds: []listing.Kind{listing.KindPrefix}}
	summaries, _, err := input.lister.Summarize(objfile.WithCacheMode(ctx, objfile.CacheBypass), targets, options)
	if err != nil {
		return err
	}

	for i, summary := range summaries {
		*finishes[i] = storage.InstantPtr(summary.Evidence.Finished)
	}
	return nil
}

// keyReadFinish dates one listed key from its refresh range or the listing,
// as an Instant.
func (input usageListing) keyReadFinish(key []byte) *time.Time {
	key = translateInventoryKey(input.recorded, input.manifest, key)
	ranges := input.metadata.RefreshedRanges
	i := sort.Search(len(ranges), func(i int) bool {
		return bytes.Compare(ranges[i].EndKey, key) > 0
	})
	if i < len(ranges) && bytes.Compare(ranges[i].StartKey, key) <= 0 {
		return new(storage.Instant(ranges[i].ListingFinishedAt))
	}
	_, finished := swathsource.ReadTimes(input.metadata)
	return storage.InstantPtr(finished)
}

// scopedUsageScan intersects usage report scan prefixes with the listing's
// scope, preserving the keys the usage report uses to construct its tree.
type scopedUsageScan struct {
	objects  usage.Scanner
	scope    []byte
	recorded string
	manifest string
}

func (scan scopedUsageScan) ScanBatches(ctx context.Context, prefix []byte, workers int, emit func(usage.Batch) error) error {
	switch {
	case bytes.HasPrefix(prefix, scan.scope):
	case bytes.HasPrefix(scan.scope, prefix):
		prefix = scan.scope
	default:
		return ctx.Err()
	}

	if scan.recorded == scan.manifest {
		return scan.objects.ScanBatches(ctx, prefix, workers, emit)
	}
	key := translateInventoryKey(scan.recorded, scan.manifest, prefix)
	if len(key) == 0 {
		if err := emit(usage.UnrecordedDirectory(scan.scope)); err != nil {
			return err
		}
	}
	return scan.objects.ScanBatches(ctx, key, workers, func(batch usage.Batch) error {
		return emit(scopedUsageBatch{Batch: batch, manifest: scan.manifest, recorded: scan.recorded})
	})
}

type scopedUsageBatch struct {
	usage.Batch
	manifest string
	recorded string
}

func (batch scopedUsageBatch) Key(index int) []byte {
	return translateInventoryKey(batch.manifest, batch.recorded, batch.Batch.Key(index))
}

// computeUsage computes a usage report of run, read from listings. A run
// the usage report refuses evicts each listing, so the next read
// re-validates it.
func (source *listingSource) computeUsage(ctx context.Context, run usage.Run, request usage.Request, listings []usageListing) (usage.Result, error) {
	result, err := usage.Compute(ctx, run, request)
	if err != nil && (refusedUsage(err) || unreadableListing(err)) {
		for _, listing := range listings {
			source.inventories.evict(listing.id, listing.opened)
		}
	}

	var limit usage.MultiNameLimitError
	if errors.As(err, &limit) {
		input := listings[limit.InputIndex()]
		return usage.Result{}, multiNameLimit(input.id, input.inventory)
	}
	return result, err
}

// multiNameLimit reports the input whose next distinct file exceeded the
// read's memory limit.
func multiNameLimit(id extid.StorageID, inventory *extid.Payload) error {
	details := map[string]any{"storage_id": id.String(), "reason": "multi_name_limit"}
	if inventory != nil {
		details["inventory_id"] = extid.NewInventoryID(*inventory).String()
	}
	return apierr.New(apierr.CodeInventoryNotUsable, "the listing is readable, but this read reached its limit on files with several names", details)
}

// usageObjects is what a usage report counts in an inventory: a Filesystem
// listing kept to one filesystem stops where a refresh from it stops, at a
// directory on another device than the root or without a device
// (localfs.InventoryRootDevice, usage report.Bounds); any other listing is
// counted whole. A listing at the links tier, which opens each entry for
// its identity, leaves out an entry whose open failed; at any other tier a
// file without its identity means the tier records none, as stat on
// Windows, and the read is refused (usage.WalkedLengths).
func usageObjects(ctx context.Context, lister swathsource.Inventory, metadata reader.Metadata, lengths bool) (usage.Scanner, error) {
	if storage.IsTreeSchema(metadata.SchemaID) {
		return usage.WalkedEntryTree(lister), nil
	}
	bounds, err := measureBounds(ctx, lister, metadata, nil, nil)
	if err != nil {
		return nil, err
	}
	if lengths && collectedTier(metadata) == linksTier {
		return usage.WalkedLinksLengths(lister, bounds), nil
	}
	if lengths {
		return usage.WalkedLengths(lister, bounds), nil
	}
	return usage.WalkedFilesystem(lister, bounds), nil
}

// usageFailure reports a failed usage report read: the caller's cancellation as
// itself, and any other failure as usageCause reports it.
func usageFailure(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return usageCause(cause)
}

// usageCause preserves a move to another version, recorded-listing refusals
// and a read-only server's. It reports other refusals and unsupported
// inventories as browsing does, and maps other failures to unavailable.
func usageCause(cause error) error {
	if errors.Is(cause, explore.ErrInventoryMoved) {
		return cause
	}
	var gone *apierr.Error
	if errors.As(cause, &gone) && (gone.Code() == apierr.CodeInventoryNotUsable || gone.Code() == apierr.CodeReadOnly) {
		return gone
	}
	if errors.Is(cause, usage.ErrLengthUnknown) {
		return apierr.New(apierr.CodeNotImplemented, "the inventory does not record the lengths needed for this usage report", nil)
	}
	if errors.Is(cause, usage.ErrIdentityUnknown) {
		return apierr.New(apierr.CodeNotImplemented, "the inventory does not record the link counts needed for this usage report", nil)
	}
	if refusedUsage(cause) {
		return refusedInventoryHandle(cause)
	}
	if unsupported, ok := unsupportedFeature(cause); ok {
		return unsupportedInventoryHandle(unsupported)
	}

	return apierr.Wrap(apierr.CodeUnavailable, "storage usage report could not read the attached inventory", nil, cause)
}

// refusedUsage reports an inventory the usage report could not count: one the
// reader or swath's listing refuses, one past a limit of the reader
// (readerLimit), or one that holds an object no count can take.
func refusedUsage(err error) bool {
	return invalidInventory(err) || readerLimit(err) || errors.Is(err, usage.ErrInvalidObject)
}

// unreadableListing reports an INVENTORY_NOT_USABLE refusal with reason
// unreadable, such as one mapped by indexLimitedScan during a scan.
func unreadableListing(err error) bool {
	var refusal *apierr.Error
	return errors.As(err, &refusal) && refusal.Code() == apierr.CodeInventoryNotUsable && refusal.Details()["reason"] == storage.UseRefusedUnreadable
}
