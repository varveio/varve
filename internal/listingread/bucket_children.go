// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
)

// listingSource serves Bucket and Filesystem inventory browsing, a Bucket's
// children listed live, and storage usages read from inventories; live
// usage reports and path patterns are liveReads'.
type listingSource struct {
	inventories   *inventoryBrowser
	cursorKey     [32]byte
	cursorErr     error
	openLive      func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)
	openInventory func(*reader.Dataset) (swathsource.Inventory, error)
	// limits bound what a read of an inventory holds; nil is the default.
	limits *settings
	// sizeRows, sizeTime and sizeBatch bound the sums of a page of a
	// Bucket level (sizeRowLimit, sizeTimeLimit, sizeBatchRows); a test
	// lowers them.
	sizeRows  int64
	sizeTime  time.Duration
	sizeBatch int64
	// sortEntries is the most entries of a level that a sort by
	// anything but name orders (sortEntryLimit; a read-only server's is
	// its usage folder limit, composeReadOnly); a test lowers it.
	sortEntries int64
	// usage bounds the reads of usage reports and of the sums of a level
	// sorted by size, nil for explore.UsageReadLimit and
	// explore.UsageFolderLimit (UsageLimits).
	usage *explore.UsageLimits
}

// UsageLimits are the bounds of the usage reports the source reads
// (explore.UsageLimits): a read-only server's, or else those of a
// server's own machine.
func (source *listingSource) UsageLimits() explore.UsageLimits {
	if source.usage != nil {
		return *source.usage
	}
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (source *listingSource) listingInventory(opened *swathListing) (swathsource.Inventory, error) {
	inventory, err := source.openInventory(opened.dataset)
	if err != nil {
		return nil, err
	}
	return swathsource.BoundWorkers(inventory, opened.walkWorkers), nil
}

// newListingSource builds the shared listing source. A nil handles reader
// disables inventory browsing.
func newListingSource(handles storage.InventoryRepository) *listingSource {
	source := &listingSource{
		inventories: newInventoryBrowser(handles),
		openLive: func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
			return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
		},
		openInventory: swathsource.OpenInventory,
		sizeRows:      sizeRowLimit,
		sizeTime:      sizeTimeLimit,
		sizeBatch:     sizeBatchRows,
		sortEntries:   sortEntryLimit,
	}
	_, source.cursorErr = rand.Read(source.cursorKey[:])

	return source
}

// cursorKeyLabel is the label under which the key of the children cursors
// is derived from a cursor secret (Options.CursorSecret).
const cursorKeyLabel = "varve listing cursor: children"

// derivedCursorKey is the key of the children cursors derived from secret;
// it panics on a secret shorter than storage.MinCursorSecret.
func derivedCursorKey(secret []byte) [32]byte {
	if len(secret) < storage.MinCursorSecret {
		panic(fmt.Sprintf("listingread: the cursor secret has %d bytes, fewer than %d", len(secret), storage.MinCursorSecret))
	}
	key, err := hkdf.Key(sha256.New, secret, nil, cursorKeyLabel, 32)
	if err != nil {
		panic(err) // only for a key longer than HKDF-SHA256 can derive
	}
	return [32]byte(key)
}

// Close closes the inventories the source keeps open.
func (source *listingSource) Close() error {
	return source.inventories.Close()
}

// bucketChildrenCursorVersion is the format of a children cursor. Version 3
// has a live or an inventory producer only; a cursor of any other version is
// refused whatever key signed it.
const bucketChildrenCursorVersion = 3

type bucketChildrenCursor struct {
	Version  int    `json:"v"`
	Producer string `json:"p"`
	Bucket   string `json:"b"`
	Scope    string `json:"s"`

	// ProviderCursor continues the producer's listing: swath's page token,
	// of the live Bucket or of its attached inventory.
	ProviderCursor string `json:"c,omitempty"`

	// Inventory pins the manifest and remote snapshot identity.
	Inventory string `json:"d,omitempty"`

	// Pricing pins the price line an inventory page's rows were priced at
	// by its keyed digest (pricingDigest), so the cursor shows no region;
	// empty for none.
	Pricing string `json:"r,omitempty"`

	Signature string `json:"h,omitempty"`
}

// ListBucketChildren is one page of a Bucket's children at request's
// scope, read live or from its inventory, as the request asks.
func (source *listingSource) ListBucketChildren(ctx context.Context, bucket storage.BucketRecord, request explore.BucketChildrenRequest) (explore.BucketChildrenResult, error) {
	if source == nil || source.cursorErr != nil || request.ID.Type != extid.Bucket || request.Limit < 1 || !storagepath.IsKeyPrefix(request.Scope) {
		return explore.BucketChildrenResult{}, unavailableChildren()
	}
	if err := ctx.Err(); err != nil {
		return explore.BucketChildrenResult{}, err
	}
	cursor, err := decodeBucketChildrenCursor(request.Cursor)
	if err != nil {
		return explore.BucketChildrenResult{}, err
	}
	if cursor.Producer != "" && !source.verifyCursor(cursor) {
		return explore.BucketChildrenResult{}, invalidBucketChildrenCursor()
	}
	binding := request.ID.String()
	if cursor.Producer != "" && (cursor.Bucket != binding || cursor.Scope != request.Scope) {
		return explore.BucketChildrenResult{}, invalidBucketChildrenCursor()
	}
	if request.Live && cursor.Producer == "inventory" {
		return explore.BucketChildrenResult{}, invalidBucketChildrenCursor()
	}
	if cursor.Producer == "live" {
		return source.live(ctx, bucket, request, cursor)
	}
	if request.Live {
		return source.live(ctx, bucket, request, bucketChildrenCursor{Version: bucketChildrenCursorVersion, Producer: "live", Bucket: binding, Scope: request.Scope})
	}

	handle, found, err := source.givenHandle(ctx, request.ID, request.Handle)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return explore.BucketChildrenResult{}, ctxErr
		}
		return explore.BucketChildrenResult{}, unavailableChildren()
	}
	if !found {
		source.inventories.forget(request.ID)
	}
	if cursor.Producer == "inventory" {
		if !found || cursor.Inventory != inventoryCursorIdentity(handle) || cursor.Pricing != source.pricingDigest(request.Classes) {
			return explore.BucketChildrenResult{}, invalidBucketChildrenCursor()
		}
		return source.inventory(ctx, bucket, request, handle, cursor)
	}
	if found {
		return source.inventory(ctx, bucket, request, handle, bucketChildrenCursor{Version: bucketChildrenCursorVersion, Producer: "inventory", Bucket: binding, Scope: request.Scope, Inventory: inventoryCursorIdentity(handle), Pricing: source.pricingDigest(request.Classes)})
	}

	return source.live(ctx, bucket, request, bucketChildrenCursor{Version: bucketChildrenCursorVersion, Producer: "live", Bucket: binding, Scope: request.Scope})
}

// givenHandle is the inventory handle a read of id uses: given, the one
// its caller selected, when it is set, and otherwise the one attached now.
func (source *listingSource) givenHandle(ctx context.Context, id extid.StorageID, given *storage.InventoryHandleRecord) (storage.InventoryHandleRecord, bool, error) {
	if given != nil {
		return *given, true, nil
	}

	return source.inventories.handle(ctx, id)
}

// live serves one page of the Bucket's provider listing. The cursor carries
// swath's page token. A prefix row says nothing about an object at exactly
// its key: that object is the Self of the prefix's own level, which a
// contents row does not show. A Bucket whose live listing is off is refused,
// whatever cursor the request carries, unless the request asks for the live
// listing explicitly. A Bucket of a provider, or with a setting, that this
// binary does not know, and an S3 directory bucket, are refused before the
// provider is asked anything (directoryBucket). A page that
// request.MaxDuration ends is truncated, with no rows.
func (source *listingSource) live(ctx context.Context, bucket storage.BucketRecord, request explore.BucketChildrenRequest, cursor bucketChildrenCursor) (explore.BucketChildrenResult, error) {
	if !bucket.LiveListing && !request.Live {
		return explore.BucketChildrenResult{}, storage.LiveListingOff(request.ID)
	}
	if !bucket.Provider.Known() || bucket.UnreadSettings {
		return explore.BucketChildrenResult{}, storage.ProviderNotListable(request.ID, bucket.Provider)
	}
	if storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
		return explore.BucketChildrenResult{}, directoryBucketRefusal(request.ID, bucket.Provider, bucket.Slug)
	}

	if protocol, _ := storage.ProtocolOf(bucket.Provider); request.Anonymous && !protocol.Anonymous {
		return explore.BucketChildrenResult{}, storage.NoAnonymousReads(protocol)
	}

	lister, err := source.openLive(ctx, bucket, request.Anonymous)
	if err != nil {
		return explore.BucketChildrenResult{}, liveChildrenError(ctx, request.ID, bucket, unloadableCredentials(bucket.Provider, err))
	}
	defer func() { _ = lister.Close() }()

	calls := new(bucketCalls)
	pageCtx, cancel := childrenContext(objfile.WithObserver(ctx, calls), request.MaxDuration)
	defer cancel()
	page, err := lister.Page(pageCtx, listing.PageRequest{
		Prefix: []byte(request.Scope),
		Token:  cursor.ProviderCursor,
		Limit:  request.Limit,
	})
	switch {
	case err != nil && budgetExpired(pageCtx, ctx, request.MaxDuration):
		return explore.BucketChildrenResult{Items: []explore.BucketChild{}, ObservedAt: time.Now().UTC(), Source: storage.EntrySourceLive, Truncated: true}, nil
	case err != nil:
		return explore.BucketChildrenResult{}, liveChildrenError(ctx, request.ID, bucket, err)
	}

	progress := storage.LiveProgress{Phase: "listing", Entries: int64(len(page.Entries)), APICalls: new(calls.count.Load())}
	for _, entry := range page.Entries {
		if entry.Size != nil {
			progress.Bytes += *entry.Size
		}
	}
	storage.ReportLiveProgress(ctx, progress)

	result := explore.BucketChildrenResult{Items: liveBucketChildren(page.Entries, request.Classes), ObservedAt: time.Now().UTC(), Source: storage.EntrySourceLive}
	if page.Next != "" {
		state := cursor
		state.ProviderCursor = page.Next
		next, err := source.encodeCursor(state)
		if err != nil {
			return explore.BucketChildrenResult{}, unavailableChildren()
		}
		result.NextCursor = &next
	}
	return result, nil
}

// BucketObjectPresent checks one exact key in the selected Bucket source.
// A confirmed inventory miss returns explore.ErrNotInInventory.
func (source *listingSource) BucketObjectPresent(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, key string, handle *storage.InventoryHandleRecord, anonymous bool) (bool, error) {
	if handle != nil {
		object, absent, err := source.inventoryBucketObject(ctx, id, bucket, key, *handle, false)
		if absent {
			return false, explore.ErrNotInInventory
		}
		return object.Exact != nil, err
	}
	if !bucket.Provider.Known() || bucket.UnreadSettings || storage.IsDirectoryBucket(bucket.Provider, bucket.Name) {
		return false, unavailableChildren()
	}

	lister, err := source.openLive(ctx, bucket, anonymous)
	if err != nil {
		return false, err
	}
	defer func() { _ = lister.Close() }()

	answer, err := lister.Lookup(ctx, []byte(key))
	return err == nil && exactBucketObject(answer, key), err
}

// exactBucketObject requires the object itself. An Azure hierarchical
// directory is returned as a prefix with a slash appended to the key.
func exactBucketObject(answer listing.LookupResult, key string) bool {
	return answer.State == listing.LookupPresent && answer.Entry != nil &&
		answer.Entry.Kind == listing.KindObject && string(answer.Entry.Key) == key
}

// liveBucketChildren are a live page's rows: an object with its size and
// modification time, and a navigable prefix.
func liveBucketChildren(entries []listing.Entry, split *explore.ClassSplit) []explore.BucketChild {
	items := make([]explore.BucketChild, 0, len(entries))
	for _, entry := range entries {
		child := explore.BucketChild{Path: string(entry.Key), Type: explore.EntryKindObject}
		if entry.Kind == listing.KindPrefix {
			child.Type = explore.EntryKindPrefix
			child.Navigable = true
		} else {
			child.Classes = objectClasses(entry, split)
			child.ExactBytes = entry.Size
			if entry.LastModified != nil {
				modified := entry.LastModified.UTC()
				child.ExactModifiedAt = &modified
			}
		}
		items = append(items, child)
	}
	return items
}

// liveChildrenError maps a failed live page: the caller's cancellation, a
// page token issued for another level, a provider that refused or could
// not be reached (STORAGE_UNREACHABLE with its reason), a level of an
// Azure container that swath's lister does not answer (notListable:
// a level longer than one answer of Azure and out of byte order, or one
// with a blob marked as a directory in an account whose namespace cannot
// be told), else unavailable, which carries no provider detail.
func liveChildrenError(ctx context.Context, id extid.StorageID, bucket storage.BucketRecord, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, listing.ErrInvalidToken) {
		return invalidBucketChildrenCursor()
	}
	var unreachable *storage.BucketUnreachableError
	if errors.As(err, &unreachable) {
		return storage.BucketUnreachable(id, err)
	}
	if failure := bucketUnreachable(bucket.Provider, bucket.PublicEndpoint(), err); failure != nil {
		return storage.BucketUnreachable(id, failure)
	}
	if bucket.Provider == storage.BucketProviderAzure && notListable(err) {
		return storage.LevelNotListable(id, bucket)
	}
	return unavailableChildren()
}

// Swath v0.5.0-rc.4 keeps its S3 client.Error internal. It carries the
// S3 region in both the response diagnostic and the child's outcome. A redirect
// from a Bucket's own endpoint also says to change the endpoint.
// Keep only an unambiguous region token.
var regionAdvice = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}): give (?:that region's --endpoint-url, and )?--s3-region ([a-z0-9][a-z0-9-]{0,62})\)`)

// RedirectRegion is the region a refusal's message says an S3 bucket is
// in, as swath reports a request sent to another region, and "" unless the
// message names one region, once and unambiguously.
func RedirectRegion(message string) string {
	const marker = " (the bucket is in "
	_, advice, ok := strings.Cut(message, marker)
	if !ok || strings.Contains(advice, marker) {
		return ""
	}
	match := regionAdvice.FindStringSubmatch(advice)
	if match == nil || match[1] != match[2] {
		return ""
	}
	return match[1]
}

// directoryBucketRefusal is STORAGE_NOT_LISTABLE for a live read of the
// directory bucket id of provider, shown as shown.
func directoryBucketRefusal(id extid.StorageID, provider storage.BucketProvider, shown string) error {
	return apierr.New(apierr.CodeStorageNotListable, "Varve cannot list "+shown+": it is an S3 directory bucket, which Varve does not read live", map[string]any{
		"storage_id": id.String(),
		"protocol":   storage.ProviderName(provider),
	})
}

// validBucketChildKey reports whether key can name a row beneath scope: valid
// UTF-8 without NUL, strictly inside scope.
func validBucketChildKey(scope, key string) bool {
	return utf8.ValidString(key) && !strings.ContainsRune(key, '\x00') && strings.HasPrefix(key, scope) && key != scope
}

func childrenContext(ctx context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	if duration <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, duration)
}

func budgetExpired(operation, caller context.Context, duration time.Duration) bool {
	return duration > 0 && caller.Err() == nil && operation.Err() != nil
}

// pricingDigest is the keyed digest of the price line a split prices rows
// at, "" for none: a cursor pins it without exposing the Bucket's location.
func (source *listingSource) pricingDigest(split *explore.ClassSplit) string {
	if split == nil || split.Pricing == "" {
		return ""
	}

	mac := hmac.New(sha256.New, source.cursorKey[:])
	_, _ = mac.Write([]byte(split.Pricing))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (source *listingSource) encodeCursor(value bucketChildrenCursor) (string, error) {
	return encodeBucketChildrenCursor(source.cursorKey[:], value)
}

func (source *listingSource) verifyCursor(value bucketChildrenCursor) bool {
	signature, err := base64.RawURLEncoding.DecodeString(value.Signature)
	if err != nil {
		return false
	}
	value.Signature = ""
	payload, err := json.Marshal(value)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, source.cursorKey[:])
	_, _ = mac.Write(payload)
	return hmac.Equal(signature, mac.Sum(nil))
}

func encodeBucketChildrenCursor(cursorKey []byte, value bucketChildrenCursor) (string, error) {
	value.Signature = ""
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, cursorKey)
	_, _ = mac.Write(plain)
	value.Signature = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	plain, err = json.Marshal(value)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(plain), nil
}

func decodeBucketChildrenCursor(value *string) (bucketChildrenCursor, error) {
	if value == nil {
		return bucketChildrenCursor{}, nil
	}
	plain, err := base64.RawURLEncoding.DecodeString(*value)
	if err != nil {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	var result bucketChildrenCursor
	if json.Unmarshal(plain, &result) != nil || result.Version != bucketChildrenCursorVersion || (result.Producer != "live" && result.Producer != "inventory") || result.Bucket == "" || !validChildrenScope(result.Scope) {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	if result.Producer == "" && result.Signature != "" {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	if result.Producer != "" && result.Signature == "" {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	if result.Producer != "inventory" && result.Inventory != "" {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	if result.Producer == "inventory" && (result.Inventory == "" || result.ProviderCursor == "") {
		return bucketChildrenCursor{}, invalidBucketChildrenCursor()
	}
	return result, nil
}

func validChildrenScope(scope string) bool {
	return utf8.ValidString(scope) && !strings.ContainsRune(scope, '\x00') && storagepath.IsKeyPrefix(scope)
}

func unavailableChildren() error {
	return apierr.New(apierr.CodeUnavailable, "bucket children producer is unavailable", nil)
}

func invalidBucketChildrenCursor() error {
	return apierr.New(apierr.CodeInvalidCursor, "invalid bucket children cursor", nil)
}

var _ explore.BucketChildrenSource = (*listingSource)(nil)
