// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"math"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/storagepath"
)

const (
	registeredRows = 10
	tagValueRows   = 5

	// hintValues is how many values a tag needs before it can name folders.
	hintValues = 3

	noRegistration = 0
)

// registry answers which registered path governs an object. A slot identifies a
// registered path: slot 0 means none, and slot n is rows[n-1]. Objects are counted
// per slot during the scan, so everything that depends on meaning is derived from
// a few thousand slots afterwards, not from millions of objects.
type registry struct {
	rows   []Registration
	slots  map[string]int
	parent []int

	// exact is true when some registration names an object, not a prefix, so a
	// whole key has to be looked up as well as its folders.
	exact bool
	root  int

	// undescribed is true for a slot with no description at or above it, subject to
	// whether the request counts the storage root description.
	undescribed []bool
}

// newRegistry indexes rows. With components, each path is a Filesystem
// path: a non-root path p names both the entry at key p and the directory
// whose entries begin with "p/".
func newRegistry(rows []Registration, components, describeRoot bool) *registry {
	records := &registry{
		rows:        rows,
		slots:       make(map[string]int, len(rows)),
		parent:      make([]int, len(rows)+1),
		undescribed: make([]bool, len(rows)+1),
	}
	for index, row := range rows {
		records.slots[row.Path] = index + 1
		if components && row.Path != "" {
			records.slots[row.Path+"/"] = index + 1
		}
		if !storagepath.IsKeyPrefix(row.Path) {
			records.exact = true
		}
	}
	records.root = records.slots[""]

	for index, row := range rows {
		if !row.MountedRoot {
			records.parent[index+1] = records.nearestAbove(row.Path)
		}
	}
	for slot := range records.undescribed {
		records.undescribed[slot] = !records.described(slot, describeRoot)
	}

	return records
}

// nearestAbove returns the nearest registered strict ancestor of a registered
// path, walking each prefix ending in "/" and then the root. An exact key is not
// an ancestor of anything, except a Filesystem path, whose directory is
// indexed under the prefix ending in "/".
func (records *registry) nearestAbove(path string) int {
	if path == "" {
		return noRegistration
	}

	for index := len(path) - 2; index >= 0; index-- {
		if path[index] != '/' {
			continue
		}
		if slot := records.slots[path[:index+1]]; slot != noRegistration {
			return slot
		}
	}

	return records.root
}

func (records *registry) described(slot int, describeRoot bool) bool {
	for ; slot != noRegistration; slot = records.parent[slot] {
		row := records.rows[slot-1]
		if (row.Path != "" || describeRoot) && !row.MountedRoot && row.Description != "" {
			return true
		}
	}

	return false
}

// slotOfFolder returns the nearest registered path at or above a folder, which
// must end in "/". Keys arrive sorted, so callers cache the answer per folder.
//
// DuckDB own, with the registered paths in a table, which needs a nested-loop join:
//
//	SELECT
//	  coalesce(owner, '<none>') AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM (
//	  SELECT
//	    o.key,
//	    any_value(o.size) AS size,
//	    arg_max(r.path, length(r.path)) AS owner
//	  FROM objects o
//	  LEFT JOIN registrations r
//	    ON r.path = ''
//	    OR r.path = o.key
//	    OR (ends_with(r.path, '/') AND starts_with(o.key, r.path))
//	  GROUP BY o.key
//	)
//	GROUP BY label;
func (records *registry) slotOfFolder(folder []byte) int {
	for index := len(folder) - 1; index >= 0; index-- {
		if folder[index] != '/' {
			continue
		}
		if slot := records.slots[string(folder[:index+1])]; slot != noRegistration {
			return slot
		}
	}

	return records.root
}

// ownerCache remembers one worker's last folder, because neighboring keys in a
// sorted run almost always share it.
type ownerCache struct {
	folder []byte
	slot   int
	valid  bool
}

// slotOf returns the nearest registered path of a key: the exact key, each prefix
// ending in "/", then the root. A registration on exact "a/b" governs only that
// object, while "a/b/" governs its marker object and everything beneath it. Each
// object has one slot, so the groups never overlap and sum to the total. leafStart
// is where the key's last component begins.
func (records *registry) slotOf(key []byte, leafStart int, cache *ownerCache) int {
	if records.exact {
		if slot := records.slots[string(key)]; slot != noRegistration {
			return slot
		}
	}

	folder := key[:leafStart]
	if cache.valid && bytes.Equal(cache.folder, folder) {
		return cache.slot
	}

	cache.folder = append(cache.folder[:0], folder...)
	cache.slot = records.slotOfFolder(folder)
	cache.valid = true

	return cache.slot
}

// tagValues returns each slot's effective value of key: its direct value, or the
// value of its nearest ancestor with one. A slot's parents come first in the walk
// because parent paths are shorter, so one pass over paths by length is enough.
func (records *registry) tagValues(key string) []string {
	values := make([]string, len(records.rows)+1)
	for _, slot := range records.byDepth() {
		if value, ok := records.rows[slot-1].Tags[key]; ok {
			values[slot] = value
			continue
		}
		values[slot] = values[records.parent[slot]]
	}

	return values
}

func (records *registry) byDepth() []int {
	slots := make([]int, len(records.rows))
	for index := range slots {
		slots[index] = index + 1
	}
	slices.SortFunc(slots, func(left, right int) int {
		return len(records.rows[left-1].Path) - len(records.rows[right-1].Path)
	})

	return slots
}

func (records *registry) tagKeys() []string {
	seen := map[string]bool{}
	for _, row := range records.rows {
		for key := range row.Tags {
			seen[key] = true
		}
	}

	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	return keys
}

// allowedSlots returns which slots pass the tag filters, or nil when there are
// none. The values given for one key are alternatives, and a slot must match
// one of them for every key given, as queryPaths matches effective_tags. A
// tag is constant within a slot, so a tag filter costs one array read per
// object.
func (records *registry) allowedSlots(filters []TagFilter) []bool {
	if len(filters) == 0 {
		return nil
	}

	alternatives := map[string]map[string]bool{}
	for _, filter := range filters {
		if alternatives[filter.Key] == nil {
			alternatives[filter.Key] = map[string]bool{}
		}
		alternatives[filter.Key][filter.Value] = true
	}
	allowed := make([]bool, len(records.rows)+1)
	for slot := range allowed {
		allowed[slot] = true
	}
	for key, values := range alternatives {
		for slot, value := range records.tagValues(key) {
			allowed[slot] = allowed[slot] && values[value]
		}
	}

	return allowed
}

// slotTags are the effective values of keys at each slot, a key without
// one absent from its slot's map; a slot with none has a nil map.
func (records *registry) slotTags(keys []string) []map[string]string {
	tags := make([]map[string]string, len(records.rows)+1)
	for _, key := range keys {
		for slot, value := range records.tagValues(key) {
			if value == "" {
				continue
			}
			if tags[slot] == nil {
				tags[slot] = map[string]string{}
			}
			tags[slot][key] = value
		}
	}

	return tags
}

// tagBreakdowns partitions the objects by every tag key, most even split first.
// Evenness is the entropy of the byte shares, with no value as one group: a key
// that divides the bytes tells more than one that labels them all the same.
//
// DuckDB tags, with the direct tags in a table:
//
//	SELECT
//	  coalesce(value, '') AS label,
//	  count(*) AS objects,
//	  sum(size) AS bytes
//	FROM (
//	  SELECT
//	    o.key,
//	    any_value(o.size) AS size,
//	    arg_max(a.value, length(a.path)) AS value
//	  FROM objects o
//	  LEFT JOIN assignments a
//	    ON a.key = $tag_key
//	    AND (
//	      a.path = ''
//	      OR a.path = o.key
//	      OR (ends_with(a.path, '/') AND starts_with(o.key, a.path))
//	    )
//	  GROUP BY o.key
//	)
//	GROUP BY label;
//
// ownerClasses splits each slot's objects by the storage classes of classes,
// which gives each value, Other, and None its classes. overlaps takes out of
// a value a hard-linked file another of its slots already counted there;
// only a Filesystem has one, and its classes are not reported.
func (records *registry) tagBreakdowns(owners []Measure, ownerClasses []classSplit, classes *classIndex, total Measure, overlaps map[string]*Measure) []TagBreakdown {
	keys := records.tagKeys()
	breakdowns := make([]TagBreakdown, 0, len(keys))
	evenness := map[string]float64{}

	for _, key := range keys {
		grouped := groupByValue(records.tagValues(key), owners, ownerClasses)
		for value, counts := range grouped {
			if repeated := overlaps[figureKey(figureTagValue, tagLabel(key, value))]; repeated != nil {
				counts.remove(*repeated)
			}
		}
		breakdown, score := breakdownOf(key, grouped, classes, total)
		if breakdown.Distinct == 0 {
			continue
		}
		breakdowns = append(breakdowns, breakdown)
		evenness[key] = score
	}

	slices.SortFunc(breakdowns, func(left, right TagBreakdown) int {
		switch {
		case evenness[left.Key] > evenness[right.Key]:
			return -1
		case evenness[left.Key] < evenness[right.Key]:
			return 1
		}

		return strings.Compare(left.Key, right.Key)
	})

	return breakdowns
}

// valueCounts is one tag value's objects and their split by storage class.
type valueCounts struct {
	Measure
	classes classSplit
}

// groupByValue adds up the slots that hold objects, or a Filesystem's
// space without files, by their value of one key.
func groupByValue(values []string, owners []Measure, ownerClasses []classSplit) map[string]*valueCounts {
	grouped := map[string]*valueCounts{}
	for slot, measure := range owners {
		if measure == (Measure{}) {
			continue
		}
		counts := grouped[values[slot]]
		if counts == nil {
			counts = &valueCounts{}
			grouped[values[slot]] = counts
		}
		counts.merge(measure)
		counts.classes.merge(ownerClasses[slot], nil)
	}

	return grouped
}

func breakdownOf(key string, grouped map[string]*valueCounts, classes *classIndex, total Measure) (TagBreakdown, float64) {
	// The shares are summed smallest first, not in the map's order, so
	// keys that split the bytes alike score alike and rank by key.
	sizes := make([]int64, 0, len(grouped))
	for _, counts := range grouped {
		if counts.Bytes > 0 {
			sizes = append(sizes, counts.Bytes)
		}
	}
	slices.Sort(sizes)
	score := 0.0
	for _, held := range sizes {
		share := float64(held) / float64(total.Bytes)
		score -= share * math.Log2(share)
	}

	breakdown := TagBreakdown{Key: key}
	if none := grouped[""]; none != nil {
		breakdown.None = none.Measure
		delete(grouped, "")
		breakdown.NoneClasses = classes.groups(none.classes)
	}

	ranked := make([]TagValue, 0, len(grouped))
	for value, counts := range grouped {
		ranked = append(ranked, TagValue{Group: Group{Label: value, Measure: counts.Measure}})
	}
	slices.SortFunc(ranked, func(left, right TagValue) int {
		return compareGroups(left.Group, right.Group, RankByBytes)
	})

	breakdown.Distinct = len(ranked)
	breakdown.Values = ranked[:min(tagValueRows, len(ranked))]
	for index := range breakdown.Values {
		value := &breakdown.Values[index]
		value.Classes = classes.groups(grouped[value.Label].classes)
	}

	var other classSplit
	for _, value := range ranked[len(breakdown.Values):] {
		breakdown.Other.merge(value.Measure)
		other.merge(grouped[value.Label].classes, nil)
	}
	breakdown.OtherClasses = classes.groups(other)

	return breakdown, score
}

// registeredPaths lists the paths that own the most objects, or a Filesystem's
// space without files, with what each holds once its registered children are
// added back.
//
// Own is what a parent holds beyond its registered children, computed from the run
// itself, so every row is from the same evidence. Inclusive counts a hard-linked
// file once though two of its slots counted it (overlaps), so it is own plus the
// children's inclusive less such files.
func (records *registry) registeredPaths(owners []Measure, ranking Ranking, overlaps map[string]*Measure, partition ownerPartition, inScope []bool) []RegisteredPath {
	inclusive := make([]Measure, len(owners))
	for slot, measure := range owners {
		for at := slot; at != noRegistration; at = records.parent[at] {
			inclusive[at].merge(measure)
		}
	}
	for slot := range inclusive {
		if repeated := overlaps[figureKey(figureInclusive, slotLabel(slot))]; repeated != nil {
			inclusive[slot].remove(*repeated)
		}
	}

	rows := make([]Group, 0, len(owners))
	bySlot := map[string]int{}
	for slot, measure := range owners {
		if !inScope[slot] || measure == (Measure{}) {
			continue
		}

		// A measured root with no files or blocks has no ranked row.
		registration := records.rows[slot-1]
		if (slot == records.root || registration.MountedRoot) && measure.Objects == 0 &&
			measure.Allocation.Bytes == 0 && measure.Allocation.Missing == 0 {
			continue
		}

		path := registration.Path
		rows = append(rows, Group{Label: path, Measure: partition.own(slot, measure)})
		bySlot[path] = slot
	}
	slices.SortFunc(rows, func(left, right Group) int {
		return compareGroups(left, right, ranking)
	})

	listed := make([]RegisteredPath, min(registeredRows, len(rows)))
	for index := range listed {
		slot := bySlot[rows[index].Label]
		listed[index] = RegisteredPath{
			Path:        rows[index].Label,
			Description: records.rows[slot-1].Description,
			Own:         rows[index].Measure,
			Inclusive:   inclusive[slot],
		}
	}

	return listed
}

// describedTotal sums objects under a description, a hard-linked file with
// names under two once (overlaps).
func (records *registry) describedTotal(owners []Measure, overlaps map[string]*Measure) Measure {
	var described Measure
	for slot, measure := range owners {
		if !records.undescribed[slot] {
			described.merge(measure)
		}
	}
	if repeated := overlaps[figureKey(figureDescribed, nil)]; repeated != nil {
		described.remove(*repeated)
	}

	return described
}

// hintKey returns the tag most likely to tell folders apart, if any.
func hintKey(breakdowns []TagBreakdown) (string, bool) {
	for _, breakdown := range breakdowns {
		if breakdown.Distinct >= hintValues {
			return breakdown.Key, true
		}
	}

	return "", false
}
