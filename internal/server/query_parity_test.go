// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

const parityPath = "testdata/member-parity.golden.json"

// The times of the parity fixture: three registrations, and the refreshes
// and modifications between them.
var (
	parityFirst  = time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	paritySecond = time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
	parityThird  = time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	parityLater  = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
)

// parityRows are the structured filter members the query replaced, each
// with the query that says the same. The members are gone from the API;
// they are kept here, and in parityPath, as the record of what each query
// must still answer.
var parityRows = []struct{ member, query string }{
	{`"terms":["Sigma","exit code"]`, `Sigma "exit code"`},
	{`"effective_tags":{"pipeline":["sigma","rnaseq"]}`, `pipeline:sigma,rnaseq`},
	{`"effective_tags":{"owner":["Diaz, \"A\""]}`, `owner:"Diaz, \"A\""`},
	{`"tags":{"outcome":["failed"]}`, `direct:outcome:failed`},
	{`"missing_tags":["owner","stage"]`, `-owner:* -stage:*`},
	{`"observation_status":["never","absent"]`, `refresh:never,absent`},
	{`"registered_at":{"gte":"2026-01-10T00:00:00Z","lt":"2026-04-10T00:00:00Z"}`, `registered:>=2026-01-10T00:00:00Z registered:<2026-04-10T00:00:00Z`},
	{`"observed_at":{}`, `refreshed:*`},
	{`"observed_at":{"lt":"2026-09-01T00:00:00Z"}`, `refreshed:<2026-09-01T00:00:00Z`},
	{`"last_modified_at":{"gte":"2026-03-01T00:00:00Z"}`, `modified:>=2026-03-01T00:00:00Z`},
	{`"size_bytes":{"gte":28,"lt":100}`, `file_size:>=28 file_size:<100`},
	{`"allocated_bytes":{"gte":4096}`, `on_disk:>=4096`},
	{`"shown_bytes":{"lt":1048577}`, `size:<=1MiB`},
	{
		`"effective_tags":{"pipeline":["rnaseq"]},"tags":{"outcome":["failed"]},"missing_tags":["stage"],"observation_status":["truncated","full"],"registered_at":{"gte":"2026-01-10T00:00:00Z"},"observed_at":{},"last_modified_at":{"lt":"2026-09-01T00:00:00Z"},"size_bytes":{"gte":28},"shown_bytes":{"lt":1048577}`,
		`pipeline:rnaseq direct:outcome:failed -stage:* refresh:truncated,full registered:>=2026-01-10T00:00:00Z refreshed:* modified:<2026-09-01T00:00:00Z file_size:>=28 size:<=1MiB`,
	},
}

// parityReads are the four reads each filter is asked in.
var parityReads = []struct{ name, body string }{
	{"path order", `{"filter":{%s},"limit":1000}`},
	{"largest first", `{"filter":{%s},"sort":"file_size","direction":"desc","limit":1000}`},
	{"groups", `{"filter":{%s},"include":["groups"],"group_by":["pipeline"],"group_figures":"record"}`},
	{"summary", `{"filter":{%s},"include":["summary"],"group_figures":"record"}`},
}

// parityAnswer is what one read answers, storage IDs written as slugs:
// the total, the paths in order, and the groups or summary.
type parityAnswer struct {
	Total   int64    `json:"total"`
	Paths   []string `json:"paths,omitempty"`
	Groups  any      `json:"groups,omitempty"`
	Summary any      `json:"summary,omitempty"`
}

type parityGolden struct {
	Member  string                  `json:"member"`
	Query   string                  `json:"query"`
	Answers map[string]parityAnswer `json:"answers"`
}

// TestTermsMeanWhatMembersMeant reads the query that replaced each removed
// filter member in four reads of one record, and finds what the member
// answered before it was removed, as parityPath holds it: the same total,
// paths in the same order, and the same group and summary figures.
func TestTermsMeanWhatMembersMeant(t *testing.T) {
	record, slugs := newParityRecord(t)

	var golden []parityGolden
	data, err := os.ReadFile(parityPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden) != len(parityRows) {
		t.Fatalf("%s has %d rows, want %d", parityPath, len(golden), len(parityRows))
	}

	for index, row := range parityRows {
		if golden[index].Member != row.member || golden[index].Query != row.query {
			t.Fatalf("%s row %d is %s, want %s", parityPath, index, golden[index].Query, row.query)
		}
		for _, read := range parityReads {
			query := parityRead(t, record, slugs, strings.Replace(read.body, "%s", `"query":`+strconv.Quote(row.query), 1))
			if want := golden[index].Answers[read.name]; !reflect.DeepEqual(query, want) {
				t.Errorf("%s, %s:\n  query %s\n member %s", row.query, read.name, marshal(query), marshal(want))
			}
		}
	}
}

func marshal(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

// parityRead answers one queryPaths body with storage IDs written as
// their slugs, so the answer is the same on every run.
func parityRead(t *testing.T, record queryRecord, slugs *strings.Replacer, body string) parityAnswer {
	t.Helper()
	result := record.query(t, body)
	answer := parityAnswer{Total: result.Total}
	for _, item := range result.Items {
		answer.Paths = append(answer.Paths, slugs.Replace(item.StorageID)+":"+item.Path)
	}
	// Groups and summary are compared as JSON decodes them.
	decoded := func(value any) any {
		var generic any
		if err := json.Unmarshal([]byte(slugs.Replace(marshal(value))), &generic); err != nil {
			t.Fatal(err)
		}
		return generic
	}
	if len(result.Groups) > 0 {
		answer.Groups = decoded(result.Groups)
	}
	if result.Summary != nil {
		answer.Summary = decoded(result.Summary)
	}

	return answer
}

// newParityRecord is a Filesystem and a Bucket holding registered paths
// nested four deep: a key set at the root, overridden below and absent
// elsewhere; attributes of each type; paths never refreshed, absent,
// truncated and full; a size with no space on disk; three registration
// times.
func newParityRecord(t *testing.T) (queryRecord, *strings.Replacer) {
	t.Helper()
	ctx := t.Context()
	clock := parityFirst
	base := newTestRecordWithClock(t, func() time.Time { return clock })
	record := queryRecord{testRecord: base, handler: responsecheck.Handler(t, NewHandler(base.backend))}
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, base.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	if _, err := base.backend.Store.PatchTags(ctx, base.id.Owner(), "", map[string]string{"owner": "dana", "pipeline": "sigma"}, clock); err != nil {
		t.Fatal(err)
	}

	register := func(storageParam, path, members string, at time.Time) {
		t.Helper()
		clock = at
		record.register(t, storageParam, path, members+`,"refresh":false`)
	}
	register("work", "proj", `,"tags":{"stage":"keep"}`, parityFirst)
	register("work", "proj/runs", `,"tags":{"pipeline":"rnaseq","outcome":"failed"}`, parityFirst)
	register("work", "proj/runs/r1", `,"description":"Sigma: exit code 137","attributes":{"exit":137,"status":"failed","cached":true}`, paritySecond)
	register("work", "proj/runs/r1/out", `,"attributes":{"exit":"n/a","note":null}`, paritySecond)
	register("work", "other", `,"tags":{"owner":"Diaz, \"A\""}`, parityThird)
	register("work", "empty", ``, parityThird)
	register("archive", "data/", `,"tags":{"pipeline":"rnaseq","owner":"Diaz, \"A\""}`, parityFirst)
	register("archive", "data/x.bam", `,"tags":{"outcome":"failed"},"attributes":{"exit":0}`, paritySecond)
	register("archive", "data/logs/", ``, parityThird)
	register("archive", "loose", `,"description":"exit code"`, parityThird)

	early, mid := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	size := func(n int64) *int64 { return &n }
	observe := func(id extid.StorageID, path string, observed storage.ObservationRecord) {
		t.Helper()
		observed.Source = storage.ObservationSourceLive
		read := storage.PathRead{
			StorageID: id, Path: path, Source: observed.Source, BeganAt: observed.ObservedAt, EndedAt: observed.ObservedAt,
			LeftOut: true, Found: map[string]storage.ObservationRecord{path: observed},
		}
		if result, err := base.backend.Store.PublishPathRefresh(ctx, id, read); err != nil || result.UpdatedCount != 1 {
			t.Fatalf("refresh %s = %+v, %v", path, result, err)
		}
	}
	directory := func(files, bytes int64, allocated *int64, modified time.Time) *storage.StatsRecord {
		return &storage.StatsRecord{Count: files, Bytes: bytes, SizeBytes: &bytes, AllocatedBytes: allocated, ModifiedAt: &modified}
	}
	observe(base.id, "proj", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: directory(12, 2<<20, size(2<<20), early), ObservedAt: parityLater})
	observe(base.id, "proj/runs", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated, Stats: directory(3, 60, nil, mid), ObservedAt: parityLater})
	observe(base.id, "proj/runs/r1", storage.ObservationRecord{Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 4096, SizeBytes: size(28), AllocatedBytes: size(4096), ModifiedAt: &mid}, ObservedAt: mid})
	observe(base.id, "other", storage.ObservationRecord{Kind: observation.KindAbsent, Coverage: observation.CoverageFull, ObservedAt: mid})
	observe(bucket, "data/", storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: directory(2, 1<<20, nil, early), ObservedAt: parityLater})
	observe(bucket, "data/x.bam", storage.ObservationRecord{Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 99, SizeBytes: size(99), ModifiedAt: &early}, ObservedAt: early})
	observe(bucket, "data/logs/", storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageTruncated, Stats: directory(1, 30, nil, mid), ObservedAt: mid})

	return record, strings.NewReplacer(base.id.String(), "work", bucket.String(), "archive")
}
