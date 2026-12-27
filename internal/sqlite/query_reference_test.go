// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// referenceSeeds is how many records TestQueryMatchesReference generates.
var referenceSeeds = flag.Int("seeds", 20, "records TestQueryMatchesReference generates and queries")

// TestQueryMatchesReference answers generated requests over generated
// records twice, with QueryPaths and with a slow reference that reads every
// row of paths, path_tags and path_attributes into Go and matches, orders
// and pages them the obvious way, and requires the same total, the same
// paths in the same order on every page, the same HasMore and LastKey, the
// same group members and the same attribute keys. Which storages a request
// reads, with a machine scope's subtrees and Varve's own folders, is
// selectedStorages' answer for both. -seeds sets how many records.
func TestQueryMatchesReference(t *testing.T) {
	seeds := *referenceSeeds
	if raceEnabled {
		seeds = min(seeds, 2)
	}
	for seed := range seeds {
		t.Run(fmt.Sprintf("seed%03d", seed), func(t *testing.T) {
			// Some seeds match effective tags in Go above a few runs, and
			// some flip between SQL and Go from one page to the next.
			defer func(limit int) { maxTagSpans = limit }(maxTagSpans)
			if seed%4 == 1 {
				maxTagSpans = 3
			}
			random := rand.New(rand.NewPCG(uint64(seed), 0x5eed))
			record := newReferenceRecord(t, random)
			if seed%4 == 3 {
				record.bounds = []int{maxTagSpans, 0}
			}
			for _, request := range record.requests(random) {
				record.check(t, request)
			}
		})
	}
}

var referenceBase = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

// referenceTime is one of few times, so that sort keys tie often.
func referenceTime(random *rand.Rand) time.Time {
	return referenceBase.Add(time.Duration(random.IntN(40)) * time.Minute)
}

// referenceRecord is a generated record and every row of it, by storage.
type referenceRecord struct {
	store  *Store
	ids    []extid.StorageID
	scopes []storage.MachineScope
	rows   map[int64][]*referenceRow
	direct map[int64]directTagIndex
	paths  []string
	// bounds, when set, are the maxTagSpans the pages of a paging take
	// in turn.
	bounds []int
}

// referenceRow is one row of paths with its attributes decoded.
type referenceRow struct {
	PK               int64
	Path             string
	Description      string
	RegisteredAt     time.Time
	Kind             string
	Coverage         string
	EntrySize        *int64
	EntryAllocated   *int64
	EntryModified    *time.Time
	SubtreeCount     *int64
	SubtreeSize      *int64
	SubtreeAllocated *int64
	SubtreeModified  *time.Time
	ObservedAt       *time.Time
	Attributes       map[string]any
}

var (
	referenceComponents = []string{"a", "b", "a-b", "a.b", "a0", "ab", "é", "usr", "local", "x"}
	referenceKeyParts   = []string{"a", "b", "a-b", "a.b", "a0", "é", "", "k"}
	referenceAttributes = []any{10.0, 25.0, 90.0, 12.5, 0.5, "high", "Low", "90", true, false}
	referenceLabels     = []string{"Raw Reads", "alpha", "Beta", "a_b", "a[b]", "x*y", "a?b"}
	referenceTerms      = []string{"a-b", "ALPHA", "raw", "usr/l", "%", "_", "b", "cpu", "Low", "x", "a.b/", "9", "5", "1"}
	referenceConditions = []string{
		`dense:x OR team:beta`,
		`-team:Alpha`,
		`@cpu:>20 OR sparse:v1`,
		`-@cpu:*`,
		`@label:a* OR path:*a-b*`,
		`(dense:y OR -sparse:*) @n:>=2`,
		`-dense:x OR @cpu:Low`,
		`size:>=100 OR team:beta`,
		`refresh:never,absent OR @n:>=4`,
		`-files:>=10 OR direct:dense:x`,
		`on_disk:<4097 OR file_size:>=70000`,
		`registered:>=2026-11-01T00:20:00Z OR -direct:team:*`,
		`modified:<2026-11-01T00:10:00Z OR rank:>2`,
		// SQL checks these whole, as their attribute conjuncts.
		`@cpu:>20`,
		`@cpu:10..90 @label:a*`,
		`@label:"Raw Reads",B* @cpu:*`,
		`@cpu:true,Low,90`,
		`@cpu:<"high"`,
		`@label:a[* @n:<=3`,
		`@label:*?b`,
		`@label:x\**`,
		`@label:*] @cpu:>=12.5 @cpu:<=90`,
		// SQL selects rows by the first, and Go checks the rest.
		`@n:2 -team:Alpha`,
		`@cpu:false,0.5 (dense:x OR direct:team:*)`,
		// SQL binds long lists as sets.
		`@n:` + referenceList("%d", 300) + `,2,4`,
		`@label:` + referenceList("id%d", 300) + `,alpha,"Raw Reads"`,
		`@label:` + referenceList("zz%d*", 300) + `,a*,x*`,
		`@cpu:` + referenceList("%d.5", 300) + `,90,Low,true -team:Alpha`,
	}
	referenceRanks = []string{"2", "10", "1.0", "1", "-3", "a", "B", "1e2"}
)

// referenceList is count values of format, from 100 on.
func referenceList(format string, count int) string {
	values := make([]string, count)
	for index := range values {
		values[index] = fmt.Sprintf(format, 100+index)
	}

	return strings.Join(values, ",")
}

func newReferenceRecord(t *testing.T, random *rand.Rand) *referenceRecord {
	t.Helper()
	ctx := context.Background()
	store := testStore(t)
	record := &referenceRecord{store: store, rows: map[int64][]*referenceRow{}, direct: map[int64]directTagIndex{}}

	// The machine's root volume holds usr, whose usr/local a firmlink
	// writes to the Data volume, so a scope at /usr covers usr less
	// usr/local on the root volume.
	group := &storage.BootVolumeGroup{Firmlinks: []storagepath.Firmlink{{MachinePath: "/usr/local", FilesystemPath: "usr/local"}}}
	for _, filesystem := range []struct {
		id      byte
		locator string
		group   *storage.BootVolumeGroup
	}{
		{id: 1, locator: "file:///"},
		{id: 2, locator: "file:///System/Volumes/Data", group: group},
	} {
		added, err := store.AddFilesystem(ctx, bootAddition(filesystem.id, filesystem.locator, filesystem.group, false, referenceBase))
		if err != nil {
			t.Fatal(err)
		}
		record.ids = append(record.ids, added.Resource.ID())
	}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{3}}}
	addTestBucket(t, store, storage.BucketRecord{ID: bucket.Payload, Slug: "archive", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "archive", CreatedAt: referenceBase, UpdatedAt: referenceBase})
	record.ids = append(record.ids, bucket)
	machine := extid.NewMachineID(testOwnMachine.ID)
	for _, path := range []string{"/", "/usr", "/usr/local", "/a", "/System/Volumes/Data/a"} {
		record.scopes = append(record.scopes, storage.MachineScope{ID: machine, Path: path})
	}

	count := 300 + random.IntN(2701)
	for index, id := range record.ids {
		paths := map[string]bool{"": true}
		for len(paths) < count/len(record.ids) {
			paths[referencePath(random, id.Type)] = true
		}
		if index == 0 {
			// Varve's home is home, the folder of its tagged row.
			paths["home"], paths["home/x"] = true, true
		}
		writes := make([]storage.RegistrationWrite, 0, len(paths))
		for _, path := range slices.Sorted(maps.Keys(paths)) {
			writes = append(writes, storage.RegistrationWrite{Path: path, Input: referenceInput(random)})
		}
		if index == 0 {
			writes = append(writes, storage.RegistrationWrite{Path: "home/db", Input: storage.RegisterPathInput{Tags: map[string]string{storage.OwnContentsTag: "database"}}})
		}
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, writes, referenceBase); err != nil {
			t.Fatal(err)
		}
		for path := range paths {
			record.paths = append(record.paths, path)
		}
	}
	slices.Sort(record.paths)
	record.observe(t, random)
	record.load(t)

	return record
}

// referencePath is a path of one to six components, which for a Bucket
// may be empty, so that a key holds // or begins with /, and may end in a
// delimiter.
func referencePath(random *rand.Rand, kind extid.Type) string {
	parts := referenceComponents
	if kind == extid.Bucket {
		parts = referenceKeyParts
	}
	components := make([]string, 1+random.IntN(6))
	for index := range components {
		components[index] = parts[random.IntN(len(parts))]
	}
	path := strings.Join(components, "/")
	if kind == extid.Bucket && random.IntN(3) == 0 {
		path += "/"
	}

	return path
}

// referenceInput gives a row sparse, dense and overridden tags, attributes
// of every type and a description, each on some rows only.
func referenceInput(random *rand.Rand) storage.RegisterPathInput {
	input := storage.RegisterPathInput{Tags: map[string]string{}, Attributes: map[string]storage.AttributeValue{}}
	if random.IntN(30) == 0 {
		input.Tags["sparse"] = []string{"v1", "v2", "v3"}[random.IntN(3)]
	}
	if random.IntN(5) < 2 {
		input.Tags["dense"] = []string{"x", "y"}[random.IntN(2)]
	}
	if random.IntN(7) == 0 {
		input.Tags["team"] = []string{"Alpha", "beta", "gamma"}[random.IntN(3)]
	}
	if random.IntN(4) == 0 {
		input.Tags["rank"] = referenceRanks[random.IntN(len(referenceRanks))]
	}
	if random.IntN(5) < 2 {
		input.Attributes["cpu"] = referenceAttributes[random.IntN(len(referenceAttributes))]
	}
	if random.IntN(5) == 0 {
		input.Attributes["label"] = referenceLabels[random.IntN(len(referenceLabels))]
	}
	if random.IntN(3) == 0 {
		input.Attributes["n"] = float64(1 + random.IntN(5))
	}
	if random.IntN(10) == 0 {
		input.Description = new([]string{"Raw reads for alpha", "Beta run", "100% done"}[random.IntN(3)])
	}

	return input
}

// observe gives every row a registration time and a refresh state, with
// figures of each kind its storage can hold, some of them unknown.
func (record *referenceRecord) observe(t *testing.T, random *rand.Rand) {
	t.Helper()
	ctx := context.Background()
	tx, err := record.store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	figure := func() any { return []int64{0, 10, 100, 4096, 70000}[random.IntN(5)] }
	maybe := func(value any) any {
		if random.IntN(4) == 0 {
			return nil
		}
		return value
	}
	moment := func() any { return maybe(formatTime(referenceTime(random))) }
	for _, id := range record.ids {
		rows, err := tx.QueryContext(ctx, `SELECT paths.path FROM paths JOIN storage_resources AS resources ON resources.storage_pk = paths.storage_pk WHERE resources.storage_id = ?`, id.Payload[:])
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for rows.Next() {
			var path string
			if err := rows.Scan(&path); err != nil {
				t.Fatal(err)
			}
			paths = append(paths, path)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}

		for _, path := range paths {
			// kind, coverage, entry size, entry allocated, entry modified,
			// subtree count, subtree size, subtree allocated, subtree
			// modified.
			values := make([]any, 9)
			state := random.IntN(5)
			switch {
			case state == 0:
			case state == 1:
				values[0], values[1] = "absent", "full"
			default:
				values[1] = []string{"full", "truncated"}[random.IntN(2)]
				kinds := []string{"file", "directory", "symlink", "other"}
				if id.Type == extid.Bucket {
					kinds = []string{"object", "prefix", "object_and_prefix"}
				}
				values[0] = kinds[random.IntN(len(kinds))]
				switch values[0] {
				case "file":
					values[2], values[3], values[4] = figure(), maybe(figure()), moment()
				case "directory":
					values[5], values[6], values[7], values[8] = figure(), figure(), maybe(figure()), moment()
				case "object":
					values[2], values[4] = figure(), moment()
				case "prefix":
					values[5], values[6], values[8] = figure(), figure(), moment()
				case "object_and_prefix":
					values[2], values[4], values[5], values[6], values[8] = figure(), moment(), figure(), figure(), moment()
				}
			}
			var observed, source any
			if values[0] != nil {
				observed, source = formatTime(referenceTime(random)), "live"
			}
			arguments := append(values, observed, observed, source, formatTime(referenceTime(random)), id.Payload[:], path)
			if _, err := tx.ExecContext(ctx, `UPDATE paths
SET
  observed_kind = ?,
  observation_coverage = ?,
  entry_size_bytes = ?,
  entry_allocated_bytes = ?,
  entry_modified_at = ?,
  subtree_file_count = ?,
  subtree_size_bytes = ?,
  subtree_allocated_bytes = ?,
  subtree_newest_modified_at = ?,
  observed_at = ?,
  current_through = ?,
  observation_source = ?,
  registered_at = ?
WHERE storage_pk = (SELECT storage_pk FROM storage_resources WHERE storage_id = ?)
  AND path = ?`, arguments...); err != nil {
				t.Fatalf("observe %s:%q: %v", id, path, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// load reads every row, tag and attribute of the record.
func (record *referenceRecord) load(t *testing.T) {
	t.Helper()
	db := record.store.db
	rows, err := db.Query(`SELECT
  paths.storage_pk,
  paths.path,
  coalesce(paths.description, ''),
  paths.registered_at,
  coalesce(paths.observed_kind, ''),
  coalesce(paths.observation_coverage, ''),
  paths.entry_size_bytes,
  paths.entry_allocated_bytes,
  paths.entry_modified_at,
  paths.subtree_file_count,
  paths.subtree_size_bytes,
  paths.subtree_allocated_bytes,
  paths.subtree_newest_modified_at,
  paths.observed_at
FROM paths
ORDER BY paths.storage_pk, paths.path`)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[pathPair]*referenceRow{}
	for rows.Next() {
		var pk int64
		var registered string
		var entryModified, subtreeModified, observed sql.NullString
		var entrySize, entryAllocated, subtreeCount, subtreeSize, subtreeAllocated sql.NullInt64
		row := &referenceRow{Attributes: map[string]any{}}
		if err := rows.Scan(&pk, &row.Path, &row.Description, &registered, &row.Kind, &row.Coverage, &entrySize, &entryAllocated, &entryModified, &subtreeCount, &subtreeSize, &subtreeAllocated, &subtreeModified, &observed); err != nil {
			t.Fatal(err)
		}
		row.RegisteredAt = *referenceParsed(t, sql.NullString{String: registered, Valid: true})
		row.EntrySize, row.EntryAllocated = referenceInt(entrySize), referenceInt(entryAllocated)
		row.SubtreeCount, row.SubtreeSize, row.SubtreeAllocated = referenceInt(subtreeCount), referenceInt(subtreeSize), referenceInt(subtreeAllocated)
		row.EntryModified, row.SubtreeModified, row.ObservedAt = referenceParsed(t, entryModified), referenceParsed(t, subtreeModified), referenceParsed(t, observed)
		row.PK = pk
		record.rows[pk] = append(record.rows[pk], row)
		byPath[pathPair{StoragePK: pk, Path: row.Path}] = row
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	tags, err := db.Query(`SELECT p.storage_pk, p.path, t.key, t.value
FROM path_tags AS t
JOIN paths AS p
  ON p.path_pk = t.path_pk`)
	if err != nil {
		t.Fatal(err)
	}
	for tags.Next() {
		var pk int64
		var path, key, value string
		if err := tags.Scan(&pk, &path, &key, &value); err != nil {
			t.Fatal(err)
		}
		if record.direct[pk] == nil {
			record.direct[pk] = directTagIndex{}
		}
		record.direct[pk].add(path, key, value)
	}
	if err := tags.Close(); err != nil {
		t.Fatal(err)
	}

	attributes, err := db.Query(`SELECT p.storage_pk, p.path, a.key, a.kind, a.value, a.num
FROM path_attributes AS a
JOIN paths AS p
  ON p.path_pk = a.path_pk
ORDER BY p.storage_pk, p.path, a.key, a.value`)
	if err != nil {
		t.Fatal(err)
	}
	attrRows := map[pathPair][]storage.AttributeRow{}
	for attributes.Next() {
		var pk int64
		var path, key, kind, value string
		var num sql.NullFloat64
		if err := attributes.Scan(&pk, &path, &key, &kind, &value, &num); err != nil {
			t.Fatal(err)
		}
		var numPtr *float64
		if num.Valid {
			v := num.Float64
			numPtr = &v
		}
		pair := pathPair{StoragePK: pk, Path: path}
		attrRows[pair] = append(attrRows[pair], storage.AttributeRow{
			Key:   key,
			Kind:  storage.AttributeKind(kind),
			Value: value,
			Num:   numPtr,
		})
	}
	if err := attributes.Close(); err != nil {
		t.Fatal(err)
	}
	for pair, rows := range attrRows {
		decoded, err := storage.DecodeAttributeRows(rows)
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range decoded {
			if n, ok := value.(json.Number); ok {
				f, err := n.Float64()
				if err != nil {
					t.Fatal(err)
				}
				value = f
			}
			byPath[pair].Attributes[key] = value
		}
	}
}

func referenceInt(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	return &value.Int64
}

func referenceParsed(t *testing.T, value sql.NullString) *time.Time {
	t.Helper()
	if !value.Valid {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	if err != nil {
		t.Fatal(err)
	}
	return &parsed
}

func (row *referenceRow) folder() bool {
	return row.Kind == "directory" || row.Kind == "prefix" || row.Kind == "object_and_prefix"
}

func (row *referenceRow) entry() bool { return row.Kind == "file" || row.Kind == "object" }

func coalesced(values ...*int64) *int64 {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func (row *referenceRow) size() *int64 {
	switch {
	case row.folder():
		return coalesced(row.SubtreeAllocated, row.SubtreeSize)
	case row.entry():
		return coalesced(row.EntryAllocated, row.EntrySize)
	}
	return nil
}

func (row *referenceRow) sizeBytes() *int64 {
	switch {
	case row.entry():
		return row.EntrySize
	case row.folder():
		return row.SubtreeSize
	}
	return nil
}

func (row *referenceRow) allocatedBytes() *int64 {
	switch row.Kind {
	case "file":
		return row.EntryAllocated
	case "directory":
		return row.SubtreeAllocated
	}
	return nil
}

func (row *referenceRow) shownBytes() *int64 {
	switch row.Kind {
	case "file":
		return row.EntryAllocated
	case "directory":
		return row.SubtreeAllocated
	case "object":
		return row.EntrySize
	case "prefix", "object_and_prefix":
		return row.SubtreeSize
	}
	return nil
}

func (row *referenceRow) fileCount() *int64 {
	switch {
	case row.entry():
		return new(int64(1))
	case row.folder():
		return row.SubtreeCount
	}
	return nil
}

func (row *referenceRow) statsCount() *int64 {
	if row.folder() {
		return row.SubtreeCount
	}
	return nil
}

func (row *referenceRow) modifiedAt() *time.Time {
	switch {
	case row.folder():
		return row.SubtreeModified
	case row.entry():
		return row.EntryModified
	}
	return nil
}

func (row *referenceRow) state() storage.ObservedState {
	switch {
	case row.Kind == "":
		return storage.ObservedNever
	case row.Kind == "absent":
		return storage.ObservedAbsent
	case row.Coverage == "truncated":
		return storage.ObservedTruncated
	}
	return storage.ObservedFull
}

// requests are every sort both ways, each with filter members drawn at
// random, then requests with more members, with a cursor at a storage
// they do not read, and for groups, a summary and attribute keys.
func (record *referenceRecord) requests(random *rand.Rand) []referenceRequest {
	sorts := []storage.PathQuerySortField{"", storage.PathQuerySortPath}
	for field := range sortKeyColumns {
		sorts = append(sorts, field)
	}
	sorts = append(sorts, storage.PathQuerySortTag)
	slices.Sort(sorts)

	var result []referenceRequest
	for _, field := range sorts {
		for _, descending := range []bool{false, true} {
			query := record.filtered(random, random.IntN(3))
			query.SortField = field
			query.Filter.Descending = descending
			result = append(result, record.sorted(random, query))
		}
	}
	for range 10 {
		query := record.filtered(random, 2+random.IntN(3))
		query.SortField = sorts[random.IntN(len(sorts))]
		query.Filter.Descending = random.IntN(2) == 0
		result = append(result, record.sorted(random, query))
	}
	for range 3 {
		query := record.filtered(random, random.IntN(2))
		query.Filter.StorageIDs, query.Filter.Machine, query.Filter.Path = nil, nil, nil
		query.SortField = sorts[random.IntN(len(sorts))]
		query.Filter.Descending = random.IntN(2) == 0
		result = append(result, referenceRequest{Query: record.sorted(random, query).Query, ElsewhereCursor: true})
	}
	for index := range 4 {
		query := record.filtered(random, random.IntN(3))
		query.GroupKeys = []string{"dense", "team"}
		query.GroupAttributes = []string{"cpu"}
		query.GroupRecordOnly = true
		query.SkipItems = random.IntN(2) == 0
		query.SortField = []storage.PathQuerySortField{"", storage.PathQuerySortPath, storage.PathQuerySortRegisteredAt}[random.IntN(3)]
		query.Filter.Descending = random.IntN(2) == 0
		query.Limit = 10
		switch index {
		case 1:
			query.Summary, query.GroupKeys, query.GroupAttributes = true, nil, nil
		case 2, 3:
			query.GroupUnfilteredKeys = []string{"team"}
			query.Tags = mergedTags(query.Tags, map[string][]string{"team": {"beta", "gamma"}})
			if index == 3 {
				query.Tags = nil
				query.Filter.DirectTags = mergedTags(query.Filter.DirectTags, map[string][]string{"team": {"Alpha"}})
			}
		}
		result = append(result, referenceRequest{Query: query})
	}
	for range 3 {
		query := record.filtered(random, random.IntN(3))
		query.ListAttributeKeys, query.SkipItems, query.Limit = true, true, 10
		result = append(result, referenceRequest{Query: query})
	}

	return result
}

// referenceRequest is a query to answer. A request with ElsewhereCursor
// pages from a cursor at a storage the query no longer reads.
type referenceRequest struct {
	Query           storage.PathQuery
	ElsewhereCursor bool
}

func (record *referenceRecord) sorted(random *rand.Rand, query storage.PathQuery) referenceRequest {
	switch query.SortField {
	case storage.PathQuerySortAttribute:
		query.SortKey = []string{"cpu", "label", "n", "none"}[random.IntN(4)]
	case storage.PathQuerySortTag:
		query.SortKey = []string{"rank", "rank", "dense", "sparse", "team", "none"}[random.IntN(6)]
	}
	query.Limit = []int{1, 2, 3, 7, 25, 120, 600}[random.IntN(7)]

	return referenceRequest{Query: query}
}

func mergedTags(tags, more map[string][]string) map[string][]string {
	result := map[string][]string{}
	for key, values := range tags {
		result[key] = values
	}
	for key, values := range more {
		result[key] = values
	}
	return result
}

// filtered is a query with count filter members drawn at random.
func (record *referenceRecord) filtered(random *rand.Rand, count int) storage.PathQuery {
	var query storage.PathQuery
	filter := &query.Filter
	path := func() string {
		path := record.paths[random.IntN(len(record.paths))]
		if components := strings.Split(path, "/"); len(components) > 1 && random.IntN(2) == 0 {
			path = strings.Join(components[:1+random.IntN(len(components)-1)], "/")
			if random.IntN(3) == 0 {
				path += "/"
			}
		}
		return path
	}
	bytes := func() storage.ByteRange {
		bounds := storage.ByteRange{Given: random.IntN(2) == 0}
		if random.IntN(2) == 0 {
			bounds.GTE = new([]int64{0, 10, 11, 4096}[random.IntN(4)])
		}
		if random.IntN(2) == 0 {
			bounds.LT = new([]int64{10, 100, 4097, 70000}[random.IntN(4)])
		}
		return bounds
	}
	times := func() storage.TimeRange {
		bounds := storage.TimeRange{Given: random.IntN(2) == 0}
		if random.IntN(2) == 0 {
			bounds.GTE = new(referenceTime(random))
		}
		if random.IntN(2) == 0 {
			bounds.LT = new(referenceTime(random))
		}
		return bounds
	}
	members := []func(){
		func() {
			for _, id := range record.ids {
				if random.IntN(2) == 0 {
					filter.StorageIDs = append(filter.StorageIDs, id)
				}
			}
		},
		func() {
			if filter.StorageIDs == nil && filter.Path == nil {
				filter.Machine = &record.scopes[random.IntN(len(record.scopes))]
			}
		},
		func() {
			if filter.Machine == nil {
				filter.Path = new(path())
			}
		},
		func() {
			filter.Ancestor = new(path())
			if random.IntN(4) == 0 {
				filter.Ancestor = new("")
			}
			filter.StrictlyUnder = random.IntN(2) == 0
		},
		func() { filter.LeaveOutOwn = true },
		func() { filter.RegisteredAt = times() },
		func() { filter.Size = bytes() },
		func() { filter.SizeBytes = bytes() },
		func() { filter.AllocatedBytes = bytes() },
		func() { filter.ShownBytes = bytes() },
		func() { filter.ObservedAt = times() },
		func() { filter.ModifiedAt = times() },
		func() {
			filter.Terms = []string{referenceTerms[random.IntN(len(referenceTerms))]}
			if random.IntN(3) == 0 {
				filter.Terms = append(filter.Terms, referenceTerms[random.IntN(len(referenceTerms))])
			}
		},
		func() {
			states := []storage.ObservedState{storage.ObservedNever, storage.ObservedAbsent, storage.ObservedTruncated, storage.ObservedFull}
			for _, state := range states {
				if random.IntN(2) == 0 {
					filter.Observed = append(filter.Observed, state)
				}
			}
			if filter.Observed == nil {
				filter.Observed = states[:1]
			}
		},
		func() { filter.TagsMissing = [][]string{{"sparse"}, {"team"}, {"sparse", "dense"}}[random.IntN(3)] },
		func() {
			filter.DirectTags = []map[string][]string{
				{"dense": {"x"}},
				{"team": {"Alpha", "beta"}},
				{"dense": {"y"}, "team": {"gamma"}},
			}[random.IntN(3)]
		},
		func() {
			query.Tags = []map[string][]string{
				{"dense": {"x"}},
				{"sparse": {"v1", "v2"}},
				{"team": {"beta"}},
				{"dense": {"y"}, "team": {"Alpha", "gamma"}},
			}[random.IntN(4)]
		},
		func() {
			text := referenceConditions[random.IntN(len(referenceConditions))]
			parsed, err := pathquery.Parse(text, referenceBase)
			if err != nil || parsed.Condition == nil {
				panic(fmt.Sprintf("condition %q: %v", text, err))
			}
			filter.Condition = parsed.Condition
		},
	}
	for range count {
		members[random.IntN(len(members))]()
	}

	return query
}

// check answers request both ways and requires the same answer.
func (record *referenceRecord) check(t *testing.T, request referenceRequest) {
	t.Helper()
	query := request.Query
	describe := describeQuery(query)
	resources := record.resources(t, query.Filter)

	if len(query.GroupKeys) > 0 || query.Summary {
		record.checkGroups(t, describe, resources, query)
		if query.SkipItems {
			return
		}
	}
	if query.ListAttributeKeys {
		record.checkAttributeKeys(t, describe, resources, query)
		return
	}

	want := record.matching(resources, query)
	compare := record.order(query)
	slices.SortStableFunc(want, compare)
	if request.ElsewhereCursor {
		record.checkElsewhereCursor(t, describe, want, compare, query)
		return
	}

	var got []referenceMatch
	for page := 0; page < 8; page++ {
		if len(record.bounds) > 0 {
			maxTagSpans = record.bounds[page%len(record.bounds)]
		}
		result, err := record.store.QueryPaths(context.Background(), query)
		if err != nil {
			t.Fatalf("%s: %v", describe, err)
		}
		after := want
		if page > 0 {
			cursor := referenceCursor(query)
			after = slices.DeleteFunc(slices.Clone(want), func(match referenceMatch) bool { return compare(match, cursor) <= 0 })
		}
		record.checkPage(t, fmt.Sprintf("%s page %d", describe, page), query, result, int64(len(want)), after)
		got = append(got, matchesOf(result)...)
		if !result.HasMore {
			if !slices.EqualFunc(got, want, sameMatch) {
				t.Fatalf("%s: pages give %d paths, want %d in the reference's order", describe, len(got), len(want))
			}
			return
		}
		last := result.Records[len(result.Records)-1]
		query.AfterStorage, query.AfterPath, query.AfterKey = &extid.StorageID{ID: last.StorageID.ID}, last.Path, result.LastKey
	}
}

// checkElsewhereCursor pages a query of one storage fewer from a cursor at
// a row of the storage it leaves out.
func (record *referenceRecord) checkElsewhereCursor(t *testing.T, describe string, all []referenceMatch, compare func(referenceMatch, referenceMatch) int, query storage.PathQuery) {
	t.Helper()
	if len(all) == 0 {
		return
	}
	at := all[len(all)/2]
	query.AfterStorage, query.AfterPath = &at.ID, at.Row.Path
	if keyedSort(query.SortField) {
		query.AfterKey = record.sortKey(query, at)
	}
	for _, id := range record.ids {
		if id != at.ID {
			query.Filter.StorageIDs = append(query.Filter.StorageIDs, id)
		}
	}
	resources := record.resources(t, query.Filter)
	want := record.matching(resources, query)
	slices.SortStableFunc(want, compare)
	total := int64(len(want))
	cursor := referenceCursor(query)
	want = slices.DeleteFunc(want, func(match referenceMatch) bool { return compare(match, cursor) <= 0 })

	result, err := record.store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatalf("%s: %v", describe, err)
	}
	record.checkPage(t, describe+" from a cursor elsewhere", query, result, total, want)
}

// checkPage requires result to be the first query.Limit of after.
func (record *referenceRecord) checkPage(t *testing.T, describe string, query storage.PathQuery, result storage.PathQueryResult, total int64, after []referenceMatch) {
	t.Helper()
	page := after[:min(query.Limit, len(after))]
	if result.Total != total || result.HasMore != (len(after) > query.Limit) || !slices.EqualFunc(matchesOf(result), page, sameMatch) {
		t.Fatalf("%s:\n got total %d, more %v, %v\nwant total %d, more %v, %v", describe, result.Total, result.HasMore, matchesOf(result), total, len(after) > query.Limit, page)
	}
	var key storage.PathQuerySortKey
	if len(page) > 0 && keyedSort(query.SortField) {
		key = record.sortKey(query, page[len(page)-1])
	}
	if !sameSortKey(result.LastKey, key) {
		t.Fatalf("%s: last key %+v, want %+v", describe, result.LastKey, key)
	}
}

// resources are the storages a filter reads, as QueryPaths selects them.
func (record *referenceRecord) resources(t *testing.T, filter storage.PathFilter) []selectedStorage {
	t.Helper()
	tx, err := record.store.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	resources, err := selectedStorages(context.Background(), tx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if filter.Machine != nil && filter.Machine.Path == "/usr" && filter.Ancestor == nil && !slices.ContainsFunc(resources, func(resource selectedStorage) bool {
		return slices.ContainsFunc(resource.Scope, func(subtree storagepath.Subtree) bool { return len(subtree.Excluding) > 0 })
	}) {
		t.Fatalf("scope /usr = %+v, want a subtree with an exclusion", resources)
	}

	return resources
}

// describeQuery is the query in a failure message.
func describeQuery(query storage.PathQuery) string {
	condition := query.Filter.Condition
	query.Filter.Condition = nil
	text, _ := json.Marshal(query)
	if condition != nil {
		return fmt.Sprintf("%s condition %v", text, condition)
	}
	return string(text)
}

// referenceMatch is one matching row of one storage, or, with Cursor, the
// place a cursor names, whose key is read from Cursor.
type referenceMatch struct {
	ID     extid.StorageID
	Row    *referenceRow
	Cursor *storage.PathQuerySortKey
}

func (match referenceMatch) String() string { return match.ID.String() + ":" + match.Row.Path }

func sameMatch(left, right referenceMatch) bool {
	return left.ID == right.ID && left.Row.Path == right.Row.Path
}

func matchesOf(result storage.PathQueryResult) []referenceMatch {
	matches := make([]referenceMatch, len(result.Records))
	for index, record := range result.Records {
		matches[index] = referenceMatch{ID: extid.StorageID{ID: record.StorageID.ID}, Row: &referenceRow{Path: record.Path}}
	}
	return matches
}

// matching are the rows of resources the query matches, in no order.
func (record *referenceRecord) matching(resources []selectedStorage, query storage.PathQuery) []referenceMatch {
	var result []referenceMatch
	for _, resource := range resources {
		for _, row := range record.rows[resource.StoragePK] {
			if record.selects(resource, row, query.Filter, nil) && record.tagsHold(resource, row, query) && record.conditionHolds(resource, row, query.Filter.Condition) {
				result = append(result, referenceMatch{ID: resource.ID, Row: row})
			}
		}
	}
	return result
}

func filesystemAtOrUnder(folder, path string) bool {
	return path == folder || strings.HasPrefix(path, folder+"/")
}

// selects reports whether row meets every member of filter but its
// condition, and its direct tags of every key but those of skipDirect.
func (record *referenceRecord) selects(resource selectedStorage, row *referenceRow, filter storage.PathFilter, skipDirect []string) bool {
	path := row.Path
	for _, own := range resource.Own {
		if filesystemAtOrUnder(own, path) {
			return false
		}
	}
	if ancestor := filter.Ancestor; ancestor != nil {
		if !storage.AtOrUnder(resource.ID, *ancestor, path) {
			return false
		}
		if filter.StrictlyUnder && (path == *ancestor || resource.ID.Type == extid.Bucket && *ancestor != "" && !strings.HasSuffix(*ancestor, "/") && path == *ancestor+"/") {
			return false
		}
	}
	if resource.Scope != nil {
		if !slices.ContainsFunc(resource.Scope, func(subtree storagepath.Subtree) bool {
			return (subtree.Path == "" || filesystemAtOrUnder(subtree.Path, path)) &&
				!slices.ContainsFunc(subtree.Excluding, func(excluded string) bool { return filesystemAtOrUnder(excluded, path) })
		}) {
			return false
		}
	} else if want := filter.Path; want != nil && *want != "" {
		switch {
		case resource.ID.Type == extid.Filesystem:
			if !filesystemAtOrUnder(*want, path) {
				return false
			}
		case strings.HasSuffix(*want, "/"):
			if !strings.HasPrefix(path, *want) {
				return false
			}
		case path != *want:
			return false
		}
	}

	if bounds := filter.RegisteredAt; bounds.GTE != nil && row.RegisteredAt.Before(*bounds.GTE) || bounds.LT != nil && !row.RegisteredAt.Before(*bounds.LT) {
		return false
	}
	// Size asks for no value when it is given without a bound, and its
	// upper bound holds only of a full refresh.
	if size := row.size(); filter.Size.GTE != nil && (size == nil || *size < *filter.Size.GTE) ||
		filter.Size.LT != nil && (row.Coverage != "full" || size == nil || *size >= *filter.Size.LT) {
		return false
	}
	if !inBytes(row.sizeBytes(), filter.SizeBytes) || !inBytes(row.allocatedBytes(), filter.AllocatedBytes) || !inBytes(row.shownBytes(), filter.ShownBytes) {
		return false
	}
	if !inTimes(row.ObservedAt, filter.ObservedAt) || !inTimes(row.modifiedAt(), filter.ModifiedAt) {
		return false
	}
	for _, term := range filter.Terms {
		if !record.termHolds(resource, row, term) {
			return false
		}
	}
	if len(filter.Observed) > 0 && !slices.Contains(filter.Observed, row.state()) {
		return false
	}
	for key, values := range filter.DirectTags {
		if slices.Contains(skipDirect, key) {
			continue
		}
		value, found := record.direct[resource.StoragePK][path][key]
		if !found || !slices.Contains(values, value) {
			return false
		}
	}

	return true
}

func inBytes(value *int64, bounds storage.ByteRange) bool {
	if (bounds.Given || bounds.GTE != nil || bounds.LT != nil) && value == nil {
		return false
	}
	return (bounds.GTE == nil || *value >= *bounds.GTE) && (bounds.LT == nil || *value < *bounds.LT)
}

func inTimes(value *time.Time, bounds storage.TimeRange) bool {
	if (bounds.Given || bounds.GTE != nil || bounds.LT != nil) && value == nil {
		return false
	}
	return (bounds.GTE == nil || !value.Before(*bounds.GTE)) && (bounds.LT == nil || value.Before(*bounds.LT))
}

// termHolds reports whether term is in the row's path, description, one
// of its own tag values, or one of its attribute keys or text values,
// ignoring the case of ASCII letters as LIKE does.
func (record *referenceRecord) termHolds(resource selectedStorage, row *referenceRow, term string) bool {
	term = asciiLower(term)
	contains := func(text string) bool { return strings.Contains(asciiLower(text), term) }
	if contains(row.Path) || contains(row.Description) {
		return true
	}
	for _, value := range record.direct[resource.StoragePK][row.Path] {
		if contains(value) {
			return true
		}
	}
	for key, value := range row.Attributes {
		if text, isText := value.(string); contains(key) || isText && contains(text) {
			return true
		}
	}
	return false
}

func asciiLower(text string) string {
	lowered := []byte(text)
	for index, character := range lowered {
		if 'A' <= character && character <= 'Z' {
			lowered[index] = character + 'a' - 'A'
		}
	}
	return string(lowered)
}

// tagsHold reports whether the row's effective tags meet the query's
// effective and missing tags.
func (record *referenceRecord) tagsHold(resource selectedStorage, row *referenceRow, query storage.PathQuery) bool {
	return len(record.failedTagKeys(resource, row, query)) == 0
}

// failedTagKeys are the keys of the query's effective and missing tags
// the row's effective tags do not meet.
func (record *referenceRecord) failedTagKeys(resource selectedStorage, row *referenceRow, query storage.PathQuery) []string {
	var failed []string
	direct := record.direct[resource.StoragePK]
	for key, values := range query.Tags {
		value, found := effectiveTagValue(resource.ID.Type, row.Path, direct, key)
		if !found || !slices.Contains(values, value) {
			failed = append(failed, key)
		}
	}
	for _, key := range query.Filter.TagsMissing {
		if _, found := effectiveTagValue(resource.ID.Type, row.Path, direct, key); found {
			failed = append(failed, key)
		}
	}
	return failed
}

func (record *referenceRecord) conditionHolds(resource selectedStorage, row *referenceRow, condition storage.PathCondition) bool {
	if condition == nil {
		return true
	}
	direct := record.direct[resource.StoragePK]
	conditionRow := storage.ConditionRow{Path: row.Path, Tags: map[string]string{}, DirectTags: map[string]string{}, Attributes: map[string]any{}}
	for _, key := range condition.TagKeys() {
		if value, found := effectiveTagValue(resource.ID.Type, row.Path, direct, key); found {
			conditionRow.Tags[key] = value
		}
	}
	for _, key := range condition.DirectTagKeys() {
		if value, found := direct[row.Path][key]; found {
			conditionRow.DirectTags[key] = value
		}
	}
	for _, key := range condition.AttributeKeys() {
		if value, found := row.Attributes[key]; found {
			conditionRow.Attributes[key] = value
		}
	}
	if condition.ReadsFacts() {
		conditionRow.Facts = &storage.PathFacts{
			ShownBytes:     row.shownBytes(),
			SizeBytes:      row.sizeBytes(),
			AllocatedBytes: row.allocatedBytes(),
			FileCount:      row.fileCount(),
			ModifiedAt:     row.modifiedAt(),
			RefreshedAt:    row.ObservedAt,
			RegisteredAt:   row.RegisteredAt,
			Refresh:        row.state(),
		}
	}
	return condition.Matches(conditionRow)
}

// referenceKey is a sort key as SQLite orders it: null last, then
// numbers by value, then text by bytes; a time orders as its text would;
// a tag's value, with Tag, as storage.TagOrder orders it.
type referenceKey struct {
	Null   bool
	Tag    bool
	Text   bool
	Number float64
	String string
	Time   *time.Time
}

func compareReferenceKeys(left, right referenceKey) int {
	switch {
	case left.Tag:
		return storage.NewTagOrder(left.String).Compare(storage.NewTagOrder(right.String))
	case left.Time != nil:
		return left.Time.Compare(*right.Time)
	case left.Text != right.Text:
		if left.Text {
			return 1
		}
		return -1
	case left.Text:
		return strings.Compare(left.String, right.String)
	}
	return cmp.Compare(left.Number, right.Number)
}

func numberKey(value *int64) referenceKey {
	if value == nil {
		return referenceKey{Null: true}
	}
	return referenceKey{Number: float64(*value)}
}

func timeKey(value *time.Time) referenceKey {
	if value == nil {
		return referenceKey{Null: true}
	}
	return referenceKey{Time: value}
}

// key is the row's key of the query's value sort.
func (record *referenceRecord) key(query storage.PathQuery, match referenceMatch) referenceKey {
	row := match.Row
	switch query.SortField {
	case storage.PathQuerySortRegisteredAt:
		return timeKey(&row.RegisteredAt)
	case storage.PathQuerySortObservedAt:
		return timeKey(row.ObservedAt)
	case storage.PathQuerySortModifiedAt:
		return timeKey(row.modifiedAt())
	case storage.PathQuerySortSize:
		return numberKey(row.size())
	case storage.PathQuerySortStatsCount:
		return numberKey(row.statsCount())
	case storage.PathQuerySortSizeBytes:
		return numberKey(row.sizeBytes())
	case storage.PathQuerySortAllocatedBytes:
		return numberKey(row.allocatedBytes())
	case storage.PathQuerySortShownBytes:
		return numberKey(row.shownBytes())
	case storage.PathQuerySortFileCount:
		return numberKey(row.fileCount())
	case storage.PathQuerySortTag:
		value, found := effectiveTagValue(match.ID.Type, row.Path, record.direct[row.PK], query.SortKey)
		return referenceKey{Null: !found, Tag: true, String: value}
	case storage.PathQuerySortAttribute:
		switch value := row.Attributes[query.SortKey].(type) {
		case float64:
			return referenceKey{Number: value}
		case string:
			return referenceKey{Text: true, String: value}
		case bool:
			return referenceKey{Text: true, String: fmt.Sprint(value)}
		}
		return referenceKey{Null: true}
	}
	panic("no key for sort " + string(query.SortField))
}

// sortKey is the row's key as QueryPaths gives it in LastKey.
func (record *referenceRecord) sortKey(query storage.PathQuery, match referenceMatch) storage.PathQuerySortKey {
	key := record.key(query, match)
	switch {
	case key.Null:
		return storage.PathQuerySortKey{}
	case key.Time != nil:
		return storage.PathQuerySortKey{Time: key.Time}
	case key.Tag, query.SortField == storage.PathQuerySortAttribute && key.Text:
		return storage.PathQuerySortKey{Value: key.String}
	case query.SortField == storage.PathQuerySortAttribute:
		return storage.PathQuerySortKey{Value: key.Number}
	}
	return storage.PathQuerySortKey{Number: new(int64(key.Number))}
}

func sameSortKey(left, right storage.PathQuerySortKey) bool {
	if (left.Time == nil) != (right.Time == nil) || left.Time != nil && !left.Time.Equal(*right.Time) {
		return false
	}
	left.Time, right.Time = nil, nil
	return reflect.DeepEqual(left, right)
}

// referenceCursor is the place a query's cursor names.
func referenceCursor(query storage.PathQuery) referenceMatch {
	return referenceMatch{ID: *query.AfterStorage, Row: &referenceRow{Path: query.AfterPath}, Cursor: &query.AfterKey}
}

// order is the query's order of matches: by storage and path, or by the
// sort key, nulls last either way, then by storage and path ascending.
func (record *referenceRecord) order(query storage.PathQuery) func(referenceMatch, referenceMatch) int {
	descending := query.Filter.Descending
	byPlace := func(left, right referenceMatch, descending bool) int {
		comparison := compareStorageID(left.ID, right.ID)
		if comparison == 0 {
			comparison = strings.Compare(left.Row.Path, right.Row.Path)
		}
		if descending {
			return -comparison
		}
		return comparison
	}
	if !keyedSort(query.SortField) {
		return func(left, right referenceMatch) int { return byPlace(left, right, descending) }
	}
	key := func(match referenceMatch) referenceKey {
		if match.Cursor != nil {
			key := cursorReferenceKey(*match.Cursor)
			key.Tag = query.SortField == storage.PathQuerySortTag
			return key
		}
		return record.key(query, match)
	}

	return func(left, right referenceMatch) int {
		leftKey, rightKey := key(left), key(right)
		switch {
		case leftKey.Null && !rightKey.Null:
			return 1
		case rightKey.Null && !leftKey.Null:
			return -1
		case !leftKey.Null:
			comparison := compareReferenceKeys(leftKey, rightKey)
			if descending {
				comparison = -comparison
			}
			if comparison != 0 {
				return comparison
			}
		}
		return byPlace(left, right, false)
	}
}

func cursorReferenceKey(key storage.PathQuerySortKey) referenceKey {
	switch {
	case key.Time != nil:
		return referenceKey{Time: key.Time}
	case key.Number != nil:
		return referenceKey{Number: float64(*key.Number)}
	}
	switch value := key.Value.(type) {
	case float64:
		return referenceKey{Number: value}
	case string:
		return referenceKey{Text: true, String: value}
	}
	return referenceKey{Null: true}
}

// checkGroups requires the members of every group, in the order QueryPaths
// reads them: by storage as selected, then by path.
func (record *referenceRecord) checkGroups(t *testing.T, describe string, resources []selectedStorage, query storage.PathQuery) {
	t.Helper()
	type member struct {
		ID         extid.StorageID
		Path       string
		Values     []*string
		Attributes []any
		Only       string
	}
	want := []member{}
	for _, resource := range resources {
		for _, row := range record.rows[resource.StoragePK] {
			if !record.selects(resource, row, query.Filter, query.GroupUnfilteredKeys) || !record.conditionHolds(resource, row, query.Filter.Condition) {
				continue
			}
			failed := record.failedTagKeys(resource, row, query)
			for _, key := range query.GroupUnfilteredKeys {
				values, given := query.Filter.DirectTags[key]
				value, found := record.direct[resource.StoragePK][row.Path][key]
				if given && (!found || !slices.Contains(values, value)) {
					failed = append(failed, key)
				}
			}
			slices.Sort(failed)
			failed = slices.Compact(failed)
			only := ""
			if len(failed) > 1 || len(failed) == 1 && !slices.Contains(query.GroupUnfilteredKeys, failed[0]) {
				continue
			} else if len(failed) == 1 {
				only = failed[0]
			}

			next := member{ID: resource.ID, Path: row.Path, Values: make([]*string, len(query.GroupKeys)), Only: only}
			for index, key := range query.GroupKeys {
				if value, found := effectiveTagValue(resource.ID.Type, row.Path, record.direct[resource.StoragePK], key); found {
					next.Values[index] = &value
				}
			}
			if len(query.GroupAttributes) > 0 {
				next.Attributes = make([]any, len(query.GroupAttributes))
				for index, key := range query.GroupAttributes {
					next.Attributes[index] = row.Attributes[key]
				}
			}
			want = append(want, next)
		}
	}

	result, err := record.store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatalf("%s: %v", describe, err)
	}
	got := make([]member, len(result.GroupMembers))
	for index, groupMember := range result.GroupMembers {
		got[index] = member{ID: groupMember.StorageID, Path: groupMember.Path, Values: groupMember.Values, Attributes: groupMember.Attributes, Only: result.GroupOnly[index]}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: %d group members, want %d:\n got %+v\nwant %+v", describe, len(got), len(want), got, want)
	}
}

// checkAttributeKeys requires the attribute keys of the matching rows and
// their count.
func (record *referenceRecord) checkAttributeKeys(t *testing.T, describe string, resources []selectedStorage, query storage.PathQuery) {
	t.Helper()
	matches := record.matching(resources, query)
	counts := map[string]*storage.AttributeKeyCount{}
	for _, match := range matches {
		for key, value := range match.Row.Attributes {
			count := counts[key]
			if count == nil {
				count = &storage.AttributeKeyCount{Key: key}
				counts[key] = count
			}
			count.PathCount++
			switch value := value.(type) {
			case string:
				count.StringCount++
			case float64:
				count.NumberCount++
				if count.Min == nil || value < *count.Min {
					count.Min = new(value)
				}
				if count.Max == nil || value > *count.Max {
					count.Max = new(value)
				}
			}
		}
	}
	want := []storage.AttributeKeyCount{}
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		want = append(want, *counts[key])
	}

	result, err := record.store.QueryPaths(context.Background(), query)
	if err != nil {
		t.Fatalf("%s: %v", describe, err)
	}
	if result.Total != int64(len(matches)) || !reflect.DeepEqual(result.AttributeKeys, want) {
		t.Fatalf("%s: total %d, keys %+v; want %d, %+v", describe, result.Total, result.AttributeKeys, len(matches), want)
	}
}
