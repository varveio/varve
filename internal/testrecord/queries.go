// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// queryRules are the rules of queries of registered paths: their
// orders, pages and cursors, their filters and conditions, and their
// groups (storage.QueryRepository and the server's ListPaths).
var queryRules = []rule{
	{"Pages", testQueryPages, core},
	{"Filters", testQueryFilters, core},
	{"ConditionRows", testConditionRows, core},
	{"RemoteFilesystemSize", testRemoteFilesystemSize, core},
	{"Groups", testQueryGroups, core},
	{"GroupsInventoryInUse", testGroupsInventoryInUse, core},
	{"ListPaths", testListPaths, core},
	{"PageTags", testQueryPageTags, core},
	{"Path", testQueryPath, core},
	{"FacetsAndArrayCount", testQueryFacetsAndArrayCount, core},
}

// queryRow is one registered path of queryRecord as the query tests write
// it: when it was registered, in minutes, its attributes, the tags and
// description set on it, and its observation, nil for none. effective
// are its effective values of the tag keys team and tier, which the tests
// read.
type queryRow struct {
	storage, path string
	at            int
	attributes    map[string]storage.AttributeValue
	tags          map[string]string
	description   *string
	seen          *storage.ObservationRecord
	effective     map[string]string
}

// queryRows are the registered paths of queryRecord: of a Filesystem,
// disk, and a Bucket, lake. Their figures are chosen so that an order or
// a bound that reads them as text, or reads the wrong figure, is seen:
//
//	path      size   shown  length  disk   files stats modified refreshed
//	lake ""   1200   1200   1200    -      100   100   9        20
//	lake a/   50     50     50      -      12    12    7        12
//	lake a/x  9      9      9       -      1     -     3        15
//	disk ""   -      -      -       -      -     -     -        -
//	disk B    10000  10000  70      10000  1     -     8        14
//	disk a    900    900    300     900    3     3     6        11 (truncated)
//	disk a/b  -      -      -       -      -     -     -        13 (absent)
//	disk b    -      -      -       -      -     -     -        16 (symlink)
//	disk c    20     -      20      -      1     -     5        17
//
// lake's a/ is both an object 5 bytes long, modified at minute 1, and a
// key prefix, whose figures a folder's orders read; disk's c is a file
// with no space on disk recorded, which its size reads as its length.
var queryRows = []queryRow{
	{storage: "lake", path: "", at: 0, seen: new(subtree(observation.KindPrefix, 20, 100, 1200, nil, 9))},
	{storage: "lake", path: "a/", at: 2, attributes: map[string]storage.AttributeValue{"n": 1.5}, tags: tags("team", "data"),
		seen: new(objectAndPrefix()), effective: tags("team", "data")},
	{storage: "lake", path: "a/x", at: 1, attributes: map[string]storage.AttributeValue{"s": "x"}, description: new("Été"),
		seen: new(entry(observation.KindObject, 15, 9, nil, 3)), effective: tags("team", "data")},
	{storage: "disk", path: "", at: 0},
	{storage: "disk", path: "B", at: 2, attributes: map[string]storage.AttributeValue{"s": "Y"}, tags: tags("tier", "9"),
		seen: new(entry(observation.KindFile, 14, 70, new(int64(10000)), 8)), effective: tags("tier", "9")},
	{storage: "disk", path: "a", at: 3, attributes: map[string]storage.AttributeValue{"n": 2.0}, tags: tags("team", "ops", "tier", "10"),
		seen: new(truncatedFolder()), effective: tags("team", "ops", "tier", "10")},
	{storage: "disk", path: "a/b", at: 1, attributes: map[string]storage.AttributeValue{"s": "x"}, description: new("nightly runs"),
		seen: new(observed(observation.KindAbsent, 13)), effective: tags("team", "ops", "tier", "10")},
	{storage: "disk", path: "b", at: 2, attributes: map[string]storage.AttributeValue{"n": 10.0, "s": 7.0}, tags: tags("tier", "gold"), description: new("a_b"),
		seen: new(observed(observation.KindSymlink, 16)), effective: tags("tier", "gold")},
	{storage: "disk", path: "c", at: 4, attributes: map[string]storage.AttributeValue{"s": false},
		seen: new(entry(observation.KindFile, 17, 20, nil, 5))},
}

// objectAndPrefix is the observation of lake's a/, ended at minute 12:
// an object 5 bytes long modified at minute 1, and a key prefix of 12
// objects 50 bytes long, the newest modified at minute 7.
func objectAndPrefix() storage.ObservationRecord {
	record := subtree(observation.KindObjectAndPrefix, 12, 12, 50, nil, 7)
	record.Exact = entry(observation.KindObject, 12, 5, nil, 1).Exact
	return record
}

// truncatedFolder is the observation of disk's a, ended at minute 11
// having left something out: 3 files 300 bytes long taking 900 on disk,
// the newest modified at minute 6.
func truncatedFolder() storage.ObservationRecord {
	record := subtree(observation.KindDirectory, 11, 3, 300, new(int64(900)), 6)
	record.Coverage = observation.CoverageTruncated
	return record
}

// queryRecord is a record of queryRows, and the order the store gives its
// storages.
type queryRecord struct {
	*record
	disk, lake extid.StorageID
	storages   []string
}

func newQueryRecord(t *testing.T, s *suite) queryRecord {
	t.Helper()
	r := newRecord(t, s)
	q := queryRecord{record: r}
	q.disk = r.addFilesystem("file:///mnt/a", new("disk"))
	q.lake = r.addBucket(r.gcsBucket("lake", "lake"))
	for _, row := range queryRows {
		id := q.id(row)
		if row.path != "" {
			r.register(id, row.path, storage.RegisterPathInput{Attributes: row.attributes, Tags: row.tags, Description: row.description}, at(row.at))
		}
		if row.seen != nil {
			r.observe(id, row.path, *row.seen)
		}
	}
	q.storages = q.storageOrder()
	return q
}

// id is the ID of row's storage.
func (q queryRecord) id(row queryRow) extid.StorageID {
	if row.storage == "lake" {
		return q.lake
	}
	return q.disk
}

// name is a row's storage slug and path, as the query tests name rows.
func (q queryRecord) name(record storage.PathRecord) string {
	slug := "lake"
	if record.StorageID.Type == extid.Filesystem {
		slug = "disk"
	}
	return slug + " " + record.Path
}

// names is the names of records, in order.
func (q queryRecord) names(records []storage.PathRecord) []string {
	names := []string{}
	for _, record := range records {
		names = append(names, q.name(record))
	}
	return names
}

// query runs request and fails the test on an error.
func (q queryRecord) query(request storage.PathQuery) storage.PathQueryResult {
	q.t.Helper()
	if request.Limit == 0 {
		request.Limit = 100
	}
	result, err := q.store.QueryPaths(q.ctx(), request)
	if err != nil {
		q.t.Fatalf("QueryPaths = %v", err)
	}
	return result
}

// storageOrder is the order the store gives the storages, from a query by
// path: the contract orders by storage ID, and the test leaves how IDs
// compare to the store, as long as it is one order.
func (q queryRecord) storageOrder() []string {
	q.t.Helper()
	var storages []string
	for _, name := range q.names(q.query(storage.PathQuery{}).Records) {
		slug, _, _ := strings.Cut(name, " ")
		if !slices.Contains(storages, slug) {
			storages = append(storages, slug)
		}
	}
	if len(storages) != 2 {
		q.t.Fatalf("a query by path read the storages %q, want each once, in one run", storages)
	}
	return storages
}

// tie is names, rows that are equal in a query's order, as the contract
// orders them: by storage and then path, ascending either way. Each
// storage's names are given in path order.
func (q queryRecord) tie(names ...string) []string {
	names = slices.Clone(names)
	slices.SortStableFunc(names, func(left, right string) int {
		leftSlug, _, _ := strings.Cut(left, " ")
		rightSlug, _, _ := strings.Cut(right, " ")
		return cmp.Compare(slices.Index(q.storages, leftSlug), slices.Index(q.storages, rightSlug))
	})
	return names
}

// rowCondition is a PathCondition the suite writes, with no attribute
// conjunct, so that a store checks it row by row: it reads the tag keys,
// direct tag keys and attribute keys it names, and the facts when facts
// is set, and keeps the rows keep keeps; without the tag key alone, the
// rows without keeps, or every row keep keeps when without is nil. It
// puts each row it is shown in shown, by path, when shown is not nil.
type rowCondition struct {
	tags, direct, attributes []string
	facts                    bool
	keep                     func(storage.ConditionRow) bool
	alone                    string
	without                  func(storage.ConditionRow) bool
	shown                    map[string]storage.ConditionRow
}

// TagKeys are the tag keys whose effective values the condition reads.
func (condition rowCondition) TagKeys() []string { return condition.tags }

// DirectTagKeys are the tag keys whose values set on the row itself the
// condition reads.
func (condition rowCondition) DirectTagKeys() []string { return condition.direct }

// AttributeKeys are the attribute keys the condition reads.
func (condition rowCondition) AttributeKeys() []string { return condition.attributes }

// ReadsFacts reports whether the condition reads the row's facts.
func (condition rowCondition) ReadsFacts() bool { return condition.facts }

// Matches records row and reports whether keep keeps it.
func (condition rowCondition) Matches(row storage.ConditionRow) bool {
	if condition.shown != nil {
		condition.shown[row.Path] = row
	}
	return condition.keep(row)
}

// MatchesWithout reports whether without keeps row when key is the tag
// key alone, and is Matches otherwise.
func (condition rowCondition) MatchesWithout(row storage.ConditionRow, key string) bool {
	if condition.without != nil && key == condition.alone {
		return condition.without(row)
	}
	return condition.Matches(row)
}

// AttributeConjuncts are none, and not the whole condition.
func (condition rowCondition) AttributeConjuncts() ([]storage.AttributeTerm, bool) {
	return nil, false
}

// attributeCondition is a rowCondition that terms, tests on attributes, are
// the whole of, so that a store checks none of it row by row
// (storage.UnselectedCondition).
type attributeCondition struct {
	rowCondition
	terms []storage.AttributeTerm
}

// AttributeConjuncts are the whole condition.
func (condition attributeCondition) AttributeConjuncts() ([]storage.AttributeTerm, bool) {
	return condition.terms, true
}

// refreshed keeps the rows that have an observation, by their facts.
var refreshed = rowCondition{facts: true, keep: wasRefreshed}

func wasRefreshed(row storage.ConditionRow) bool {
	return row.Facts != nil && row.Facts.Refresh != storage.ObservedNever
}

// testRemoteFilesystemSize sorts and filters the paths of a remote Filesystem,
// whose listings record no space on disk, by the figure they are shown by,
// their length, and marks them as remote in a group: a machine's file with
// no space on disk recorded has no such figure, and is last and unmatched.
func testRemoteFilesystemSize(t *testing.T, s *suite) {
	r := newRecord(t, s)
	disk := r.addFilesystem("file:///mnt/a", new("disk"))
	remote := r.addRemoteFilesystem("hdfs://analytics", "analytics")
	paths := map[string]extid.StorageID{"unknown": disk, "folder": remote, "large": remote, "small": remote}
	for path, id := range paths {
		r.register(id, path, storage.RegisterPathInput{}, at(1))
	}
	r.observe(disk, "unknown", entry(observation.KindFile, 2, 500, nil, 1))
	r.observe(remote, "folder", subtree(observation.KindDirectory, 2, 3, 200, nil, 1))
	r.observe(remote, "large", entry(observation.KindFile, 2, 300, nil, 1))
	r.observe(remote, "small", entry(observation.KindFile, 2, 100, nil, 1))
	q := queryRecord{record: r}

	for _, test := range []struct {
		name       string
		filter     storage.PathFilter
		descending bool
		want       []string
	}{
		{"Sort", storage.PathFilter{}, false, []string{"small", "folder", "large", "unknown"}},
		{"SortDescending", storage.PathFilter{}, true, []string{"large", "folder", "small", "unknown"}},
		{"Filter", storage.PathFilter{ShownBytes: storage.ByteRange{Given: true, GTE: new(int64(200))}}, false, []string{"folder", "large"}},
	} {
		test.filter.Descending = test.descending
		result := q.query(storage.PathQuery{SortField: storage.PathQuerySortShownBytes, Filter: test.filter, Limit: 10, GroupKeys: []string{"team"}})
		var got []string
		for _, record := range result.Records {
			if record.Path != "" {
				got = append(got, record.Path)
			}
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s = %q, want %q", test.name, got, test.want)
		}
		for _, member := range result.GroupMembers {
			if member.Remote != (member.StorageID == remote) {
				t.Errorf("%s: member %q has Remote %t", test.name, member.Path, member.Remote)
			}
		}
	}
}

// testQueryPages reads every row in each order a page at a time, each page
// after the last row of the one before, as a cursor carries it: the pages
// hold every row once and in order, each with the total of them all and
// the limit's number of rows while more follow, and the key of its last
// row's registration (PathQueryResult.LastRegistration). Some orders keep
// only the rows that meet a tag filter or a PathCondition a store checks
// row by row.
//
// The orders are pathcond.PathQuerySortField's and PathSort's in the HTTP
// contract: paths and text by bytes; an attribute's or a tag's numbers
// by value before its text, a boolean as the text true or false; rows
// with no value last either way, and rows equal in the order by storage
// and then path, ascending either way.
func testQueryPages(t *testing.T, s *suite) {
	q := newQueryRecord(t, s)
	rowRegisteredAt := map[string]time.Time{}
	for _, row := range queryRows {
		rowRegisteredAt[row.storage+" "+row.path] = at(row.at)
	}
	every := q.tie("lake ", "lake a/", "lake a/x", "disk ", "disk B", "disk a", "disk a/b", "disk b", "disk c")
	backward := slices.Clone(every)
	slices.Reverse(backward)
	for _, test := range []struct {
		name         string
		field        storage.PathQuerySortField
		key          string
		descending   bool
		missing      []string
		registeredAt storage.TimeRange
		condition    storage.PathCondition
		want         []string
	}{
		{name: "Path", field: storage.PathQuerySortPath, want: every},
		{name: "PathDescending", field: storage.PathQuerySortPath, descending: true, want: backward},
		{name: "RegisteredAt", field: storage.PathQuerySortRegisteredAt, want: slices.Concat(
			q.tie("lake ", "disk "), q.tie("lake a/x", "disk a/b"), q.tie("lake a/", "disk B", "disk b"), []string{"disk a", "disk c"})},
		{name: "RegisteredAtDescending", field: storage.PathQuerySortRegisteredAt, descending: true, want: slices.Concat(
			[]string{"disk c", "disk a"}, q.tie("lake a/", "disk B", "disk b"), q.tie("lake a/x", "disk a/b"), q.tie("lake ", "disk "))},
		{name: "RegisteredAtTiedWindow", field: storage.PathQuerySortRegisteredAt, registeredAt: storage.TimeRange{GTE: new(at(2)), LT: new(at(3)), Given: true}, want: q.tie("lake a/", "disk B", "disk b")},
		{name: "RegisteredAtTiedWindowDescending", field: storage.PathQuerySortRegisteredAt, descending: true, registeredAt: storage.TimeRange{GTE: new(at(2)), LT: new(at(3)), Given: true}, want: q.tie("lake a/", "disk B", "disk b")},
		{name: "Size", field: storage.PathQuerySortSize, want: slices.Concat(
			[]string{"lake a/x", "disk c", "lake a/", "disk a", "lake ", "disk B"}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "SizeDescending", field: storage.PathQuerySortSize, descending: true, want: slices.Concat(
			[]string{"disk B", "lake ", "disk a", "lake a/", "disk c", "lake a/x"}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "ShownBytes", field: storage.PathQuerySortShownBytes, want: slices.Concat(
			[]string{"lake a/x", "lake a/", "disk a", "lake ", "disk B"}, q.tie("disk ", "disk a/b", "disk b", "disk c"))},
		{name: "SizeBytes", field: storage.PathQuerySortSizeBytes, want: slices.Concat(
			[]string{"lake a/x", "disk c", "lake a/", "disk B", "disk a", "lake "}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "SizeBytesDescending", field: storage.PathQuerySortSizeBytes, descending: true, want: slices.Concat(
			[]string{"lake ", "disk a", "disk B", "lake a/", "disk c", "lake a/x"}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "AllocatedBytes", field: storage.PathQuerySortAllocatedBytes, want: slices.Concat(
			[]string{"disk a", "disk B"}, q.tie("lake ", "lake a/", "lake a/x", "disk ", "disk a/b", "disk b", "disk c"))},
		{name: "AllocatedBytesDescending", field: storage.PathQuerySortAllocatedBytes, descending: true, want: slices.Concat(
			[]string{"disk B", "disk a"}, q.tie("lake ", "lake a/", "lake a/x", "disk ", "disk a/b", "disk b", "disk c"))},
		{name: "FileCount", field: storage.PathQuerySortFileCount, want: slices.Concat(
			q.tie("lake a/x", "disk B", "disk c"), []string{"disk a", "lake a/", "lake "}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "StatsCount", field: storage.PathQuerySortStatsCount, want: slices.Concat(
			[]string{"disk a", "lake a/", "lake "}, q.tie("lake a/x", "disk ", "disk B", "disk a/b", "disk b", "disk c"))},
		{name: "ObservedAt", field: storage.PathQuerySortObservedAt, want: []string{
			"disk a", "lake a/", "disk a/b", "disk B", "lake a/x", "disk b", "disk c", "lake ", "disk "}},
		{name: "ObservedAtDescending", field: storage.PathQuerySortObservedAt, descending: true, want: []string{
			"lake ", "disk c", "disk b", "lake a/x", "disk B", "disk a/b", "lake a/", "disk a", "disk "}},
		{name: "ModifiedAt", field: storage.PathQuerySortModifiedAt, want: slices.Concat(
			[]string{"lake a/x", "disk c", "disk a", "lake a/", "disk B", "lake "}, q.tie("disk ", "disk a/b", "disk b"))},
		{name: "NumberAttribute", field: storage.PathQuerySortAttribute, key: "n", want: slices.Concat(
			[]string{"lake a/", "disk a", "disk b"}, q.tie("lake ", "lake a/x", "disk ", "disk B", "disk a/b", "disk c"))},
		{name: "NumberAttributeDescending", field: storage.PathQuerySortAttribute, key: "n", descending: true, want: slices.Concat(
			[]string{"disk b", "disk a", "lake a/"}, q.tie("lake ", "lake a/x", "disk ", "disk B", "disk a/b", "disk c"))},
		{name: "MixedAttribute", field: storage.PathQuerySortAttribute, key: "s", want: slices.Concat(
			[]string{"disk b", "disk B", "disk c"}, q.tie("lake a/x", "disk a/b"), q.tie("lake ", "lake a/", "disk ", "disk a"))},
		{name: "MixedAttributeDescending", field: storage.PathQuerySortAttribute, key: "s", descending: true, want: slices.Concat(
			q.tie("lake a/x", "disk a/b"), []string{"disk c", "disk B", "disk b"}, q.tie("lake ", "lake a/", "disk ", "disk a"))},
		{name: "Tag", field: storage.PathQuerySortTag, key: "tier", want: slices.Concat(
			[]string{"disk B", "disk a", "disk a/b", "disk b"}, q.tie("lake ", "lake a/", "lake a/x", "disk ", "disk c"))},
		{name: "TagDescending", field: storage.PathQuerySortTag, key: "tier", descending: true, want: slices.Concat(
			[]string{"disk b", "disk a", "disk a/b", "disk B"}, q.tie("lake ", "lake a/", "lake a/x", "disk ", "disk c"))},
		{name: "RegisteredAtWithoutTeam", field: storage.PathQuerySortRegisteredAt, descending: true, missing: []string{"team"}, want: slices.Concat(
			[]string{"disk c"}, q.tie("disk B", "disk b"), q.tie("lake ", "disk "))},
		{name: "PathWithoutTeam", field: storage.PathQuerySortPath, missing: []string{"team"}, want: q.tie("lake ", "disk ", "disk B", "disk b", "disk c")},
		{name: "PathWhereRefreshed", field: storage.PathQuerySortPath, condition: refreshed, want: q.tie(
			"lake ", "lake a/", "lake a/x", "disk B", "disk a", "disk a/b", "disk b", "disk c")},
		{name: "ShownBytesDescendingWhereRefreshed", field: storage.PathQuerySortShownBytes, descending: true, condition: refreshed, want: slices.Concat(
			[]string{"disk B", "lake ", "disk a", "lake a/", "lake a/x"}, q.tie("disk a/b", "disk b", "disk c"))},
		{name: "ObservedAtWithoutTeamWhereRefreshed", field: storage.PathQuerySortObservedAt, missing: []string{"team"}, condition: refreshed, want: []string{
			"disk B", "disk b", "disk c", "lake "}},
		{name: "NumberAttributeWhereRefreshed", field: storage.PathQuerySortAttribute, key: "n", condition: refreshed, want: slices.Concat(
			[]string{"lake a/", "disk a", "disk b"}, q.tie("lake ", "lake a/x", "disk B", "disk a/b", "disk c"))},
	} {
		for _, limit := range []int{1, 3} {
			request := storage.PathQuery{SortField: test.field, SortKey: test.key, Limit: limit, Filter: storage.PathFilter{Descending: test.descending, TagsMissing: test.missing, RegisteredAt: test.registeredAt, Condition: test.condition}}
			got := readPages(t, len(test.want), func(page int) ([]string, bool) {
				result := q.query(request)
				wantPage(t, test.name, len(test.want), limit, len(result.Records), result.Total, result.HasMore)
				if test.field == storage.PathQuerySortRegisteredAt {
					for _, record := range result.Records {
						wantTime := rowRegisteredAt[q.name(record)]
						if !record.RegisteredAt.Equal(wantTime) {
							t.Errorf("%s by %d: page %d %s RegisteredAt = %v, want %v", test.name, limit, page, q.name(record), record.RegisteredAt, wantTime)
						}
					}
				}
				if result.HasMore {
					last := result.Records[len(result.Records)-1]
					id, _ := last.StorageID.Storage()
					if key := q.state(id, last.Path).RegistrationKey; result.LastRegistration != key {
						t.Errorf("%s by %d: page %d LastRegistration = %d, want %d", test.name, limit, page, result.LastRegistration, key)
					}
					if test.field == storage.PathQuerySortRegisteredAt {
						wantTime := rowRegisteredAt[q.name(last)]
						if result.LastKey.Time == nil || !result.LastKey.Time.Equal(wantTime) {
							t.Errorf("%s by %d: page %d LastKey.Time = %v, want %v", test.name, limit, page, result.LastKey.Time, wantTime)
						}
					}
					request.AfterStorage, request.AfterPath, request.AfterKey = &id, last.Path, result.LastKey
				}
				return q.names(result.Records), result.HasMore
			})
			if !same(got, test.want) {
				t.Errorf("%s by %d: pages = %q, want %q", test.name, limit, got, test.want)
			}
		}
	}
}

// testQueryFilters reads the rows each filter keeps; the pages test owns their
// order. A bound on a figure or time keeps the rows that have it at or above
// GTE and below LT, and none that lack it, as storage.PathFilter states; each
// bound has a row at it. A bound on a time is the instant it names to the
// nanosecond (TimestampInput in the HTTP contract). Terms are literal and fold
// ASCII case (PathFilter in the HTTP contract). A PathCondition keeps the rows
// the other members select that it matches.
func testQueryFilters(t *testing.T, s *suite) {
	q := newQueryRecord(t, s)
	disk := []extid.StorageID{q.disk}
	bytes := func(gte, lt int64) storage.ByteRange { return storage.ByteRange{GTE: &gte, LT: &lt, Given: true} }
	times := func(gte, lt int) storage.TimeRange {
		return storage.TimeRange{GTE: new(at(gte)), LT: new(at(lt)), Given: true}
	}
	seconds := storage.TimeRange{GTE: new(at(1).Truncate(time.Second)), LT: new(at(3).Truncate(time.Second)), Given: true}
	past := storage.TimeRange{GTE: new(at(1).Add(time.Nanosecond)), LT: new(at(3).Add(time.Nanosecond)), Given: true}
	for _, test := range []struct {
		name  string
		query storage.PathQuery
		want  []string
	}{
		{"None", storage.PathQuery{}, []string{"lake ", "lake a/", "lake a/x", "disk ", "disk B", "disk a", "disk a/b", "disk b", "disk c"}},
		{"MatchNoStorage", storage.PathQuery{Filter: storage.PathFilter{MatchNoStorage: true}}, nil},
		{"Storage", storage.PathQuery{Filter: storage.PathFilter{StorageIDs: disk}}, []string{"disk ", "disk B", "disk a", "disk a/b", "disk b", "disk c"}},
		{"Ancestor", storage.PathQuery{Filter: storage.PathFilter{StorageIDs: disk, Ancestor: new("a")}}, []string{"disk a", "disk a/b"}},
		{"StrictlyUnder", storage.PathQuery{Filter: storage.PathFilter{StorageIDs: disk, Ancestor: new("a"), StrictlyUnder: true}}, []string{"disk a/b"}},
		{"AncestorInEveryStorage", storage.PathQuery{Filter: storage.PathFilter{Ancestor: new("a")}}, []string{"lake a/", "lake a/x", "disk a", "disk a/b"}},
		{"DirectTags", storage.PathQuery{Filter: storage.PathFilter{DirectTags: map[string][]string{"tier": {"10", "gold"}}}}, []string{"disk a", "disk b"}},
		{"EffectiveTags", storage.PathQuery{Tags: map[string][]string{"team": {"ops", "data"}}}, []string{"lake a/", "lake a/x", "disk a", "disk a/b"}},
		{"TagsMissing", storage.PathQuery{Filter: storage.PathFilter{TagsMissing: []string{"team"}}}, []string{"lake ", "disk ", "disk B", "disk b", "disk c"}},
		{"RegisteredAt", storage.PathQuery{Filter: storage.PathFilter{RegisteredAt: times(1, 3)}}, []string{"lake a/", "lake a/x", "disk B", "disk a/b", "disk b"}},
		{"RegisteredAtWholeSeconds", storage.PathQuery{Filter: storage.PathFilter{RegisteredAt: seconds}}, []string{"lake a/", "lake a/x", "disk B", "disk a/b", "disk b"}},
		{"RegisteredAtPastAnInstant", storage.PathQuery{Filter: storage.PathFilter{RegisteredAt: past}}, []string{"lake a/", "disk B", "disk a", "disk b"}},
		{"TermInPath", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"A/"}}}, []string{"lake a/", "lake a/x", "disk a/b"}},
		{"TermInDescription", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"NIGHTLY"}}}, []string{"disk a/b"}},
		{"TermInTagValue", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"data"}}}, []string{"lake a/"}},
		{"EveryTerm", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"a", "runs"}}}, []string{"disk a/b"}},
		{"PercentIsLiteral", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"%"}}}, nil},
		{"UnderscoreIsLiteral", storage.PathQuery{Filter: storage.PathFilter{Terms: []string{"a_b"}}}, []string{"disk b"}},
		{"Size", storage.PathQuery{Filter: storage.PathFilter{Size: bytes(20, 900)}}, []string{"lake a/", "disk c"}},
		{"SizeBytes", storage.PathQuery{Filter: storage.PathFilter{SizeBytes: bytes(50, 1200)}}, []string{"lake a/", "disk B", "disk a"}},
		{"AllocatedBytes", storage.PathQuery{Filter: storage.PathFilter{AllocatedBytes: bytes(900, 10000)}}, []string{"disk a"}},
		{"AllocatedBytesGiven", storage.PathQuery{Filter: storage.PathFilter{AllocatedBytes: storage.ByteRange{Given: true}}}, []string{"disk B", "disk a"}},
		{"ShownBytes", storage.PathQuery{Filter: storage.PathFilter{ShownBytes: bytes(50, 10000)}}, []string{"lake ", "lake a/", "disk a"}},
		{"FileCount", storage.PathQuery{Filter: storage.PathFilter{FileCount: bytes(1, 12)}}, []string{"lake a/x", "disk B", "disk a", "disk c"}},
		{"ObservedAt", storage.PathQuery{Filter: storage.PathFilter{ObservedAt: times(13, 16)}}, []string{"lake a/x", "disk B", "disk a/b"}},
		{"ObservedAtGiven", storage.PathQuery{Filter: storage.PathFilter{ObservedAt: storage.TimeRange{Given: true}}}, []string{"lake ", "lake a/", "lake a/x", "disk B", "disk a", "disk a/b", "disk b", "disk c"}},
		{"ModifiedAt", storage.PathQuery{Filter: storage.PathFilter{ModifiedAt: times(5, 7)}}, []string{"disk a", "disk c"}},
		{"NeverOrAbsent", storage.PathQuery{Filter: storage.PathFilter{Observed: []storage.ObservedState{storage.ObservedNever, storage.ObservedAbsent}}}, []string{"disk ", "disk a/b"}},
		{"Truncated", storage.PathQuery{Filter: storage.PathFilter{Observed: []storage.ObservedState{storage.ObservedTruncated}}}, []string{"disk a"}},
		{"Full", storage.PathQuery{Filter: storage.PathFilter{Observed: []storage.ObservedState{storage.ObservedFull}}}, []string{"lake ", "lake a/", "lake a/x", "disk B", "disk b", "disk c"}},
		{"ConditionOnFacts", storage.PathQuery{Filter: storage.PathFilter{Condition: rowCondition{facts: true, keep: func(row storage.ConditionRow) bool {
			return row.Facts != nil && row.Facts.ShownBytes != nil && *row.Facts.ShownBytes >= 1200
		}}}}, []string{"lake ", "disk B"}},
		{"ConditionWithoutTeam", storage.PathQuery{Filter: storage.PathFilter{TagsMissing: []string{"team"}, Condition: refreshed}}, []string{"lake ", "disk B", "disk b", "disk c"}},
		{"ConditionWithTags", storage.PathQuery{Tags: map[string][]string{"team": {"data"}}, Filter: storage.PathFilter{Condition: refreshed}}, []string{"lake a/", "lake a/x"}},
		{"ConditionOnEffectiveTags", storage.PathQuery{Filter: storage.PathFilter{Condition: rowCondition{tags: []string{"team"}, keep: func(row storage.ConditionRow) bool {
			return row.Tags["team"] == "ops"
		}}}}, []string{"disk a", "disk a/b"}},
		{"ConditionOnDirectTags", storage.PathQuery{Filter: storage.PathFilter{Condition: rowCondition{direct: []string{"team"}, keep: func(row storage.ConditionRow) bool {
			return row.DirectTags["team"] != ""
		}}}}, []string{"lake a/", "disk a"}},
		{"ConditionOnPathAndAttributes", storage.PathQuery{Filter: storage.PathFilter{Condition: rowCondition{attributes: []string{"n"}, keep: func(row storage.ConditionRow) bool {
			return strings.HasPrefix(row.Path, "a") || row.Attributes["n"] == 10.0
		}}}}, []string{"lake a/", "lake a/x", "disk a", "disk a/b", "disk b"}},
	} {
		result := q.query(test.query)
		wantSameSet(t, test.name, q.names(result.Records), test.want, func(name string) string { return name })
		if result.Total != int64(len(test.want)) {
			t.Errorf("%s: total %d, want %d", test.name, result.Total, len(test.want))
		}
	}

	// Sub-microsecond bounds against microsecond-precision stored instants:
	// for rows stored at T and T+1us, bounds at T+1ns and T+999ns must agree
	// across every store implementation (v >= b iff v >= CeilInstant(b),
	// v < b iff v < CeilInstant(b)), rather than truncating T+1ns down to T.
	t.Run("SubMicrosecondBounds", func(t *testing.T) {
		r := newRecord(t, s)
		id := r.addFilesystem("file:///mnt/micro", nil)
		t0 := at(10)
		t1 := t0.Add(time.Microsecond)
		maxNano := time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)

		observeAt := func(path string, instant time.Time) {
			r.register(id, path, storage.RegisterPathInput{}, instant)
			r.observe(id, path, storage.ObservationRecord{
				Kind:       observation.KindFile,
				Coverage:   observation.CoverageFull,
				Source:     storage.ObservationSourceLive,
				Exact:      &storage.ExactRecord{Bytes: 10, SizeBytes: new(int64(10)), ModifiedAt: new(instant)},
				ObservedAt: instant,
			})
		}
		observeAt("p/at-t", t0)
		observeAt("p/at-t-plus-1us", t1)
		// Register an unobserved path as well so LT_MaxNano (which drops LT
		// and keeps only Given) proves stores still exclude NULL ObservedAt
		// and ModifiedAt while including non-null RegisteredAt.
		r.register(id, "p/never", storage.RegisterPathInput{}, t0.Add(-time.Minute))

		boundCases := []struct {
			name    string
			r       storage.TimeRange
			want    []string
			wantReg []string // overrides want for RegisteredAt when non-nil
		}{
			{"GTE_T", storage.TimeRange{GTE: new(t0), Given: true}, []string{"p/at-t", "p/at-t-plus-1us"}, nil},
			{"GTE_T_plus_1ns", storage.TimeRange{GTE: new(t0.Add(time.Nanosecond)), Given: true}, []string{"p/at-t-plus-1us"}, nil},
			{"GTE_T_plus_999ns", storage.TimeRange{GTE: new(t0.Add(999 * time.Nanosecond)), Given: true}, []string{"p/at-t-plus-1us"}, nil},
			{"GTE_T_plus_1us", storage.TimeRange{GTE: new(t1), Given: true}, []string{"p/at-t-plus-1us"}, nil},
			{"GTE_T_plus_1us_1ns", storage.TimeRange{GTE: new(t1.Add(time.Nanosecond)), Given: true}, nil, nil},
			{"LT_T", storage.TimeRange{LT: new(t0), Given: true}, nil, []string{"p/never"}},
			{"LT_T_plus_1ns", storage.TimeRange{LT: new(t0.Add(time.Nanosecond)), Given: true}, []string{"p/at-t"}, []string{"p/never", "p/at-t"}},
			{"LT_T_plus_999ns", storage.TimeRange{LT: new(t0.Add(999 * time.Nanosecond)), Given: true}, []string{"p/at-t"}, []string{"p/never", "p/at-t"}},
			{"LT_T_plus_1us", storage.TimeRange{LT: new(t1), Given: true}, []string{"p/at-t"}, []string{"p/never", "p/at-t"}},
			{"LT_T_plus_1us_1ns", storage.TimeRange{LT: new(t1.Add(time.Nanosecond)), Given: true}, []string{"p/at-t", "p/at-t-plus-1us"}, []string{"p/never", "p/at-t", "p/at-t-plus-1us"}},
			{"Exact_T", storage.TimeRange{GTE: new(t0), LT: new(t0.Add(time.Nanosecond)), Given: true}, []string{"p/at-t"}, nil},
			{"Empty_SubMicro", storage.TimeRange{GTE: new(t0.Add(time.Nanosecond)), LT: new(t0.Add(999 * time.Nanosecond)), Given: true}, nil, nil},
			{"Between_1ns_And_1us_1ns", storage.TimeRange{GTE: new(t0.Add(time.Nanosecond)), LT: new(t1.Add(time.Nanosecond)), Given: true}, []string{"p/at-t-plus-1us"}, nil},
			{"GTE_MaxNano", storage.TimeRange{GTE: new(maxNano), Given: true}, nil, nil},
			{"LT_MaxNano", storage.TimeRange{LT: new(maxNano), Given: true}, []string{"p/at-t", "p/at-t-plus-1us"}, []string{"p/never", "p/at-t", "p/at-t-plus-1us"}},
		}

		fields := []struct {
			name string
			set  func(*storage.PathFilter, storage.TimeRange)
		}{
			{"ObservedAt", func(f *storage.PathFilter, tr storage.TimeRange) { f.ObservedAt = tr }},
			{"ModifiedAt", func(f *storage.PathFilter, tr storage.TimeRange) { f.ModifiedAt = tr }},
			{"RegisteredAt", func(f *storage.PathFilter, tr storage.TimeRange) { f.RegisteredAt = tr }},
		}

		for _, field := range fields {
			for _, tc := range boundCases {
				filter := storage.PathFilter{StorageIDs: []extid.StorageID{id}, Ancestor: new("p")}
				field.set(&filter, tc.r)
				result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: filter, Limit: 10})
				if err != nil {
					t.Fatalf("%s/%s: QueryPaths = %v", field.name, tc.name, err)
				}
				var got []string
				for _, rec := range result.Records {
					got = append(got, rec.Path)
				}
				want := tc.want
				if field.name == "RegisteredAt" && tc.wantReg != nil {
					want = tc.wantReg
				}
				label := field.name + "/" + tc.name
				wantSameSet(t, label, got, want, func(path string) string { return path })
				if result.Total != int64(len(want)) {
					t.Errorf("%s: total %d, want %d", label, result.Total, len(want))
				}
			}
		}
	})
}

// testConditionRows reads what a PathCondition is shown of each row of a
// storage it is checked on (pathcond.ConditionRow): the row's path, its
// effective values of the tag keys the condition reads and the values of
// the direct tag keys set on it, its values of the attribute keys, a
// number as a float64, and the facts of its registration and observation,
// a figure or time it has none of nil.
func testConditionRows(t *testing.T, s *suite) {
	q := newQueryRecord(t, s)
	manual := storage.RegisteredManually
	want := map[extid.StorageID]map[string]storage.ConditionRow{
		q.lake: {
			"": {Path: "", Facts: &storage.PathFacts{ShownBytes: new(int64(1200)), SizeBytes: new(int64(1200)), FileCount: new(int64(100)),
				ModifiedAt: new(at(9)), RefreshedAt: new(at(20)), RegisteredAt: at(0), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
			"a/": {Path: "a/", Tags: tags("team", "data"), Attributes: map[string]any{"n": 1.5}, Facts: &storage.PathFacts{ShownBytes: new(int64(50)), SizeBytes: new(int64(50)), FileCount: new(int64(12)),
				ModifiedAt: new(at(7)), RefreshedAt: new(at(12)), RegisteredAt: at(2), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
			"a/x": {Path: "a/x", Tags: tags("team", "data"), Attributes: map[string]any{"s": "x"}, Facts: &storage.PathFacts{ShownBytes: new(int64(9)), SizeBytes: new(int64(9)), FileCount: new(int64(1)),
				ModifiedAt: new(at(3)), RefreshedAt: new(at(15)), RegisteredAt: at(1), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
		},
		q.disk: {
			"": {Path: "", Facts: &storage.PathFacts{RegisteredAt: at(0), Refresh: storage.ObservedNever, RegistrationMethod: manual}},
			"B": {Path: "B", DirectTags: tags("tier", "9"), Attributes: map[string]any{"s": "Y"}, Facts: &storage.PathFacts{ShownBytes: new(int64(10000)), SizeBytes: new(int64(70)), AllocatedBytes: new(int64(10000)), FileCount: new(int64(1)),
				ModifiedAt: new(at(8)), RefreshedAt: new(at(14)), RegisteredAt: at(2), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
			"a": {Path: "a", Tags: tags("team", "ops"), DirectTags: tags("tier", "10"), Attributes: map[string]any{"n": 2.0}, Facts: &storage.PathFacts{ShownBytes: new(int64(900)), SizeBytes: new(int64(300)), AllocatedBytes: new(int64(900)), FileCount: new(int64(3)),
				ModifiedAt: new(at(6)), RefreshedAt: new(at(11)), RegisteredAt: at(3), Refresh: storage.ObservedTruncated, RegistrationMethod: manual}},
			"a/b": {Path: "a/b", Tags: tags("team", "ops"), Attributes: map[string]any{"s": "x"}, Facts: &storage.PathFacts{
				RefreshedAt: new(at(13)), RegisteredAt: at(1), Refresh: storage.ObservedAbsent, RegistrationMethod: manual}},
			"b": {Path: "b", DirectTags: tags("tier", "gold"), Attributes: map[string]any{"n": 10.0, "s": 7.0}, Facts: &storage.PathFacts{
				RefreshedAt: new(at(16)), RegisteredAt: at(2), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
			"c": {Path: "c", Attributes: map[string]any{"s": false}, Facts: &storage.PathFacts{SizeBytes: new(int64(20)), FileCount: new(int64(1)),
				ModifiedAt: new(at(5)), RefreshedAt: new(at(17)), RegisteredAt: at(4), Refresh: storage.ObservedFull, RegistrationMethod: manual}},
		},
	}
	for id, rows := range want {
		shown := map[string]storage.ConditionRow{}
		condition := rowCondition{
			tags:       []string{"team"},
			direct:     []string{"tier"},
			attributes: []string{"n", "s"},
			facts:      true,
			keep:       func(storage.ConditionRow) bool { return true },
			shown:      shown,
		}
		q.query(storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Condition: condition}})
		wantSame(t, "the rows "+id.String()+"'s condition was shown", shown, rows)
	}
}

// member is the GroupMember of row in a query that groups by keys and
// reads attributes, as the test wrote it: its storage, path, registration
// time and observation, its effective value of each key and its value of
// each attribute, nil for none.
func (q queryRecord) member(row queryRow, keys, attributes []string) storage.GroupMember {
	member := storage.GroupMember{StorageID: q.id(row), Path: row.path, RegisteredAt: at(row.at), Observation: row.seen}
	for _, key := range keys {
		var value *string
		if effective, ok := row.effective[key]; ok {
			value = &effective
		}
		member.Values = append(member.Values, value)
	}
	for _, key := range attributes {
		member.Attributes = append(member.Attributes, row.attributes[key])
	}
	return member
}

// testQueryGroups reads the members of a query's groups and summary
// (PathQuery.GroupKeys and Summary) in a record with no inventory in use:
// every row the query matches, each once, whatever its page holds or
// whether it reads one (SkipItems), with its registration time, its
// observation, its effective value of each group key and its value of
// each group attribute, in their orders, a number as a float64 and nil
// for none, in no stated order. A group key the query leaves unfiltered
// (GroupUnfilteredKeys) adds the rows that fail only that key's
// conditions, its tags and the part of the PathCondition that reads it
// alone, as members of its group only (GroupOnly). A grouped query's page
// holds the rows it matches, as one that is not grouped does, and no
// storage of a member has an inventory in use.
func testQueryGroups(t *testing.T, s *suite) {
	q := newQueryRecord(t, s)
	team := []string{"team"}
	every := []string{"lake ", "lake a/", "lake a/x", "disk ", "disk B", "disk a", "disk a/b", "disk b", "disk c"}
	opsRefreshed := rowCondition{tags: team, facts: true, alone: "team", without: wasRefreshed, keep: func(row storage.ConditionRow) bool {
		return row.Tags["team"] == "ops" && wasRefreshed(row)
	}}
	aboveOne := attributeCondition{
		rowCondition: rowCondition{attributes: []string{"n"}, keep: func(row storage.ConditionRow) bool {
			n, number := row.Attributes["n"].(float64)
			return number && n > 1
		}},
		terms: []storage.AttributeTerm{{Key: "n", Operator: ">", Bound: 1.0}},
	}
	for _, test := range []struct {
		name  string
		query storage.PathQuery
		// want are the rows the query matches, and page those of its page.
		want, page []string
		// only are the members of the team group alone.
		only []string
	}{
		{"Every", storage.PathQuery{GroupKeys: []string{"team", "tier"}, GroupAttributes: []string{"n", "s"}, Limit: 2}, every, q.tie(every...)[:2], nil},
		{"SkipItems", storage.PathQuery{Summary: true, SkipItems: true, Limit: 2}, every, nil, nil},
		{"Filtered", storage.PathQuery{Summary: true, Filter: storage.PathFilter{StorageIDs: []extid.StorageID{q.disk}, TagsMissing: team, Condition: refreshed}}, []string{"disk B", "disk b", "disk c"}, nil, nil},
		{"Tags", storage.PathQuery{GroupKeys: team, Tags: map[string][]string{"team": {"ops"}}}, []string{"disk a", "disk a/b"}, nil, nil},
		{"UnfilteredTags", storage.PathQuery{GroupKeys: team, GroupUnfilteredKeys: team, Tags: map[string][]string{"team": {"ops"}},
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{q.disk}}},
			[]string{"disk a", "disk a/b"}, nil, []string{"disk ", "disk B", "disk b", "disk c"}},
		{"UnfilteredTagsAndCondition", storage.PathQuery{GroupKeys: team, GroupUnfilteredKeys: team, Tags: map[string][]string{"team": {"ops"}},
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{q.disk}, Condition: opsRefreshed}},
			[]string{"disk a", "disk a/b"}, nil, []string{"disk B", "disk b", "disk c"}},
		{"UnfilteredCondition", storage.PathQuery{GroupKeys: team, GroupUnfilteredKeys: team,
			Filter: storage.PathFilter{StorageIDs: []extid.StorageID{q.disk}, Condition: opsRefreshed}},
			[]string{"disk a", "disk a/b"}, nil, []string{"disk B", "disk b", "disk c"}},
		{"SelectedCondition", storage.PathQuery{GroupKeys: team, Filter: storage.PathFilter{StorageIDs: []extid.StorageID{q.disk}, Condition: aboveOne}},
			[]string{"disk a", "disk b"}, nil, nil},
	} {
		if test.page == nil && !test.query.SkipItems {
			test.page = test.want
		}
		result := q.query(test.query)
		var want []storage.GroupMember
		for _, row := range queryRows {
			if name := row.storage + " " + row.path; slices.Contains(test.want, name) || slices.Contains(test.only, name) {
				want = append(want, q.member(row, test.query.GroupKeys, test.query.GroupAttributes))
			}
		}
		name := func(member storage.GroupMember) string {
			return q.name(storage.PathRecord{StorageID: member.StorageID.Owner(), Path: member.Path})
		}
		wantSameSet(t, test.name+" members", result.GroupMembers, want, name)
		var only []string
		for index, member := range result.GroupMembers {
			if group, ok := result.GroupOnly[index]; ok {
				if group != "team" {
					t.Errorf("%s: %s is a member of %q alone, want team", test.name, name(member), group)
				}
				only = append(only, name(member))
			}
		}
		wantSameSet(t, test.name+" members of team alone", only, test.only, func(name string) string { return name })
		wantSameSet(t, test.name+" page", q.names(result.Records), test.page, func(name string) string { return name })
		if !test.query.SkipItems && result.Total != int64(len(test.want)) || len(result.InventoryInUse) != 0 {
			t.Errorf("%s: total %d with inventories in use %s, want %d and none", test.name, result.Total, format(result.InventoryInUse), len(test.want))
		}
	}
}

// testListPaths pages through the registered paths of one storage at and
// under an ancestor (server.Store's ListPaths) in each order, a page after
// the last position of the one before: every path once, in the order
// storage.PathList.ComparePositions states, by bytes, no value last and
// equal values by path ascending, with the total of them all, and the key
// of the last path's registration whenever more follow. Nearest keeps
// only the paths under the ancestor with no other registered path between
// them and it.
func testListPaths(t *testing.T, s *suite) {
	q := newQueryRecord(t, s)
	for _, test := range []struct {
		name string
		list storage.PathList
		want []string
	}{
		{"All", storage.PathList{Storage: q.disk}, []string{"", "B", "a", "a/b", "b", "c"}},
		{"Descending", storage.PathList{Storage: q.disk, Descending: true}, []string{"c", "b", "a/b", "a", "B", ""}},
		{"RegisteredAt", storage.PathList{Storage: q.disk, Sort: storage.PathSortRegisteredAt}, []string{"", "a/b", "B", "b", "a", "c"}},
		{"RegisteredAtDescending", storage.PathList{Storage: q.disk, Sort: storage.PathSortRegisteredAt, Descending: true}, []string{"c", "a", "B", "b", "a/b", ""}},
		{"ObservedAt", storage.PathList{Storage: q.disk, Sort: storage.PathSortObservedAt}, []string{"a", "a/b", "B", "b", "c", ""}},
		{"SizeBytes", storage.PathList{Storage: q.disk, Sort: storage.PathSortSizeBytes}, []string{"c", "B", "a", "", "a/b", "b"}},
		{"FileCount", storage.PathList{Storage: q.disk, Sort: storage.PathSortFileCount}, []string{"B", "c", "a", "", "a/b", "b"}},
		{"LastModifiedAtDescending", storage.PathList{Storage: q.disk, Sort: storage.PathSortLastModifiedAt, Descending: true}, []string{"B", "a", "c", "", "a/b", "b"}},
		{"AllocatedBytes", storage.PathList{Storage: q.disk, Sort: storage.PathSortAllocatedBytes}, []string{"a", "B", "", "a/b", "b", "c"}},
		{"ShownBytesDescending", storage.PathList{Storage: q.lake, Sort: storage.PathSortShownBytes, Descending: true}, []string{"", "a/", "a/x"}},
		{"Ancestor", storage.PathList{Storage: q.disk, Ancestor: "a"}, []string{"a", "a/b"}},
		{"Bucket", storage.PathList{Storage: q.lake, Ancestor: "a/"}, []string{"a/", "a/x"}},
		{"Nearest", storage.PathList{Storage: q.disk, Nearest: true}, []string{"B", "a", "b", "c"}},
		{"NearestUnderAnAncestor", storage.PathList{Storage: q.disk, Ancestor: "a", Nearest: true}, []string{"a/b"}},
		{"NearestInABucket", storage.PathList{Storage: q.lake, Nearest: true}, []string{"a/"}},
	} {
		for _, limit := range []int{1, 2, 10} {
			list := test.list
			list.Limit = limit
			got := readPages(t, len(test.want), func(page int) ([]string, bool) {
				result, err := q.store.ListPaths(q.ctx(), list)
				if err != nil {
					t.Fatalf("%s: ListPaths = %v", test.name, err)
				}
				wantPage(t, test.name, len(test.want), limit, len(result.Records), result.Total, result.HasMore)
				var paths []string
				for _, record := range result.Records {
					paths = append(paths, record.Path)
				}
				if result.HasMore {
					last := paths[len(paths)-1]
					if key := q.state(list.Storage, last).RegistrationKey; result.LastRegistration != key || result.Last.Path != last {
						t.Errorf("%s by %d: page %d ends at %q with key %d, want %q with %d", test.name, limit, page, result.Last.Path, result.LastRegistration, last, key)
					}
					list.After = new(result.Last)
				}
				return paths, result.HasMore
			})
			if !same(got, test.want) {
				t.Errorf("%s by %d: ListPaths = %q, want %q", test.name, limit, got, test.want)
			}
		}
	}
}

// testQueryPageTags reads a page of a storage's paths with the tags that
// apply to them (PathQuery.IncludeTags): a tag on an ancestor that every
// path of the page shares is given once.
func testQueryPageTags(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "", storage.RegisterPathInput{Tags: tags("team", "core")}, at(1))
	for _, path := range []string{"a", "a/b", "a/c"} {
		r.register(id, path, storage.RegisterPathInput{}, at(1))
	}

	result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}}, Limit: 100, IncludeTags: true})
	if err != nil {
		t.Fatalf("QueryPaths = %v", err)
	}
	wantSame(t, "QueryPaths tags", result.Tags[id.String()], []storage.TagRecord{{Path: "", Key: "team", Value: "core"}})
}

// testQueryPath scopes a path query to one path of a Filesystem
// (PathFilter.Path): the path and what is under it by whole components,
// not a sibling whose name begins with the path's, and a path with nothing
// under it alone.
func testQueryPath(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	for _, path := range []string{"runs/42", "runs/42/x", "runs/42-old", "runs/420"} {
		r.register(id, path, storage.RegisterPathInput{}, at(1))
	}

	for _, test := range []struct {
		path string
		want []string
	}{
		{"runs/42", []string{"runs/42", "runs/42/x"}},
		{"runs/42/x", []string{"runs/42/x"}},
	} {
		result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{id}, Path: new(test.path)}, Limit: 100})
		if err != nil {
			t.Fatalf("QueryPaths(%s) = %v", test.path, err)
		}
		var got []string
		for _, record := range result.Records {
			got = append(got, record.Path)
		}
		if !same(got, test.want) || result.Total != int64(len(test.want)) {
			t.Errorf("QueryPaths(%s) = %q of %d, want %q", test.path, got, result.Total, test.want)
		}
	}
}

// testQueryFacetsAndArrayCount verifies typed-bucket attribute facets
// (overlapping string-set counts, scalar strings sharing string buckets with
// set members, numbers and booleans distinct from same-spelled strings,
// FacetLimit + Truncated, request key order) and AttributeKeyCount.ArrayCount.
func testQueryFacetsAndArrayCount(t *testing.T, s *suite) {
	r := newRecord(t, s)
	id := r.addFilesystem("file:///mnt/a", nil)
	r.register(id, "p1", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"format": []string{"bam", "fastq"},
			"code":   137.0,
			"flag":   true,
		},
	}, at(1))
	r.register(id, "p2", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"format": "bam",
			"code":   "137",
			"flag":   "true",
		},
	}, at(2))
	r.register(id, "p3", storage.RegisterPathInput{
		Attributes: map[string]storage.AttributeValue{
			"format": []string{"fastq", "vcf"},
			"code":   137.0,
		},
	}, at(3))

	result, err := r.store.QueryPaths(r.ctx(), storage.PathQuery{
		Filter:            storage.PathFilter{StorageIDs: []extid.StorageID{id}},
		SkipItems:         true,
		ListAttributeKeys: true,
		IncludeFacets:     true,
		Facets:            []string{"format", "code", "flag", "absent"},
		FacetLimit:        2,
	})
	if err != nil {
		t.Fatalf("QueryPaths(facets) = %v", err)
	}

	wantKeys := []storage.AttributeKeyCount{
		{Key: "code", PathCount: 3, NumberCount: 2, StringCount: 1, ArrayCount: 0, Min: new(137.0), Max: new(137.0)},
		{Key: "flag", PathCount: 2, NumberCount: 0, StringCount: 1, ArrayCount: 0},
		{Key: "format", PathCount: 3, NumberCount: 0, StringCount: 1, ArrayCount: 2},
	}
	wantSame(t, "AttributeKeys", result.AttributeKeys, wantKeys)

	wantFacets := []storage.PathAttributeFacet{
		{
			Key: "format",
			Buckets: []storage.PathFacetBucket{
				{Value: "bam", PathCount: 2},
				{Value: "fastq", PathCount: 2},
			},
			Truncated: true,
		},
		{
			Key: "code",
			Buckets: []storage.PathFacetBucket{
				{Value: json.Number("137"), PathCount: 2},
				{Value: "137", PathCount: 1},
			},
			Truncated: false,
		},
		{
			Key: "flag",
			Buckets: []storage.PathFacetBucket{
				{Value: "true", PathCount: 1},
				{Value: true, PathCount: 1},
			},
			Truncated: false,
		},
		{
			Key:       "absent",
			Buckets:   []storage.PathFacetBucket{},
			Truncated: false,
		},
	}
	wantSame(t, "Facets", result.Facets, wantFacets)
}
