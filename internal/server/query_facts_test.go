// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

// The times of the facts fixture: three registrations, and the refreshes
// and modifications between them.
var (
	factsFirst  = time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	factsSecond = time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
	factsThird  = time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	factsLater  = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
)

// TestQueryPathsMatchesTheSameInEachRead reads queries on free text, tags
// and each built-in field across a Filesystem and a Bucket in four reads:
// a page in path order, a page with the largest files first, the groups
// of a key and the summary. Each read matches the same paths, written
// here with storage IDs as slugs, and each group counts its own.
func TestQueryPathsMatchesTheSameInEachRead(t *testing.T) {
	record, slugs := newFactsRecord(t)
	for _, test := range []struct {
		query string
		// paths are the matches in path order, largest by file size
		// descending, and groups the paths counted for each effective
		// value of pipeline, the paths with none under "".
		paths, largest, groups string
	}{
		{
			query:   `Sigma "exit code"`,
			paths:   "work:proj/runs/r1",
			largest: "work:proj/runs/r1",
			groups:  "rnaseq=1",
		},
		{
			query:   `pipeline:sigma,rnaseq`,
			paths:   "archive:data/,archive:data/logs/,archive:data/x.bam,work:,work:empty,work:other,work:proj,work:proj/runs,work:proj/runs/r1,work:proj/runs/r1/out",
			largest: "work:proj,archive:data/,archive:data/x.bam,work:proj/runs,archive:data/logs/,work:proj/runs/r1,work:,work:empty,work:other,work:proj/runs/r1/out",
			groups:  "rnaseq=6,sigma=4",
		},
		{
			query:   `owner:"Diaz, \"A\""`,
			paths:   "archive:data/,archive:data/logs/,archive:data/x.bam,work:other",
			largest: "archive:data/,archive:data/x.bam,archive:data/logs/,work:other",
			groups:  "rnaseq=3,sigma=1",
		},
		{
			query:   `direct:outcome:failed`,
			paths:   "archive:data/x.bam,work:proj/runs",
			largest: "archive:data/x.bam,work:proj/runs",
			groups:  "rnaseq=2",
		},
		{
			query:   `-owner:* -stage:*`,
			paths:   "archive:,archive:loose",
			largest: "archive:,archive:loose",
			groups:  "=2",
		},
		{
			query:   `refresh:never,absent`,
			paths:   "archive:,archive:loose,work:,work:empty,work:other,work:proj/runs/r1/out",
			largest: "archive:,archive:loose,work:,work:empty,work:other,work:proj/runs/r1/out",
			groups:  "=2,rnaseq=1,sigma=3",
		},
		{
			query:   `registered:>=2026-01-10T00:00:00Z registered:<2026-04-10T00:00:00Z`,
			paths:   "archive:,archive:data/,work:,work:proj,work:proj/runs",
			largest: "work:proj,archive:data/,work:proj/runs,archive:,work:",
			groups:  "=1,rnaseq=2,sigma=2",
		},
		{
			query:   `refreshed:*`,
			paths:   "archive:data/,archive:data/logs/,archive:data/x.bam,work:other,work:proj,work:proj/runs,work:proj/runs/r1",
			largest: "work:proj,archive:data/,archive:data/x.bam,work:proj/runs,archive:data/logs/,work:proj/runs/r1,work:other",
			groups:  "rnaseq=5,sigma=2",
		},
		{
			query:   `refreshed:<2026-09-01T00:00:00Z`,
			paths:   "archive:data/logs/,archive:data/x.bam,work:other,work:proj/runs/r1",
			largest: "archive:data/x.bam,archive:data/logs/,work:proj/runs/r1,work:other",
			groups:  "rnaseq=3,sigma=1",
		},
		{
			query:   `modified:>=2026-03-01T00:00:00Z`,
			paths:   "archive:data/logs/,work:proj/runs,work:proj/runs/r1",
			largest: "work:proj/runs,archive:data/logs/,work:proj/runs/r1",
			groups:  "rnaseq=3",
		},
		{
			query:   `file_size:>=28 file_size:<100`,
			paths:   "archive:data/logs/,archive:data/x.bam,work:proj/runs,work:proj/runs/r1",
			largest: "archive:data/x.bam,work:proj/runs,archive:data/logs/,work:proj/runs/r1",
			groups:  "rnaseq=4",
		},
		{
			query:   `on_disk:>=4096`,
			paths:   "work:proj,work:proj/runs/r1",
			largest: "work:proj,work:proj/runs/r1",
			groups:  "rnaseq=1,sigma=1",
		},
		{
			query:   `size:<=1MiB`,
			paths:   "archive:data/,archive:data/logs/,archive:data/x.bam,work:proj/runs/r1",
			largest: "archive:data/,archive:data/x.bam,archive:data/logs/,work:proj/runs/r1",
			groups:  "rnaseq=4",
		},
		{
			query:   `pipeline:rnaseq direct:outcome:failed -stage:* refresh:truncated,full registered:>=2026-01-10T00:00:00Z refreshed:* modified:<2026-09-01T00:00:00Z file_size:>=28 size:<=1MiB`,
			paths:   "archive:data/x.bam",
			largest: "archive:data/x.bam",
			groups:  "rnaseq=1",
		},
	} {
		filter := `"query":` + strconv.Quote(test.query)
		total := int64(len(strings.Split(test.paths, ",")))
		listed := func(body string) string {
			t.Helper()
			result := record.query(t, body)
			if result.Total != total {
				t.Errorf("%s: total %d, want %d", body, result.Total, total)
			}
			names := make([]string, len(result.Items))
			for index, item := range result.Items {
				names[index] = slugs.Replace(item.StorageID) + ":" + item.Path
			}
			return strings.Join(names, ",")
		}
		body := `{"filter":{` + filter + `},"limit":1000}`
		if got := listed(body); got != test.paths {
			t.Errorf("%s = %s, want %s", body, got, test.paths)
		}
		body = `{"filter":{` + filter + `},"sort":"file_size","direction":"desc","limit":1000}`
		if got := listed(body); got != test.largest {
			t.Errorf("%s = %s, want %s", body, got, test.largest)
		}

		body = `{"filter":{` + filter + `},"include":["summary"],"group_figures":"record"}`
		if summary := record.query(t, body); summary.Total != total || summary.Summary.PathCount != total {
			t.Errorf("%s: total %d, summary counts %d, want %d", body, summary.Total, summary.Summary.PathCount, total)
		}
		body = `{"filter":{` + filter + `},"include":["groups"],"group_by":["pipeline"],"group_figures":"record"}`
		grouped := record.query(t, body)
		var counts []string
		for _, value := range grouped.Groups["pipeline"].Values {
			name := ""
			if value.Value != nil {
				name = *value.Value
			}
			counts = append(counts, fmt.Sprintf("%s=%d", name, value.PathCount))
		}
		slices.Sort(counts)
		if got := strings.Join(counts, ","); grouped.Total != total || got != test.groups {
			t.Errorf("%s: total %d, groups %s; want %d, %s", body, grouped.Total, got, total, test.groups)
		}
	}
}

// newFactsRecord is a Filesystem and a Bucket holding registered paths
// nested four deep: a key set at the root, overridden below and absent
// elsewhere; attributes of each type; paths never refreshed, absent,
// truncated and full; a size with no space on disk; three registration
// times.
func newFactsRecord(t *testing.T) (queryRecord, *strings.Replacer) {
	t.Helper()
	ctx := t.Context()
	clock := factsFirst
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
	register("work", "proj", `,"tags":{"stage":"keep"}`, factsFirst)
	register("work", "proj/runs", `,"tags":{"pipeline":"rnaseq","outcome":"failed"}`, factsFirst)
	register("work", "proj/runs/r1", `,"description":"Sigma: exit code 137","attributes":{"exit":137,"status":"failed","cached":true}`, factsSecond)
	register("work", "proj/runs/r1/out", `,"attributes":{"exit":"n/a","note":null}`, factsSecond)
	register("work", "other", `,"tags":{"owner":"Diaz, \"A\""}`, factsThird)
	register("work", "empty", ``, factsThird)
	register("archive", "data/", `,"tags":{"pipeline":"rnaseq","owner":"Diaz, \"A\""}`, factsFirst)
	register("archive", "data/x.bam", `,"tags":{"outcome":"failed"},"attributes":{"exit":0}`, factsSecond)
	register("archive", "data/logs/", ``, factsThird)
	register("archive", "loose", `,"description":"exit code"`, factsThird)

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
	observe(base.id, "proj", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: directory(12, 2<<20, size(2<<20), early), ObservedAt: factsLater})
	observe(base.id, "proj/runs", storage.ObservationRecord{Kind: observation.KindDirectory, Coverage: observation.CoverageTruncated, Stats: directory(3, 60, nil, mid), ObservedAt: factsLater})
	observe(base.id, "proj/runs/r1", storage.ObservationRecord{Kind: observation.KindFile, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 4096, SizeBytes: size(28), AllocatedBytes: size(4096), ModifiedAt: &mid}, ObservedAt: mid})
	observe(base.id, "other", storage.ObservationRecord{Kind: observation.KindAbsent, Coverage: observation.CoverageFull, ObservedAt: mid})
	observe(bucket, "data/", storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: directory(2, 1<<20, nil, early), ObservedAt: factsLater})
	observe(bucket, "data/x.bam", storage.ObservationRecord{Kind: observation.KindObject, Coverage: observation.CoverageFull, Exact: &storage.ExactRecord{Bytes: 99, SizeBytes: size(99), ModifiedAt: &early}, ObservedAt: early})
	observe(bucket, "data/logs/", storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageTruncated, Stats: directory(1, 30, nil, mid), ObservedAt: mid})

	return record, strings.NewReplacer(base.id.String(), "work", bucket.String(), "archive")
}
