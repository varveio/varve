// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/varveio/swath/reader/listing"
)

// MaxLinkedFiles is how many hard-linked files one scan holds back: the
// limit at which a refresh's tally (swath's package du) stops too. Tests may
// lower it while no usage report scans are running.
var MaxLinkedFiles = 1_000_000

// MultiNameLimitError identifies the input that exceeded the usage report's
// limit on distinct files with several names.
type MultiNameLimitError struct {
	// input is the zero-based position in the mounted inputs, or zero
	// for a single listing.
	input int
}

// Error describes the limit that stopped the scan.
func (MultiNameLimitError) Error() string {
	return "usage report reached its limit on files with several names"
}

// InputIndex returns the position of the listing that reached the limit.
func (err MultiNameLimitError) InputIndex() int {
	return err.input
}

// FileID is a hard-linked file's identity within one listing: its device
// and inode, qualified by the listing when several listings are combined.
type FileID struct {
	listing int
	Device  uint64
	Inode   uint64
}

// Identity is how a refresh's tally (swath's package du) knows a
// Filesystem entry. Counted says it has its space on disk and, unless it
// is a directory, an identity: one link, or several with a device and an
// inode; an entry not counted is in no figure but Kinds, as it is in no
// refresh figure. Linked says a counted entry has several links, and ID
// names its file. A Bucket's object is counted and never linked.
type Identity struct {
	allocation Allocation
	mountRoot  bool
	Counted    bool
	Linked     bool
	ID         FileID
}

// identityOf applies package du's rule to one listing entry.
func identityOf(entry *listing.Entry) Identity {
	if entry.Kind != listing.KindObject && entry.AllocatedBytes == nil {
		return Identity{}
	}
	return identifiedEntry(entry)
}

func identifiedEntry(entry *listing.Entry) Identity {
	switch {
	case entry.Kind == listing.KindObject:
		return Identity{Counted: true}
	case entry.Kind == listing.KindUnknown:
		return Identity{}
	case entry.Kind == listing.KindDir, entry.Kind == listing.KindHardlink:
		return Identity{Counted: true}
	case entry.Links == nil || *entry.Links == 0:
		return Identity{}
	case *entry.Links == 1:
		return Identity{Counted: true}
	case entry.Device == nil || entry.Inode == nil:
		return Identity{}
	}

	return Identity{Counted: true, Linked: true, ID: FileID{Device: *entry.Device, Inode: *entry.Inode}}
}

// figure names one figure a hard-linked file may count in once: its kind,
// one byte, then the label that tells it from the other figures of that
// kind.
type figure byte

const (
	figureScoped           figure = 's'
	figureTotal            figure = 't'
	figureDirect           figure = 'd'
	figureChild            figure = 'c'
	figureChildUndescribed figure = 'C'
	figureNext             figure = 'n'
	figureNextUndescribed  figure = 'N'
	figureOwner            figure = 'o'
	figureInclusive        figure = 'i'
	figureTagValue         figure = 'v'
	figureDescribed        figure = 'D'
	figureType             figure = 'y'
)

// figureKey is one figure's key in linkedFiles and in a tally's overlaps.
func figureKey(kind figure, label []byte) string {
	key := make([]byte, 0, 1+len(label))
	key = append(key, byte(kind))
	return string(append(key, label...))
}

// slotLabel is a registered path's slot as a figure label.
func slotLabel(slot int) []byte {
	return strconv.AppendInt(nil, int64(slot), 10)
}

// tagLabel is one tag key's value as a figure label.
func tagLabel(key, value string) []byte {
	label := append([]byte(key), 0)
	return append(label, value...)
}

// linkedNames holds back the names of hard-linked files while the readers
// hand objects over, shared by every worker, so that they can be counted
// in key order after the merge. It refuses more files than a refresh
// remembers.
type linkedNames struct {
	mu     sync.Mutex
	items  []object
	inodes map[FileID]struct{}
}

// keep copies item, whose key, class and kind are borrowed, and holds it
// back.
func (names *linkedNames) keep(item object) error {
	names.mu.Lock()
	defer names.mu.Unlock()

	if _, remembered := names.inodes[item.identity.ID]; !remembered {
		if len(names.inodes) >= MaxLinkedFiles {
			return MultiNameLimitError{input: max(0, item.identity.ID.listing-1)}
		}
		names.inodes[item.identity.ID] = struct{}{}
	}

	item.key = bytes.Clone(item.key)
	item.class = bytes.Clone(item.class)
	item.kind = bytes.Clone(item.kind)
	names.items = append(names.items, item)
	return nil
}

// inKeyOrder is every name held back, smallest key first, the order a
// refresh reads them in.
func (names *linkedNames) inKeyOrder() []object {
	slices.SortFunc(names.items, func(left, right object) int {
		return bytes.Compare(left.key, right.key)
	})
	return names.items
}

// linkedFiles remembers, for each hard-linked file, the figures that have
// counted it, so that each counts it once, under the first of its names
// to reach it. Only the merged tally uses it, one name at a time.
type linkedFiles map[FileID]map[string]struct{}

// claim reports whether the figure key has yet to count the file id, and
// marks it counted there.
func (files linkedFiles) claim(id FileID, key string) bool {
	figures, remembered := files[id]
	if !remembered {
		figures = map[string]struct{}{}
		files[id] = figures
	}
	if _, done := figures[key]; done {
		return false
	}

	figures[key] = struct{}{}
	return true
}

// ownerPartition removes duplicate claims from own measures. Subtrees still
// count the inode in each directory containing a name, as du -s does.
type ownerPartition struct {
	claims     map[FileID]ownerClaim
	duplicates map[int]Measure
}

type ownerClaim struct {
	slot  int
	depth int
	share Measure
}

// OwnerDepth ranks registered paths by their number of components. The
// registered root outranks an unregistered name, whose depth is zero.
func OwnerDepth(path string) int {
	if path == "" {
		return 1
	}
	return 2 + strings.Count(path, "/")
}

// PreferOwner reports whether a claim wins by depth, then by listing key.
// When claims arrive in key order, both keys can be nil to keep the first tie.
func PreferOwner(depth int, key []byte, previousDepth int, previousKey []byte) bool {
	return depth > previousDepth || (depth == previousDepth && bytes.Compare(key, previousKey) < 0)
}

// claim keeps the most specific registered path. For equally deep paths,
// the first name in listing key order wins.
func (p *ownerPartition) claim(id FileID, slot int, share Measure, rows []Registration) {
	if p.claims == nil {
		p.claims = make(map[FileID]ownerClaim)
		p.duplicates = make(map[int]Measure)
	}
	claim := ownerClaim{slot: slot, share: share}
	if slot != noRegistration {
		claim.depth = OwnerDepth(rows[slot-1].Path)
	}
	previous, seen := p.claims[id]
	if !seen {
		p.claims[id] = claim
		return
	}
	if PreferOwner(claim.depth, nil, previous.depth, nil) {
		p.claims[id] = claim
		claim = previous
	}
	duplicate := p.duplicates[claim.slot]
	duplicate.merge(claim.share)
	p.duplicates[claim.slot] = duplicate
}

func (p ownerPartition) own(slot int, inclusiveOfLinks Measure) Measure {
	inclusiveOfLinks.remove(p.duplicates[slot])
	return inclusiveOfLinks
}
