// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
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

// GroupInventory pins the selected listing and every possible owner of a file
// to the query snapshot. Bucket holds the pricing settings from that
// snapshot, and Pricing is the rate card selected before reading the listing.
type GroupInventory struct {
	Handle  InventoryHandleRecord
	Binding RefreshBinding
	Paths   []string
	Matches []string
	Bucket  *BucketRecord
	Pricing *objprice.Prices
}

// GroupOwn is one registration's contribution from the inventory.
type GroupOwn struct {
	SummaryMeasure
	Modified  *time.Time
	Truncated bool
	Observed  *time.Time
	Classes   map[string]usage.ClassGroup
	// Listed is whether the listing has the path or anything below it.
	Listed bool
	// OutsideScope keeps the listing time for the partition exceptions while
	// recording that the listing contributes no figure for this path.
	OutsideScope bool
	// KnownAllocatedBytes is the space on disk of the entries that have it,
	// kept when AllocatedBytes is nil because one entry lacks it. A group
	// ranks the path by it.
	KnownAllocatedBytes int64
	cost                *objprice.Estimate
	// atMinimum counts the priced objects of cost billed at their class's
	// least size.
	atMinimum int64
}

type groupInventoryReader interface {
	ReadGroupOwn(context.Context, extid.StorageID, GroupInventory) (map[string]*GroupOwn, error)
}

// ReadGroupInventories fills matching members with their own inventory figures.
func (s *Service) ReadGroupInventories(ctx context.Context, result PathQueryResult) error {
	if len(result.InventoryInUse) == 0 {
		return nil
	}
	if s == nil {
		return apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
	}
	reader, ok := s.bucketSource.(groupInventoryReader)
	if !ok {
		return apierr.New(apierr.CodeUnavailable, "inventory reader unavailable", nil)
	}
	figures := make(map[extid.StorageID]map[string]*GroupOwn)
	for id, selection := range result.InventoryInUse {
		if selection.Handle.Location == "" {
			return inventoryNotUsable(id, *selection.Handle.InventoryID)
		}
		var cost *storageCost
		if selection.Bucket != nil {
			var err error
			cost, err = bucketStorageCost(*selection.Bucket)
			if err != nil {
				return apierr.Wrap(apierr.CodeUnavailable, "could not read the rate card for grouped paths", nil, err)
			}
			if cost == nil {
				cost = &storageCost{}
			}
			selection.Pricing = cost.prices
			result.InventoryInUse[id] = selection
		}

		own, err := reader.ReadGroupOwn(ctx, id, selection)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var reported *apierr.Error
			if errors.As(err, &reported) && (reported.Code() == apierr.CodeInternal || reported.Code() == apierr.CodeReadOnly ||
				(reported.Code() == apierr.CodeInventoryNotUsable && reported.Details()["reason"] == "multi_name_limit")) {
				return err
			}
			return inventoryUnreadable(id, *selection.Handle.InventoryID, err)
		}
		if cost != nil {
			if err := cost.priceGroupOwn(own); err != nil {
				return err
			}
		}
		figures[id] = own
	}
	for i := range result.GroupMembers {
		m := &result.GroupMembers[i]
		m.Own = figures[m.StorageID][m.Path]
		if selection, read := result.InventoryInUse[m.StorageID]; read {
			m.InventoryID = selection.Handle.InventoryID
		}
	}
	return nil
}

// priceGroupOwn prices each registration's own objects before group keys
// combine those figures. Objects of unknown length contribute no amount.
func (cost *storageCost) priceGroupOwn(own map[string]*GroupOwn) error {
	for _, figure := range own {
		if figure == nil || figure.OutsideScope {
			continue
		}

		sum, atMinimum := cost.sumClasses(slices.Collect(maps.Values(figure.Classes)))
		if figure.UnsizedFiles > 0 {
			if len(figure.Classes) == 0 {
				sum = objprice.Estimate{}
			}
			sum = sum.Plus(objprice.Unsized(figure.UnsizedFiles))
		}
		if sum.Overflow {
			return groupCostOverflow()
		}

		figure.cost = &sum
		figure.atMinimum = atMinimum
		figure.Classes = nil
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
// SizeUnknownCount counts the paths with no figure to add, never refreshed or with none in
// the inventory in use, and AllocationUnknownCount those and the paths in a
// Bucket that add, which has no space on disk.
type PathGroupValue struct {
	Cost objprice.Estimate
	// ObjectsAtMinimum counts the priced objects of Cost billed at their
	// class's least size, over the paths that added an amount.
	ObjectsAtMinimum int64
	CostUnknownCount int64
	Value            *string
	PathCount        int64
	FileCount        *int64
	SizeBytes        *int64
	AllocatedBytes   *int64
	LastModifiedAt   *time.Time
	UnobservedCount  int64
	TruncatedCount   int64
	OldestObservedAt *time.Time
	NewestObservedAt *time.Time
	LeftOut
	SizeUnknownCount       int64
	AllocationUnknownCount int64
	// Attributes are the figures of the query's attribute keys, in their
	// order; nil when it names none.
	Attributes []AttributeFigures

	// shownBytes is what GroupSortShownBytes orders by: the known part
	// of the figure each adding path is shown by, added up.
	shownBytes int64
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
		if member.Own == nil {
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
		var figure *subtreeFigure
		if adds[at] {
			figure = figures[at]
		}
		if err := total.add(member, figure); err != nil {
			return PathGroup{}, err
		}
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

func memberStorages(members []GroupMember) []extid.StorageID {
	seen := map[extid.StorageID]bool{}
	storages := []extid.StorageID{}
	for _, member := range members {
		if !seen[member.StorageID] {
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

// add counts the member and adds its inventory figure or contributing subtree.
// A truncated observation is counted even when its figure is suppressed.
// A path the inventory in use has no figure for adds nothing from it, never
// a stale figure or 0, and neither its cost nor its sizes are known: one
// measured after the inventory, whose figures there are older than the
// record's, counts as truncated; one registered after the listing ended
// and never refreshed, of which the listing has nothing, as never
// refreshed. A path in a Bucket that adds has no space on disk to add.
func (total *PathGroupValue) add(member GroupMember, figure *subtreeFigure) error {
	total.PathCount++
	if measuredAfterInventory(member) {
		total.addUnknown()
		total.TruncatedCount++
		return nil
	}
	if unlistedSinceInventory(member) {
		total.addUnknown()
		total.UnobservedCount++
		return nil
	}
	if own := member.Own; own != nil {
		if own.Truncated || own.OutsideScope {
			total.TruncatedCount++
		}
		if own.OutsideScope {
			total.addUnknown()
			return nil
		}
		if own.cost == nil {
			total.CostUnknownCount++
		}
		ownFigure := subtreeFigure{
			files:          own.Files,
			size:           own.KnownSize(),
			allocated:      own.AllocatedBytes,
			modified:       own.Modified,
			leftOut:        LeftOut{UnsizedFiles: own.UnsizedFiles, UnmeasuredEntries: own.UnmeasuredEntries},
			knownAllocated: own.KnownAllocatedBytes,
		}
		total.ObjectsAtMinimum += own.atMinimum

		return total.addFigure(member.StorageID, ownFigure, own.Observed, own.cost)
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

	return total.addFigure(member.StorageID, *figure, &member.Observation.ObservedAt, nil)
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
// is not in that listing, neither itself nor anything below it. A listed
// path that owns no file, such as an empty directory or a prefix whose
// objects all belong to registered paths below it, keeps its real 0.
func unlistedSinceInventory(member GroupMember) bool {
	own := member.Own
	if own == nil || own.Observed == nil || member.Observation != nil {
		return false
	}

	return !own.Listed && member.RegisteredAt.After(*own.Observed)
}

func (total *PathGroupValue) addFigure(storage extid.StorageID, figure subtreeFigure, observed *time.Time, cost *objprice.Estimate) error {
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
	if storage.Type == extid.Bucket {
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
