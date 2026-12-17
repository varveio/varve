// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// EntrySort is what a level's entries are ordered by.
type EntrySort string

const (
	// EntrySortName orders by the bytes of the entries' names.
	EntrySortName EntrySort = "name"
	// EntrySortKind orders by EntryKind, in the order of its constants.
	EntrySortKind EntrySort = "kind"
	// EntrySortFileSize orders by length: the entry's of a file or
	// object, the subtree's of any other kind.
	EntrySortFileSize EntrySort = "file_size"
	// EntrySortFiles orders by files: 1 for a file or object, the
	// subtree's count for any other kind.
	EntrySortFiles EntrySort = "files"
	// EntrySortModified orders by the time of the entry of a file or
	// object, and of the subtree of any other kind.
	EntrySortModified EntrySort = "modified"
	// EntrySortRegistered orders by registration time.
	EntrySortRegistered EntrySort = "registered"
	// EntrySortIssue orders by the contract's entry issue order.
	EntrySortIssue EntrySort = "issue"
	// EntrySortOnDisk orders by space on disk; a Bucket's entries
	// take none and have no value.
	EntrySortOnDisk EntrySort = "on_disk"
	// EntrySortSize orders by the figure an entry is shown by: space
	// on disk in a Filesystem, and length in a Bucket.
	EntrySortSize EntrySort = "size"
	// EntrySortTags orders by effective tag pairs.
	EntrySortTags EntrySort = "tags"
)

var entryKindOrder = map[EntryKind]int64{
	EntryKindFile:            0,
	EntryKindDirectory:       1,
	EntryKindSymlink:         2,
	EntryKindOther:           3,
	EntryKindObject:          4,
	EntryKindPrefix:          5,
	EntryKindObjectAndPrefix: 6,
}

// entrySortKey is where an entry stands in one sort: its value in the
// field, nil when it has none, and its name, which orders equal values. A
// time is kept whole, so that every time a listing admits orders and
// travels in a cursor at its full value.
type entrySortKey struct {
	Value *int64        `json:"v,omitempty"`
	At    *time.Time    `json:"t,omitempty"`
	Tags  []TagSortPair `json:"g,omitempty"`
	Name  []byte        `json:"n"`
}

func sortKey(entry Entry, field EntrySort) entrySortKey {
	key := entrySortKey{Name: entry.Name}
	single := entry.Kind == EntryKindFile || entry.Kind == EntryKindObject

	switch field {
	case EntrySortRegistered:
		if entry.Registration != nil {
			key.At = &entry.Registration.RegisteredAt
		}
	case EntrySortIssue:
		if entry.Issue != nil {
			if order, ok := entryIssueOrder[*entry.Issue]; ok {
				key.Value = &order
			}
		}
	case EntrySortSize:
		if entry.Kind == EntryKindObject || entry.Kind == EntryKindPrefix || entry.Kind == EntryKindObjectAndPrefix {
			return sortKey(entry, EntrySortFileSize)
		}
		return sortKey(entry, EntrySortOnDisk)
	case EntrySortOnDisk:
		if single && entry.Exact != nil {
			key.Value = entry.Exact.AllocatedBytes
		} else if !single && entry.Subtree != nil {
			key.Value = entry.Subtree.AllocatedBytes
		}
	case EntrySortKind:
		order := entryKindOrder[entry.Kind]
		key.Value = &order
	case EntrySortFileSize:
		if single && entry.Exact != nil {
			key.Value = entry.Exact.SizeBytes
		} else if !single && entry.Subtree != nil {
			key.Value = entry.Subtree.SizeBytes
		}
	case EntrySortFiles:
		if single {
			one := int64(1)
			key.Value = &one
		} else if entry.Subtree != nil {
			files := entry.Subtree.Files
			key.Value = &files
		}
	case EntrySortModified:
		if single && entry.Exact != nil {
			key.At = entry.Exact.ModifiedAt
		} else if !single && entry.Subtree != nil {
			key.At = entry.Subtree.ModifiedAt
		}
	}

	return key
}

// compareSortKeys orders two keys of one sort: by value in the direction
// asked, a key with no value after every key with one in either direction,
// and equal values by name, ascending in either direction. A sort by name
// has no value, so its names follow the direction.
func compareSortKeys(left, right entrySortKey, field EntrySort, descending bool) int {
	if field == EntrySortName {
		return directed(bytes.Compare(left.Name, right.Name), descending)
	}

	leftHas, rightHas := left.Value != nil || left.At != nil || len(left.Tags) != 0, right.Value != nil || right.At != nil || len(right.Tags) != 0
	switch {
	case leftHas && rightHas:
		if order := compareValues(left, right); order != 0 {
			return directed(order, descending)
		}
	case leftHas:
		return -1
	case rightHas:
		return 1
	}

	return bytes.Compare(left.Name, right.Name)
}

// compareValues compares the values of two keys of one sort, both set.
func compareValues(left, right entrySortKey) int {
	if len(left.Tags) != 0 && len(right.Tags) != 0 {
		return compareTagSortPairs(left.Tags, right.Tags)
	}
	if left.At != nil && right.At != nil {
		return left.At.Compare(*right.At)
	}
	if left.Value != nil && right.Value != nil {
		return cmp.Compare(*left.Value, *right.Value)
	}

	// Keys of one sort hold the same kind of value; a cursor that mixes
	// them was refused before any comparison, so this is unreachable.
	return 0
}

func directed(order int, descending bool) int {
	if descending {
		return -order
	}

	return order
}

var entryIssueOrder = map[EntryIssue]int64{
	EntryIssueNestedMount:    0,
	"permission_denied":      1,
	"changed_during_listing": 2,
	"io_error":               3,
	EntryIssueError:          4,
}

// TagSortPair is one effective key and value used in a listing sort.
type TagSortPair struct {
	Key   string `json:"k"`
	Value string `json:"v"`
}

// TagSortIndex groups direct tags by address for effective tag lookups.
type TagSortIndex map[string]map[string]string

// IndexSortTags indexes the direct tags of one storage.
func IndexSortTags(tags []TagRecord) TagSortIndex {
	index := make(TagSortIndex)
	for _, tag := range tags {
		if index[tag.Path] == nil {
			index[tag.Path] = make(map[string]string)
		}
		index[tag.Path][tag.Key] = tag.Value
	}
	return index
}

// Effective returns the effective pairs in byte order by key.
func (index TagSortIndex) Effective(id extid.StorageID, path string) []TagSortPair {
	effective := make(map[string]string)
	for _, ancestor := range PathAndAbove(id, path) {
		for key, value := range index[ancestor] {
			if _, seen := effective[key]; !seen {
				effective[key] = value
			}
		}
	}
	var pairs []TagSortPair
	for _, key := range slices.Sorted(maps.Keys(effective)) {
		pairs = append(pairs, TagSortPair{Key: key, Value: effective[key]})
	}
	return pairs
}

func compareTagSortPairs(left, right []TagSortPair) int {
	return slices.CompareFunc(left, right, func(left, right TagSortPair) int {
		if order := cmp.Compare(left.Key, right.Key); order != 0 {
			return order
		}
		return cmp.Compare(left.Value, right.Value)
	})
}

type orderedEntry struct {
	entry Entry
	key   entrySortKey
}

func sortEntries(entries []Entry, id extid.StorageID, field EntrySort, descending bool, tags TagSortIndex) []orderedEntry {
	ordered := make([]orderedEntry, len(entries))
	for i, entry := range entries {
		key := sortKey(entry, field)
		if field == EntrySortTags && entry.Path != nil {
			key.Tags = tags.Effective(id, *entry.Path)
		}
		ordered[i] = orderedEntry{entry: entry, key: key}
	}
	slices.SortStableFunc(ordered, func(left, right orderedEntry) int {
		return compareSortKeys(left.key, right.key, field, descending)
	})
	return ordered
}

// entryCursor continues a listing after the last entry of a page. It is
// valid only with the request that issued it, and continues with the
// source and, for an inventory, the inventory that served that page.
// Nothing in it is trusted: a cursor that does not match its request, or
// whose inventory is no longer in use at the version it was issued from,
// is INVALID_CURSOR, and its position only seeks within the level. The
// request's limit and live budget are kept as the request took effect.
type entryCursor struct {
	Pricing     string        `json:"c,omitempty"`
	Storage     string        `json:"s"`
	Path        string        `json:"p"`
	Sort        EntrySort     `json:"o"`
	Descending  bool          `json:"d,omitempty"`
	Limit       int           `json:"l"`
	MaxDuration time.Duration `json:"m,omitempty"`
	Source      EntrySource   `json:"r"`
	Automatic   bool          `json:"u,omitempty"`
	Inventory   string        `json:"i,omitempty"`
	Version     string        `json:"v,omitempty"`
	After       entrySortKey  `json:"a"`

	// Token continues a page of a Bucket level read in name order from its
	// inventory (bucketNamePage): the Bucket reader's own cursor, which it
	// checks. Empty for every other listing.
	Token string `json:"k,omitempty"`

	Placement *BucketLocation `json:"placement,omitempty"`
}

type entryContinuation struct {
	placement *BucketLocation
	after     *entrySortKey
	pricing   string
	token     string
}

func (position *entryContinuation) usePricing(cost *storageCost) error {
	pricing := cost.identity()
	if position.after != nil && position.pricing != pricing {
		return invalidEntryCursor()
	}
	position.pricing = pricing
	return nil
}

// entryPosition reads a request's cursor and chooses its source. A first
// page has no position.
func entryPosition(id extid.StorageID, path string, request EntriesRequest, handle *InventoryHandleRecord) (entryContinuation, EntrySource, error) {
	if request.Cursor == nil {
		source, err := entrySource(id, request.Source, handle)
		return entryContinuation{}, source, err
	}

	cursor, err := decodeEntryCursor(*request.Cursor, request.cursorKey(), request.publicCursorKey != nil)
	if err != nil {
		return entryContinuation{}, "", err
	}
	matches := cursor.Storage == cmp.Or(request.cursorURI, id.String()) &&
		cursor.Path == path &&
		cursor.Sort == request.Sort &&
		cursor.Descending == request.Descending &&
		cursor.Limit == request.Limit &&
		cursor.MaxDuration == request.MaxDuration &&
		cursor.Automatic == request.IncludeAutomatic &&
		(request.Source == nil || *request.Source == cursor.Source)
	if !matches || !validPosition(cursor.After, request.Sort) || (cursor.Source != EntrySourceLive && cursor.Source != EntrySourceInventory) {
		return entryContinuation{}, "", invalidEntryCursor()
	}
	if cursor.Source == EntrySourceInventory && (handle == nil || inventoryIdentity(handle) != cursor.Inventory || handle.ManifestSHA256 != cursor.Version) {
		return entryContinuation{}, "", invalidEntryCursor()
	}

	return entryContinuation{after: &cursor.After, pricing: cursor.Pricing, placement: cursor.Placement, token: cursor.Token}, cursor.Source, nil
}

// validPosition reports whether a cursor's position holds what a key of the
// sort holds alongside the name.
func validPosition(after entrySortKey, field EntrySort) bool {
	switch field {
	case EntrySortName:
		return after.Value == nil && after.At == nil && len(after.Tags) == 0
	case EntrySortModified, EntrySortRegistered:
		return after.Value == nil && len(after.Tags) == 0
	case EntrySortTags:
		return after.Value == nil && after.At == nil
	default:
		return after.At == nil && len(after.Tags) == 0
	}
}

// cutPage is the page of a sorted level after position, and the cursor
// that continues it, nil on the last page.
func cutPage(entries []orderedEntry, position entryContinuation, request EntriesRequest, id extid.StorageID, path string, source EntrySource, handle *InventoryHandleRecord) ([]Entry, *string, error) {
	start := 0
	if position.after != nil {
		start, _ = slices.BinarySearchFunc(entries, *position.after, func(entry orderedEntry, after entrySortKey) int {
			if compareSortKeys(entry.key, after, request.Sort, request.Descending) <= 0 {
				return -1
			}
			return 1
		})
	}
	end := min(start+request.Limit, len(entries))
	items := make([]Entry, end-start)
	for i, entry := range entries[start:end] {
		items[i] = entry.entry
	}
	if end == len(entries) {
		return items, nil, nil
	}

	next, err := encodeEntryCursor(entries[end-1].key, "", position, request, id, path, source, handle)
	if err != nil {
		return nil, nil, err
	}
	return items, &next, nil
}

// encodeEntryCursor is the cursor that continues a page of the request
// after the entry at after, with the Bucket reader's token when there is
// one.
func encodeEntryCursor(after entrySortKey, token string, position entryContinuation, request EntriesRequest, id extid.StorageID, path string, source EntrySource, handle *InventoryHandleRecord) (string, error) {
	cursor := entryCursor{
		Placement:   position.placement,
		Pricing:     position.pricing,
		Storage:     cmp.Or(request.cursorURI, id.String()),
		Path:        path,
		Sort:        request.Sort,
		Descending:  request.Descending,
		Limit:       request.Limit,
		MaxDuration: request.MaxDuration,
		Source:      source,
		Automatic:   request.IncludeAutomatic,
		After:       after,
		Token:       token,
	}
	if source == EntrySourceInventory {
		cursor.Inventory, cursor.Version = inventoryIdentity(handle), handle.ManifestSHA256
	}
	encoded, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	if key := request.cursorKey(); key != nil {
		encoded = append(encoded, cursorMAC(key, encoded)...)
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

// cursorKey is the key a cursor of request is authenticated with: a
// public Bucket's, whose transient placement selects a provider endpoint
// or rate card, or else the service's, so that no member of a cursor, its
// request binding included, can be edited and used again.
func (request EntriesRequest) cursorKey() []byte {
	if request.publicCursorKey != nil {
		return request.publicCursorKey
	}
	return request.entryCursorKey
}

// cursorMAC authenticates a cursor's payload, the request identity and
// position with any placement, before it is used again.
func cursorMAC(key, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(payload)
	return mac.Sum(nil)
}

func decodeEntryCursor(raw string, key []byte, public bool) (entryCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return entryCursor{}, invalidEntryCursor()
	}
	if key != nil {
		n := len(decoded) - sha256.Size
		if n < 0 || !hmac.Equal(decoded[n:], cursorMAC(key, decoded[:n])) {
			return entryCursor{}, invalidEntryCursor()
		}
		decoded = decoded[:n]
	}
	var cursor entryCursor
	if err := json.Unmarshal(decoded, &cursor); err != nil || (cursor.Placement != nil) != public {
		return entryCursor{}, invalidEntryCursor()
	}

	return cursor, nil
}

// inventoryIdentity names the inventory a handle reads, as a cursor keeps
// it: its ID when it has one, else its manifest.
func inventoryIdentity(handle *InventoryHandleRecord) string {
	if handle.InventoryID != nil {
		return extid.ID{Type: extid.Inventory, Payload: *handle.InventoryID}.String()
	}

	return handle.ManifestSHA256
}

func invalidEntryCursor() error {
	return apierr.New(apierr.CodeInvalidCursor, "the cursor is not one this request issued", nil)
}
