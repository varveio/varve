// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/objprice"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/usage"
)

// OwnContentsTag is the tag Varve writes on the db and inventories folders
// of its home. A request may not set it, so the folder that holds a row
// carrying it is Varve's home, and every row at or under that folder is
// one of Varve's own paths.
const OwnContentsTag = contentsTag

// CheckReadKey refuses a key a request reads or filters by when it is
// outside the key grammar. Reading a key that begins varve. is allowed.
func CheckReadKey(key string) error {
	if !keyGrammar.MatchString(key) || len(key) > MaxKeyLength {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is not a key: a key is at most %d lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`, key, MaxKeyLength), map[string]any{
			"key":    key,
			"reason": "grammar",
		})
	}

	return nil
}

// PathAndAbove is path and every path above it in its storage, nearest
// first and the root last, by the above rule of the storage's kind.
func PathAndAbove(id extid.StorageID, path string) []string {
	return ancestorPathList(id.Owner(), path)
}

// GroupInventory is a Bucket's inventory in use, as grouping reads it from
// the record in the query's snapshot: its handle, the Bucket's pricing
// settings, and the stored own totals of every matching path, by path
// (inventory analyze, AnalyzeInventory), nil when they are not counted for the
// inventory in use and the paths registered now. Pricing is the rate card
// they are priced by (PriceGroupFigures). Own are those of the members of
// every group, the summary's and each unfiltered key's, and of the paths
// inside them: a path's own totals are the same in every group that
// counts it (MembersOf).
//
// A Filesystem's inventory in use has no stored totals: grouping reads
// it (Service.ReadGroupInventories), which partitions it among Paths, the
// paths registered in the query's snapshot, every possible owner of a
// file, and gives Own the figures of Matches, the members and the paths
// inside them, through Binding.
//
// Holders are, of a Bucket whose figures are counted, the matching paths
// that have no own totals, each with the nearest registered path above
// it that has them (GroupOwn.Holder).
type GroupInventory struct {
	Handle  InventoryHandleRecord
	Binding RefreshBinding
	Paths   []string
	Matches []string
	Bucket  *BucketRecord
	Pricing *objprice.Prices
	Own     map[string]*GroupOwn
	Holders map[string]string
}

// GroupOwn is one registered path's stored own totals: the objects it is
// the nearest registered path of. Truncated says the listing they were
// counted from left something out, Observed is the end of that listing,
// Classes their split by storage class with the minimum each was counted
// at, and Listed says the listing has an object or file at or below the
// path.
// Uncounted is a path of a Bucket whose stored totals are not counted
// for the inventory in use and the paths registered now, or whose
// registration could not count its own, which adds nothing. Holder is,
// for the second, the nearest registered path above it that has own
// totals, whose own files hold its files; nil for the first.
type GroupOwn struct {
	SummaryMeasure
	Modified  *time.Time
	Truncated bool
	Observed  *time.Time
	Classes   []usage.OwnClass
	Listed    bool
	Uncounted bool
	Holder    *string
	// OutsideScope keeps the listing time for the partition exceptions
	// while recording that the listing of a Filesystem contributes no
	// figure for this path.
	OutsideScope bool
	// KnownAllocatedBytes is the space on disk of the entries that have
	// it, kept when AllocatedBytes is nil because one entry lacks it. A
	// group ranks the path by it.
	KnownAllocatedBytes int64
	cost                *objprice.Estimate
	// atMinimum counts the priced objects of cost billed at their class's
	// least size.
	atMinimum int64
}

// MembersOf are members, those of the group of key, "" for the summary:
// a path inside a match counts in the group of the set it is inside
// alone, the set of key when it is an unfiltered key
// (PathQueryResult.GroupUnfilteredKeys) and the summary's otherwise, and
// adds nothing in another.
func MembersOf(result PathQueryResult, key string, members []GroupMember) []GroupMember {
	set := ""
	if slices.Contains(result.GroupUnfilteredKeys, key) {
		set = key
	}
	own := slices.Clone(members)
	for index, member := range own {
		if member.Inside && !slices.Contains(member.InsideOf, set) {
			own[index].Own = &GroupOwn{Uncounted: true}
		}
	}
	return own
}

type groupInventoryReader interface {
	ReadGroupOwn(context.Context, extid.StorageID, GroupInventory) (map[string]*GroupOwn, error)
}

// ReadGroupInventories reads the inventory in use of each Filesystem of
// the result into the own totals of its members and the paths inside
// them (GroupInventory.Own), each read after admit, when not nil, lets it
// in. A listing it cannot read fails the query (readGroupOwn). A Bucket's
// are already read from the record.
func (s *Service) ReadGroupInventories(ctx context.Context, result PathQueryResult, admit Admit) error {
	for id, selection := range result.InventoryInUse {
		if id.Type != extid.Filesystem {
			continue
		}
		if s == nil {
			return apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		reader, ok := s.bucketSource.(groupInventoryReader)
		if !ok {
			return apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
		}
		if selection.Handle.Location == "" {
			return inventoryNotUsable(id, *selection.Handle.InventoryID)
		}
		own, err := readGroupOwn(ctx, reader, id, selection, admit)
		if err != nil {
			return err
		}
		selection.Own = own
		result.InventoryInUse[id] = selection
	}
	return nil
}

// readGroupOwn reads the inventory in use of the Filesystem id for
// selection, after admit, when not nil, lets it in. A read the caller
// ended answers ctx's error, and one the admitted context ended, at the
// server's limit of a read, that context's cause, as ResolvePath does. A
// fault, a refusal of a read-only server, UNAVAILABLE and the limit on
// files with several names are answered as they are; any other failure
// refuses the inventory as unreadable, or for its index limit
// (inventoryUnreadable).
func readGroupOwn(ctx context.Context, reader groupInventoryReader, id extid.StorageID, selection GroupInventory, admit Admit) (map[string]*GroupOwn, error) {
	read := ctx
	if admit != nil {
		admitted, leave, err := admit(ctx)
		if err != nil {
			return nil, err
		}
		defer leave()
		read = admitted
	}
	own, err := reader.ReadGroupOwn(read, id, selection)
	if err == nil {
		return own, nil
	}

	var reported *apierr.Error
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case read.Err() != nil:
		return nil, context.Cause(read)
	case errors.As(err, &reported) && (reported.Code() == apierr.CodeInternal || reported.Code() == apierr.CodeReadOnly || reported.Code() == apierr.CodeUnavailable ||
		(reported.Code() == apierr.CodeInventoryNotUsable && reported.Details()["reason"] == "multi_name_limit")):
		return nil, err
	}
	return nil, inventoryUnreadable(id, *selection.Handle.InventoryID, err)
}

// PriceGroupFigures gives each matching member of a Bucket with an
// inventory in use its stored own totals, priced by the Bucket's rate
// card, or marks it uncounted where they are not counted: as a usage
// report does, it takes figures counted at a class minimum other than the
// rate card's as not counted. It reads no inventory.
func PriceGroupFigures(result PathQueryResult) error {
	for id, selection := range result.InventoryInUse {
		if selection.Bucket == nil {
			continue
		}
		cost, err := bucketStorageCost(*selection.Bucket)
		if err != nil {
			return apierr.Wrap(apierr.CodeUnavailable, "could not read the rate card for grouped paths", nil, err)
		}
		if cost == nil {
			cost = &storageCost{}
		}
		selection.Pricing = cost.prices
		if !cost.countedAt(selection.Own) {
			selection.Own = nil
		}
		result.InventoryInUse[id] = selection
		if err := cost.priceGroupOwn(selection.Own); err != nil {
			return err
		}
	}
	for i := range result.GroupMembers {
		m := &result.GroupMembers[i]
		selection, read := result.InventoryInUse[m.StorageID]
		if !read {
			continue
		}
		m.InventoryID = selection.Handle.InventoryID
		m.Own = selection.Own[m.Path]
		if m.Own == nil {
			m.Own = &GroupOwn{Uncounted: true}
			if holder, held := selection.Holders[m.Path]; held && selection.Own != nil {
				m.Own.Holder = &holder
			}
		}
	}
	return nil
}

// countedAt reports whether every class of own was counted at the minimum
// the rate card has for it now.
func (cost *storageCost) countedAt(own map[string]*GroupOwn) bool {
	minimums := cost.prices.ClassMinimums()
	for _, figure := range own {
		for _, class := range figure.Classes {
			if class.Minimum != minimums[class.Label] {
				return false
			}
		}
	}
	return true
}

// priceGroupOwn prices each registration's own objects before group keys
// combine those figures, which were counted at the rate card's class
// minimums (countedAt). Objects of unknown length contribute no amount.
func (cost *storageCost) priceGroupOwn(own map[string]*GroupOwn) error {
	for _, figure := range own {
		classes := make([]usage.ClassGroup, 0, len(figure.Classes))
		for _, class := range figure.Classes {
			sized := class.ClassGroup
			sized.Objects -= sized.Unsized
			sized.Unsized = 0
			if sized.Objects > 0 {
				classes = append(classes, sized)
			}
		}

		sum, atMinimum := cost.sumClasses(classes)
		if figure.UnsizedFiles > 0 {
			if len(classes) == 0 {
				sum = objprice.Estimate{}
			}
			sum = sum.Plus(objprice.Unsized(figure.UnsizedFiles))
		}
		if sum.Overflow {
			return groupCostOverflow()
		}

		figure.cost = &sum
		figure.atMinimum = atMinimum
	}

	return nil
}

// GroupMember is one matching registered path as grouping reads it, with
// its effective value of each group key, nil for none, in the order of the
// query's keys.
type GroupMember struct {
	StorageID    extid.StorageID
	Path         string
	RegisteredAt time.Time
	Observation  *ObservationRecord
	Own          *GroupOwn
	Values       []*string
	// Attributes are its values of the query's attribute keys, in their
	// order: a float64, string or bool, nil for a key it does not carry.
	Attributes []any

	// InventoryID is the inventory Own was read from, nil when it was read
	// from none.
	InventoryID *extid.Payload
	// Unlisted is a path the list does not show: it adds its figures as
	// any member does, and is counted as no path, in no count of paths
	// (PathCounts).
	Unlisted bool
	// Inside is a registered path the filter does not match, inside one
	// it does, on the partition basis: it adds its own totals, which it
	// has from the inventory in use, under its own values of the keys, and
	// is Unlisted, with no attributes and nothing to add otherwise.
	// InsideOf are the sets it is inside, by key, "" the summary's: in the
	// group of any other it adds nothing.
	Inside   bool
	InsideOf []string
	// Deferred is an automatic registration the list shows whose objects
	// count where the manual registration above it counts them: it counts
	// as a path and adds nothing, and is inside a match, as a member of
	// its own, when that registration's objects count in one.
	Deferred bool
	// Automatic is an automatic registration: the count that made it read
	// what the inventory holds there, so that the inventory is never
	// silent on it (unlistedSinceInventory). AsFolder is one a query that
	// leaves them out takes as a folder that is not registered: it adds
	// the own totals it has, where they count, and counts in no count of
	// paths (PathCounts).
	Automatic bool
	AsFolder  bool
}

// GroupSort is what a group's values are ordered by, largest first.
type GroupSort string

const (
	// GroupSortShownBytes orders values by the figures their paths are
	// shown by, added up: space on disk for a Filesystem's path and length
	// for a Bucket's, the known part of each.
	GroupSortShownBytes GroupSort = "shown_bytes"
	// GroupSortAllocatedBytes orders values by their space on disk added
	// up, null for a value with a path whose space on disk is not known.
	GroupSortAllocatedBytes GroupSort = "allocated_bytes"
	// GroupSortSizeBytes orders values by the sum of lengths added up.
	GroupSortSizeBytes GroupSort = "size_bytes"
	// GroupSortFileCount orders values by the files added up.
	GroupSortFileCount GroupSort = "file_count"
	// GroupSortPathCount orders values by their matching paths.
	GroupSortPathCount GroupSort = "path_count"
)

// PathGroup is the matching paths grouped by one key's effective value
// by its storage's rule. Storages are those with a matching path, in ID
// order, TotalValues counts the null value too, and Values holds at most
// the limit asked for.
type PathGroup struct {
	Storages    []extid.StorageID
	Overlaps    bool
	TotalValues int64
	Values      []PathGroupValue
}

// PathGroupValue is one value of a grouped key and what its paths add.
// FileCount, SizeBytes, AllocatedBytes and the times are nil when no path
// adds a figure, never zero. SizeBytes and AllocatedBytes sum the known
// values of what the paths add, nil when none is known, and LeftOut counts
// what they leave out (api/v1/spec/api/schemas/Measure.md, "A sum of what is known").
type PathGroupValue struct {
	Cost objprice.Estimate
	// ObjectsAtMinimum counts the priced objects of Cost billed at their
	// class's least size, over the paths that added an amount.
	ObjectsAtMinimum int64
	Value            *string
	PathCount        int64
	// MemberCount counts every member that added, PathCount those the
	// list shows (GroupMember.Unlisted).
	MemberCount      int64
	FileCount        *int64
	SizeBytes        *int64
	AllocatedBytes   *int64
	LastModifiedAt   *time.Time
	OldestObservedAt *time.Time
	NewestObservedAt *time.Time
	LeftOut
	PathCounts
	// Attributes are the figures of the query's attribute keys, in their
	// order; nil when it names none.
	Attributes []AttributeFigures

	// shownBytes is what GroupSortShownBytes orders by: the known part
	// of the figure each adding path is shown by, added up.
	shownBytes int64
}

// PathCounts count the paths of a value whose figures are not whole,
// listed or not. SizeUnknownCount counts the paths with no figure to add,
// and AllocationUnknownCount those and the listed paths in a Bucket that
// add, which has no space on disk. Of the paths with no figure to add,
// UnobservedCount counts those never refreshed: on the partition rule,
// registered after the inventory's listing ended, of which it lists
// nothing; WithoutStoredTotalsCount those with no stored totals whose files no
// path of the answer adds, and TotalsInAncestorCount those with no stored
// totals of their own whose files the nearest registered path above them
// adds (GroupOwn.Holder).
type PathCounts struct {
	CostUnknownCount         int64
	SizeUnknownCount         int64
	AllocationUnknownCount   int64
	UnobservedCount          int64
	WithoutStoredTotalsCount int64
	TotalsInAncestorCount    int64
	TruncatedCount           int64
}

// GroupPaths groups members by their value of the key at keyIndex
// using inventory ownership where available. Under the subtree rule, a
// measurement adds only when no path above it has a measurement for the
// same value. Overlaps is true when a path that adds is above a path that
// adds to another value. Values are ordered by order, then by value in byte
// order with the null value last, and cut to limit.
func GroupPaths(members []GroupMember, keyIndex int, order GroupSort, limit int) (PathGroup, error) {
	index := indexMembers(members)
	figures := make([]*subtreeFigure, len(members))
	for at, member := range members {
		if member.Own == nil && !member.Deferred {
			figures[at] = figureOf(member.Observation)
		}
	}

	adds := make([]bool, len(members))
	for at, figure := range figures {
		adds[at] = figure != nil && outermost(index, members, figures, at, keyIndex)
	}

	group := PathGroup{Storages: memberStorages(members)}
	values := map[string]*PathGroupValue{}
	var untagged *PathGroupValue
	for at, member := range members {
		if !member.counts() {
			continue
		}
		value := member.Values[keyIndex]
		total := untagged
		if value != nil {
			total = values[*value]
		}
		if total == nil {
			total = &PathGroupValue{Value: value}
			if value == nil {
				untagged = total
			} else {
				values[*value] = total
			}
		}
		if member.Deferred {
			total.PathCount++
			continue
		}
		var figure *subtreeFigure
		if adds[at] {
			figure = figures[at]
		}
		if err := total.add(member, figure, holderAdds(index, members, at)); err != nil {
			return PathGroup{}, err
		}
		// A path inside a match carries no value of any key.
		total.addAttributes(member.Attributes)
		if adds[at] && !group.Overlaps {
			group.Overlaps = overlapsAbove(index, members, adds, at, keyIndex)
		}
	}

	for _, value := range values {
		group.Values = append(group.Values, *value)
	}
	if untagged != nil {
		group.Values = append(group.Values, *untagged)
	}
	sortGroupValues(group.Values, order)
	group.TotalValues = int64(len(group.Values))
	if len(group.Values) > limit {
		group.Values = group.Values[:limit]
	}
	if group.Values == nil {
		group.Values = []PathGroupValue{}
	}

	return group, nil
}

// SummarizePaths is the figures of every member together, by the rules
// of one value of GroupPaths whatever the members' values: each object
// once, and each member's attributes once. It is a group of that one
// value, with the members' storages. attributeKeys is how many
// attribute keys the members carry, so the figures of no member have
// them too.
func SummarizePaths(members []GroupMember, attributeKeys int) (PathGroup, error) {
	whole := make([]GroupMember, len(members))
	for at, member := range members {
		member.Values = []*string{nil}
		whole[at] = member
	}
	group, err := GroupPaths(whole, 0, GroupSortPathCount, 1)
	if err != nil {
		return PathGroup{}, err
	}
	if len(group.Values) == 0 {
		group.Values = []PathGroupValue{{Attributes: make([]AttributeFigures, attributeKeys)}}
	}

	return group, nil
}

// memberIndex finds a member by its storage and path.
type memberIndex map[extid.StorageID]map[string]int

func indexMembers(members []GroupMember) memberIndex {
	index := memberIndex{}
	for at, member := range members {
		if index[member.StorageID] == nil {
			index[member.StorageID] = map[string]int{}
		}
		index[member.StorageID][member.Path] = at
	}

	return index
}

// above lists the members above members[at], nearest first.
func (index memberIndex) above(members []GroupMember, at int) []int {
	member := members[at]
	paths := PathAndAbove(member.StorageID, member.Path)[1:]
	found := []int{}
	for _, path := range paths {
		if other, ok := index[member.StorageID][path]; ok {
			found = append(found, other)
		}
	}

	return found
}

func outermost(index memberIndex, members []GroupMember, figures []*subtreeFigure, at, keyIndex int) bool {
	for _, other := range index.above(members, at) {
		if figures[other] != nil && sameValue(members[other].Values[keyIndex], members[at].Values[keyIndex]) {
			return false
		}
	}

	return true
}

func overlapsAbove(index memberIndex, members []GroupMember, adds []bool, at, keyIndex int) bool {
	for _, other := range index.above(members, at) {
		if adds[other] && !sameValue(members[other].Values[keyIndex], members[at].Values[keyIndex]) {
			return true
		}
	}

	return false
}

// holderAdds reports whether the files of members[at], a path of a Bucket
// with no own totals of its own, are added in the group by the
// registered path above it that holds them (GroupOwn.Holder): a member
// that counts there and adds its own totals (ownFigureOf).
func holderAdds(index memberIndex, members []GroupMember, at int) bool {
	member := members[at]
	if member.Own == nil || !member.Own.Uncounted || member.Own.Holder == nil {
		return false
	}
	other, ok := index[member.StorageID][*member.Own.Holder]
	if !ok {
		return false
	}
	holder := members[other]
	return holder.counts() && !holder.Deferred && ownFigureOf(holder) == ownAdds
}

// ownFigure is what a member's stored own totals give a group: they add,
// or why they do not.
type ownFigure int

const (
	// ownNone is a member with no stored own totals, which adds its
	// observation's figure.
	ownNone ownFigure = iota
	// ownAdds is a member that adds its stored own totals.
	ownAdds
	// ownUncounted is a member whose own totals are not counted
	// (GroupOwn.Uncounted).
	ownUncounted
	// ownMeasuredAfter is a member measured after the inventory
	// (measuredAfterInventory).
	ownMeasuredAfter
	// ownUnobserved is a member nothing says the holdings of
	// (unlistedSinceInventory).
	ownUnobserved
	// ownOutsideScope is a member whose listing contributes no figure
	// for it (GroupOwn.OutsideScope).
	ownOutsideScope
)

// ownFigureOf is what member's stored own totals give a group. Both
// adding a member and telling whether the path above that holds the files
// of a path with no figures adds them decide by it.
func ownFigureOf(member GroupMember) ownFigure {
	own := member.Own
	switch {
	case own != nil && own.Uncounted:
		return ownUncounted
	case measuredAfterInventory(member):
		return ownMeasuredAfter
	case unlistedSinceInventory(member):
		return ownUnobserved
	case own == nil:
		return ownNone
	case own.OutsideScope:
		return ownOutsideScope
	}
	return ownAdds
}

// counts reports whether the member counts in the group it is read in: a
// path inside a match counts only in the group of a set it is inside
// (MembersOf).
func (member GroupMember) counts() bool {
	return !member.Inside || member.Own != nil && !member.Own.Uncounted
}

// memberStorages are the storages of the members that count, in ID order.
func memberStorages(members []GroupMember) []extid.StorageID {
	seen := map[extid.StorageID]bool{}
	storages := []extid.StorageID{}
	for _, member := range members {
		if member.counts() && !seen[member.StorageID] {
			seen[member.StorageID] = true
			storages = append(storages, member.StorageID)
		}
	}
	sort.Slice(storages, func(left, right int) bool {
		return storages[left].String() < storages[right].String()
	})

	return storages
}

// subtreeFigure is what one refreshed path measured: its entry for a file
// or object and its subtree otherwise. Its sizes are sums of the known
// values, and leftOut counts what they leave out.
type subtreeFigure struct {
	files     int64
	size      *int64
	allocated *int64
	modified  *time.Time
	leftOut   LeftOut
	// knownAllocated is the known part of allocated, set where allocated is
	// nil but part of it is known.
	knownAllocated int64
}

// figureOf is the observation's figure, nil when the path has no measured
// entry or subtree. A file of unknown length still contributes its count,
// and a Filesystem file of unknown space on disk its entry.
func figureOf(observation *ObservationRecord) *subtreeFigure {
	if observation == nil {
		return nil
	}

	if observation.Kind == reconcile.KindFile || observation.Kind == reconcile.KindObject {
		exact := observation.Exact
		if exact == nil {
			return nil
		}
		figure := &subtreeFigure{files: 1, size: exact.SizeBytes, allocated: exact.AllocatedBytes, modified: exact.ModifiedAt}
		if exact.SizeBytes == nil {
			figure.leftOut.UnsizedFiles = 1
		}
		if exact.AllocatedBytes == nil && observation.Kind == reconcile.KindFile {
			figure.leftOut.UnmeasuredEntries = 1
		}
		return figure
	}
	if stats := observation.Stats; stats != nil {
		return &subtreeFigure{files: stats.Count, size: stats.SizeBytes, allocated: stats.AllocatedBytes, modified: stats.ModifiedAt, leftOut: stats.LeftOut}
	}
	return nil
}

// add counts the member, unless the list leaves it out, and adds its
// stored own totals or contributing subtree. A truncated observation is counted even when its figure is
// suppressed. A path the inventory in use has no figure for adds nothing
// from it, never a stale figure or 0, and neither its cost nor its sizes
// are known: one with no stored totals, as uncounted, or counted above
// where above says the path holding its files adds them; one measured
// after the inventory, whose figures there are older than the record's,
// as truncated; one registered after the listing ended and never
// refreshed, of which the listing has nothing, as never refreshed. A path
// in a Bucket that adds has no space on disk to add, which is counted
// for a path the list shows alone: one it leaves out is counted where its
// figures are not whole.
func (total *PathGroupValue) add(member GroupMember, figure *subtreeFigure, above bool) error {
	total.MemberCount++
	if !member.Unlisted {
		total.PathCount++
	}
	if member.AsFolder {
		own := member.Own
		if own == nil || own.Uncounted || own.OutsideScope {
			return nil
		}
		total.ObjectsAtMinimum += own.atMinimum
		return total.addFigure(member, ownSubtree(own), own.Observed, own.cost)
	}
	switch ownFigureOf(member) {
	case ownUncounted:
		total.addUnknown()
		if above {
			total.TotalsInAncestorCount++
		} else {
			total.WithoutStoredTotalsCount++
		}
		return nil
	case ownMeasuredAfter, ownOutsideScope:
		total.addUnknown()
		total.TruncatedCount++
		return nil
	case ownUnobserved:
		total.addUnknown()
		total.UnobservedCount++
		return nil
	case ownAdds:
		own := member.Own
		if own.Truncated {
			total.TruncatedCount++
		}
		if own.cost == nil {
			total.CostUnknownCount++
		}
		total.ObjectsAtMinimum += own.atMinimum

		return total.addFigure(member, ownSubtree(own), own.Observed, own.cost)
	}
	if member.Observation == nil {
		total.addUnknown()
		total.UnobservedCount++
		return nil
	}
	total.CostUnknownCount++
	if member.Observation.Coverage == reconcile.CoverageTruncated {
		total.TruncatedCount++
	}
	if figure == nil {
		return nil
	}

	return total.addFigure(member, *figure, &member.Observation.ObservedAt, nil)
}

// ownSubtree is the figure of a path's stored own totals.
func ownSubtree(own *GroupOwn) subtreeFigure {
	return subtreeFigure{
		files:          own.Files,
		size:           own.KnownSize(),
		allocated:      own.AllocatedBytes,
		modified:       own.Modified,
		leftOut:        LeftOut{UnsizedFiles: own.UnsizedFiles, UnmeasuredEntries: own.UnmeasuredEntries},
		knownAllocated: own.KnownAllocatedBytes,
	}
}

// AttributeFigures are the values of one attribute key on a value's
// paths, each path counted once whatever its storage's rule: Count paths
// with a number, whose sum, least and greatest are Sum, Min and Max, and
// OtherCount paths with a string or boolean.
type AttributeFigures struct {
	Count      int64
	OtherCount int64
	Sum        float64
	Min        float64
	Max        float64
}

// addAttributes adds one member's values of the query's attribute keys.
// A stored number is at most 2^53 in size, so no sum overflows.
func (total *PathGroupValue) addAttributes(values []any) {
	if values != nil && total.Attributes == nil {
		total.Attributes = make([]AttributeFigures, len(values))
	}
	for at, value := range values {
		figures := &total.Attributes[at]
		switch number := value.(type) {
		case nil:
		case float64:
			if figures.Count == 0 || number < figures.Min {
				figures.Min = number
			}
			if figures.Count == 0 || number > figures.Max {
				figures.Max = number
			}
			figures.Count++
			figures.Sum += number
		default:
			figures.OtherCount++
		}
	}
}

// addUnknown counts a path with no figure to add, whose cost and sizes are
// not known.
func (total *PathGroupValue) addUnknown() {
	total.CostUnknownCount++
	total.SizeUnknownCount++
	total.AllocationUnknownCount++
}

// measuredAfterInventory reports whether a path on the partition rule has
// a stored observation the inventory does not hold: one newer than the end
// of the inventory's listing that is not a figure of that inventory
// (ObservationRecord.OfInventory). It is false when either time is
// missing.
func measuredAfterInventory(member GroupMember) bool {
	observation, own := member.Observation, member.Own
	if observation == nil || own == nil || own.Observed == nil || observation.OfInventory(member.InventoryID) {
		return false
	}

	return observation.ObservedAt.After(*own.Observed)
}

// unlistedSinceInventory reports whether a path on the partition rule was
// registered after the inventory's listing ended, was never refreshed, and
// is not in that listing, neither itself nor anything below it: nothing
// says what it holds. A relink registers the path anew. A listed path that
// owns nothing, such as an empty directory or a prefix whose objects are
// all under registered paths below it, keeps its real 0, and so does a
// path registered before the listing ended, of which it lists nothing. A
// refresh of a path records what it holds, of a Bucket's folder into the
// inventory in use. An automatic registration is never one: the count
// that made it read the inventory there.
func unlistedSinceInventory(member GroupMember) bool {
	own := member.Own
	if own == nil || own.Observed == nil || member.Observation != nil || member.Automatic {
		return false
	}

	return !own.Listed && member.RegisteredAt.After(*own.Observed)
}

func (total *PathGroupValue) addFigure(member GroupMember, figure subtreeFigure, observed *time.Time, cost *objprice.Estimate) error {
	storage := member.StorageID
	if cost == nil {
		unsized := figure.leftOut.UnsizedFiles
		var sized int64
		if figure.size != nil {
			sized = *figure.size
		}
		cost = new(objprice.Unpriced(figure.files-unsized, sized).Plus(objprice.Unsized(unsized)))
	}
	total.Cost = total.Cost.Plus(*cost)
	if total.Cost.Overflow {
		return groupCostOverflow()
	}

	var err error
	if total.FileCount, err = addKnown(total.FileCount, new(figure.files)); err != nil {
		return err
	}
	if total.SizeBytes, err = addKnown(total.SizeBytes, figure.size); err != nil {
		return err
	}
	if total.AllocatedBytes, err = addKnown(total.AllocatedBytes, figure.allocated); err != nil {
		return err
	}
	total.LeftOut.Add(figure.leftOut)
	if storage.Type == extid.Bucket && !member.Unlisted {
		total.AllocationUnknownCount++
	}
	var shown int64
	if figure.size != nil {
		shown = *figure.size
	}
	if storage.Type == extid.Filesystem {
		shown = figure.knownAllocated
		if figure.allocated != nil {
			shown = *figure.allocated
		}
	}
	if total.shownBytes, err = checkedGroupAdd(total.shownBytes, shown); err != nil {
		return err
	}
	if figure.modified != nil && (total.LastModifiedAt == nil || figure.modified.After(*total.LastModifiedAt)) {
		modified := *figure.modified
		total.LastModifiedAt = &modified
	}

	if observed == nil {
		return nil
	}
	if total.OldestObservedAt == nil || observed.Before(*total.OldestObservedAt) {
		total.OldestObservedAt = observed
	}
	if total.NewestObservedAt == nil || observed.After(*total.NewestObservedAt) {
		total.NewestObservedAt = observed
	}

	return nil
}

// addKnown adds a known value to a sum of known values, nil until one is
// known; an unknown one adds nothing.
func addKnown(sum, value *int64) (*int64, error) {
	if value == nil {
		return sum, nil
	}
	if sum == nil {
		return new(*value), nil
	}

	added, err := checkedGroupAdd(*sum, *value)
	return &added, err
}

func checkedGroupAdd(left, right int64) (int64, error) {
	if right > 0 && left > math.MaxInt64-right {
		return 0, apierr.New(apierr.CodeInternal, "a group's sum is too large to answer", nil)
	}

	return left + right, nil
}

func groupCostOverflow() error {
	return apierr.New(apierr.CodeInternal, "a group's cost estimate is too large to answer", nil)
}

// sortGroupValues orders values by order, largest first, with a null
// figure after every number.
func sortGroupValues(values []PathGroupValue, order GroupSort) {
	measure := func(value PathGroupValue) int64 {
		figure := value.SizeBytes
		switch order {
		case GroupSortShownBytes:
			if value.FileCount == nil {
				return -1
			}
			return value.shownBytes
		case GroupSortAllocatedBytes:
			figure = value.AllocatedBytes
		case GroupSortFileCount:
			figure = value.FileCount
		case GroupSortPathCount:
			return value.PathCount
		}
		if figure == nil {
			return -1
		}
		return *figure
	}

	sort.Slice(values, func(left, right int) bool {
		if first, second := measure(values[left]), measure(values[right]); first != second {
			return first > second
		}
		switch {
		case values[left].Value == nil:
			return false
		case values[right].Value == nil:
			return true
		default:
			return strings.Compare(*values[left].Value, *values[right].Value) < 0
		}
	})
}

// TagListQuery asks for one page of the tag keys in use, or of one key's
// values: those after After, at most Limit, leaving out Varve's own paths
// when LeaveOutOwn is set.
type TagListQuery struct {
	LeaveOutOwn bool
	After       *string
	Limit       int
}

// TagKeyCount is one tag key in use: the paths it is set on and its
// different values.
type TagKeyCount struct {
	Key        string
	PathCount  int64
	ValueCount int64
}

// TagValueCount is one value a key is set to, and on how many paths.
type TagValueCount struct {
	Value     string
	PathCount int64
}

// TagKeyPage is one page of the keys in use, in key order comparing bytes;
// Total counts every page together.
type TagKeyPage struct {
	Items   []TagKeyCount
	Total   int64
	HasMore bool
}

// TagValuePage is one page of a key's values, in value order comparing
// bytes; Total counts every page together.
type TagValuePage struct {
	Items   []TagValueCount
	Total   int64
	HasMore bool
}
