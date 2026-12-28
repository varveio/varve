// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// filesystemInventoryCursorVersion is the format of a Filesystem inventory
// contents cursor; a cursor of any other version is refused.
const filesystemInventoryCursorVersion = 2

// filesystemInventoryCursor continues a Filesystem's inventory contents: the
// Filesystem, the directory key, the handle's inventory identity, and the
// inventory's page token after the page's last entry. It is signed with the
// source's process key.
type filesystemInventoryCursor struct {
	Version    int    `json:"v"`
	Filesystem string `json:"f"`
	Scope      []byte `json:"s"`
	Inventory  string `json:"d"`
	Token      string `json:"t"`
	Signature  []byte `json:"h,omitempty"`
}

// ListFilesystemInventoryChildren lists one directory of a Filesystem from its
// attached inventory, through its lister's Page under the directory's key:
// every entry of every kind, a directory with the files beneath it, and a
// symlink with its target. The directory's own entry is not a child; a path
// with none is INVALID_PATH, and one the inventory has as another kind
// NOT_A_CONTAINER. Pages, the time budget and failures are as for a
// Bucket's inventory (readInventory), and nothing falls back to the tree.
func (source *listingSource) ListFilesystemInventoryChildren(ctx context.Context, filesystem storage.FilesystemRecord, handle storage.InventoryHandleRecord, request storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	if source == nil || source.cursorErr != nil || request.ID.Type != extid.Filesystem || request.Limit < 1 {
		return storage.FilesystemContentsResult{}, unavailableChildren()
	}
	child, err := storage.InventoryScopeChild(request.ID, handle, request.Scope)
	if err != nil {
		return storage.FilesystemContentsResult{}, err
	}
	scope := []byte(directoryKey(request.Scope))
	identity := inventoryCursorIdentity(handle)
	cursor, err := source.decodeFilesystemCursor(request.Cursor)
	if err != nil {
		return storage.FilesystemContentsResult{}, err
	}
	if request.Cursor != nil && (cursor.Filesystem != request.ID.String() || !bytes.Equal(cursor.Scope, scope) || cursor.Inventory != identity) {
		return storage.FilesystemContentsResult{}, invalidBucketChildrenCursor()
	}
	filesystemSource, err := filesystemRecordInventorySource(filesystem)
	if err != nil {
		return storage.FilesystemContentsResult{}, unavailableChildren()
	}

	result := storage.FilesystemContentsResult{Items: []storage.FilesystemEntry{}, ObservedAt: handle.PublishedAt}
	var page listing.Page
	var excluded bool
	read := func(ctx, limited context.Context, inventory swathsource.Inventory, metadata reader.Metadata, root rootDevice, _ prefixRows) (bool, error) {
		manifest := inventorySourcePrefix(filesystemSource, handle, metadata)
		result.UnreadEntries = unreadEntries(metadata)
		var err error
		if child != "" {
			entry := listing.Entry{Key: []byte(directoryKey(child)), Kind: listing.KindDir}
			if child != handle.ScopePrefix {
				result.Items, err = filesystemEntries(ctx, inventory, []listing.Entry{entry}, nil, false, root)
				return false, err
			}
			entry.Key = translateInventoryKey(handle.ScopePrefix, manifest, entry.Key)
			if len(entry.Key) > 0 {
				found, err := inventory.Lookup(limited, entry.Key)
				if err != nil {
					return false, err
				}
				if found.Entry != nil && found.Entry.Kind == listing.KindDir {
					entry = *found.Entry
				}
			}
			result.Items, err = measuredFilesystemEntries(ctx, limited, inventory, entry.Key, []listing.Entry{entry}, metadata, root, source.limits.linkedFileLimit())
			if err != nil {
				return false, err
			}

			restoreFilesystemEntryKeys(result.Items, manifest, handle.ScopePrefix)
			return false, nil
		}
		if handle.Managed && wholeScope(metadata.Scope) && filesystemSource.kind == "local" {
			metadata = managedRunCoverage(metadata, filesystemSource.root, handle.Location)
		}
		level := translateInventoryKey(handle.ScopePrefix, manifest, scope)
		result.ExcludedBelow = excludesBelow(metadata, level)
		if handle.ScopePrefix == "" {
			result.FolderUnreadEntries = folderUnread(inventory, metadata, level)
		}
		page, err = inventory.Page(limited, listing.PageRequest{Prefix: level, Token: cursor.Token, Limit: request.Limit})
		switch {
		case err != nil && timeLimitEnded(ctx, limited):
			return true, nil
		case err != nil:
			// The directory refusal alone also covers symlinks.
			if errors.Is(err, listing.ErrNotDirectory) {
				exact, lookupErr := inventory.Lookup(limited, translateInventoryKey(handle.ScopePrefix, manifest, []byte(request.Scope)))
				if lookupErr == nil && exact.State == listing.LookupPresent && exact.Entry != nil && exact.Entry.Kind == listing.KindFile {
					return false, storage.NotAFolder()
				}
			}
			return false, err
		}

		mounts := stopsAtMounts(metadata)
		if request.Cursor == nil && len(level) > 0 && request.Scope != handle.ScopePrefix {
			if page.Self == nil && (!storage.IsTreeSchema(metadata.SchemaID) || len(page.Entries) == 0) {
				return false, missingPath()
			}
			if page.Self != nil && mounts {
				issue, err := listedDirectoryIssue(ctx, inventory, *page.Self, root)
				if err != nil {
					return false, err
				}
				if issue != nil {
					excluded, page.Next = *issue != storage.EntryIssueNestedMount, ""
					if *issue == storage.EntryIssueNestedMount {
						result.NestedMountCount = new(int64(1))
					}
					return false, nil
				}
			}
		}
		if request.Cursor == nil && mounts {
			var uncertain bool
			result.NestedMountCount, uncertain, err = listingMounts(limited, inventory, metadata, level, root)
			result.ExcludedBelow = result.ExcludedBelow || uncertain
			if timeLimitEnded(ctx, limited) {
				return true, nil
			}
			if err != nil {
				return false, err
			}
		}
		if request.DeferTotals {
			result.Items, err = filesystemEntries(ctx, inventory, page.Entries, nil, mounts, root)
		} else {
			result.Items, err = measuredFilesystemEntries(ctx, limited, inventory, level, page.Entries, metadata, root, source.limits.linkedFileLimit())
		}
		if err == nil && result.FolderUnreadEntries != nil && *result.FolderUnreadEntries > 0 {
			markPlaces(inventory, level, result.Items)
		}
		restoreFilesystemEntryKeys(result.Items, manifest, handle.ScopePrefix)
		return false, err
	}
	truncated, err := source.readInventoryVersion(ctx, filesystemSource, request.ID, handle, request.MaxDuration, request.OneVersion, read)
	switch {
	case err != nil:
		return storage.FilesystemContentsResult{}, err
	case truncated || excluded:
		result.Truncated = true
		return result, nil
	case page.Next == "":
		if request.Cursor == nil && child == "" {
			total := int64(len(result.Items))
			result.Total = &total
		}
		return result, nil
	}

	state := filesystemInventoryCursor{Version: filesystemInventoryCursorVersion, Filesystem: request.ID.String(), Scope: scope, Inventory: identity, Token: page.Next}
	encoded, err := source.encodeFilesystemCursor(state)
	if err != nil {
		return storage.FilesystemContentsResult{}, unavailableChildren()
	}
	result.NextCursor = &encoded
	return result, nil
}

// restoreFilesystemEntryKeys projects public paths back into the Filesystem.
// Deferred directory totals keep their original keys for the next listing read.
func restoreFilesystemEntryKeys(entries []storage.FilesystemEntry, manifest, recorded string) {
	for index := range entries {
		entries[index].Key = translateInventoryKey(manifest, recorded, entries[index].Key)
	}
}

// TotalFilesystemInventoryDirectories measures the selected directories together,
// so the hard-link allowance belongs to the returned page.
func (source *listingSource) TotalFilesystemInventoryDirectories(ctx context.Context, id extid.StorageID, filesystem storage.FilesystemRecord, handle storage.InventoryHandleRecord, path string, directories []storage.FilesystemInventoryDirectory) ([]storage.FilesystemEntry, error) {
	location, err := filesystemRecordInventorySource(filesystem)
	if err != nil {
		return nil, unavailableChildren()
	}

	var entries []storage.FilesystemEntry
	read := func(ctx, limited context.Context, inventory swathsource.Inventory, metadata reader.Metadata, root rootDevice, _ prefixRows) (bool, error) {
		selected := make([]listing.Entry, len(directories))
		for i, dir := range directories {
			selected[i] = listing.Entry{Key: dir.Key, Kind: listing.KindDir, Device: dir.Device, AllocatedBytes: dir.AllocatedBytes}
		}

		var err error
		manifest := inventorySourcePrefix(location, handle, metadata)
		level := translateInventoryKey(handle.ScopePrefix, manifest, []byte(directoryKey(path)))
		entries, err = measuredFilesystemEntries(ctx, limited, inventory, level, selected, metadata, root, source.limits.linkedFileLimit())
		restoreFilesystemEntryKeys(entries, manifest, handle.ScopePrefix)
		return false, err
	}
	_, err = source.readInventory(ctx, location, id, handle, 0, read)
	return entries, err
}

func measuredFilesystemEntries(ctx, limited context.Context, inventory swathsource.Inventory, scope []byte, entries []listing.Entry, metadata reader.Metadata, root rootDevice, linkedFiles int) ([]storage.FilesystemEntry, error) {
	totals, err := directoryTotals(ctx, limited, inventory, scope, entries, metadata, root, linkedFiles)
	if err != nil {
		return nil, err
	}
	if collectedTier(metadata) == namesTier {
		for _, total := range totals {
			if total != nil && total.Count == 0 {
				total.length = new(int64)
			}
		}
	}
	// An above-scope answer presents the inventory's own root as a child.
	mounts := stopsAtMounts(metadata) && (len(entries) != 1 || !bytes.Equal(entries[0].Key, scope))
	return filesystemEntries(ctx, inventory, entries, totals, mounts, root)
}

// filesystemEntries are a page's entries, each with the length and the
// space on disk the listing recorded, and each directory with its totals
// (directoryTotals), nil when it was not counted. In a device-bounded listing
// a directory on another disk or of unknown device carries its issue instead.
func filesystemEntries(ctx context.Context, lister swathsource.Lister, page []listing.Entry, totals []*directoryTotal, mounts bool, root rootDevice) ([]storage.FilesystemEntry, error) {
	entries := make([]storage.FilesystemEntry, 0, len(page))
	for index, listed := range page {
		entry := storage.FilesystemEntry{Key: listed.Key, Kind: listed.Kind.String(), Size: listed.AllocatedBytes, Length: listed.Size, LastModified: listed.LastModified}
		if listed.LinkTarget != nil {
			target := listed.LinkTarget
			entry.LinkTarget = &target
		}

		var counted *directoryTotal
		if totals != nil {
			counted = totals[index]
		} else if listed.Kind == listing.KindDir {
			entry.Directory = &storage.FilesystemInventoryDirectory{Key: listed.Key, Device: listed.Device, AllocatedBytes: listed.AllocatedBytes}
		}
		if mounts && listed.Kind == listing.KindDir && len(listed.Key) > 0 {
			issue, err := listedDirectoryIssue(ctx, lister, listed, root)
			if err != nil {
				return nil, err
			}
			entry.Issue = issue
			if issue != nil {
				counted, entry.Directory = nil, nil
			}
		}
		if counted != nil && counted.multiNameLimit {
			entry.SubtreeMultiNameLimit = true
		} else if counted != nil {
			entry.Stats = &counted.ListingStats
			entry.SubtreeLength = counted.length
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// stopsAtMounts reports whether a listing stopped at mount points
// (one_file_system): it keeps a mount point's row, with the mounted
// filesystem's device, and lists nothing below it.
func stopsAtMounts(metadata reader.Metadata) bool {
	return metadata.Coverage != nil && slices.ContainsFunc(metadata.Coverage.Filters, isOneFileSystem)
}

// excludesBelow reports whether the listing left out by design an entry
// anywhere under the directory key scope ("" for the root). The coverage
// passed in omits a verified managed run's own output folder.
// An exclusion matches on a directory boundary, so "dir/listing2/" is
// not under "dir/listing/".
func excludesBelow(metadata reader.Metadata, scope []byte) bool {
	if metadata.Coverage == nil {
		return false
	}
	return slices.ContainsFunc(metadata.Coverage.Exclusions, func(excluded string) bool {
		key := strings.TrimSuffix(excluded, "/")
		return key != "" && strings.HasPrefix(key+"/", string(scope))
	})
}

// rootDevice returns the device of a listing's root, which has no entry
// (localfs.InventoryRootDevice), under the caller's context.
type rootDevice func(context.Context) (*uint64, error)

// listedDirectoryIssue distinguishes verified boundaries from missing device evidence.
func listedDirectoryIssue(ctx context.Context, lister swathsource.Lister, dir listing.Entry, root rootDevice) (*storage.EntryIssue, error) {
	parent := parentDirectoryKey(dir.Key)
	if parent == nil {
		device, err := root(ctx)
		return deviceIssue(dir.Device, device), err
	}
	found, err := lister.Lookup(ctx, parent)
	switch {
	case err != nil:
		return nil, err
	case found.State == listing.LookupUnknown && found.Reason != nil:
		return nil, found.Reason
	case found.State != listing.LookupPresent:
		return new(storage.EntryIssueError), nil
	}
	return deviceIssue(dir.Device, found.Entry.Device), nil
}

// deviceIssue classifies a listed directory relative to its holding device.
func deviceIssue(device, parent *uint64) *storage.EntryIssue {

	switch {
	case device == nil || parent == nil:
		return new(storage.EntryIssueError)
	case *device != *parent:
		return new(storage.EntryIssueNestedMount)
	default:
		return nil
	}
}

// sameDevice reports whether two devices are known and the same.
func sameDevice(a, b *uint64) bool {
	return a != nil && b != nil && *a == *b
}

// parentDirectoryKey is the key of the directory holding the directory key
// scope ("a/b/" holds in "a/"), or nil when the root holds it.
func parentDirectoryKey(scope []byte) []byte {
	slash := bytes.LastIndexByte(scope[:len(scope)-1], '/')
	if slash < 0 {
		return nil
	}
	return scope[:slash+1]
}

func (source *listingSource) encodeFilesystemCursor(value filesystemInventoryCursor) (string, error) {
	value.Signature = nil
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, source.cursorKey[:])
	_, _ = mac.Write(plain)
	value.Signature = mac.Sum(nil)
	plain, err = json.Marshal(value)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(plain), nil
}

// decodeFilesystemCursor returns the zero cursor for a first page, and
// refuses a token that is malformed, of another version, signed by another
// key, or without a page token.
func (source *listingSource) decodeFilesystemCursor(value *string) (filesystemInventoryCursor, error) {
	if value == nil {
		return filesystemInventoryCursor{}, nil
	}
	plain, err := base64.RawURLEncoding.DecodeString(*value)
	var cursor filesystemInventoryCursor
	if err != nil || json.Unmarshal(plain, &cursor) != nil || cursor.Version != filesystemInventoryCursorVersion {
		return filesystemInventoryCursor{}, invalidBucketChildrenCursor()
	}
	signature := cursor.Signature
	cursor.Signature = nil
	unsigned, err := json.Marshal(cursor)
	if err != nil {
		return filesystemInventoryCursor{}, invalidBucketChildrenCursor()
	}
	mac := hmac.New(sha256.New, source.cursorKey[:])
	_, _ = mac.Write(unsigned)
	if !hmac.Equal(signature, mac.Sum(nil)) || cursor.Token == "" {
		return filesystemInventoryCursor{}, invalidBucketChildrenCursor()
	}
	return cursor, nil
}

var _ explore.FilesystemInventoryChildrenSource = (*listingSource)(nil)

// directoryKey is the key of the directory row a Filesystem path names: ""
// for the root, which has no row.
func directoryKey(path string) string {
	if path == "" {
		return ""
	}
	return path + "/"
}
