// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// TestUsageQueryReadsAnInstant reads a usage report's query that holds
// RFC 3339 instants, which the server reads as a request's timestamp:
// with an offset, with nine fractional digits, none rounded, and a date
// for its whole day in UTC.
// The query is the one parameter that filters by time: a parameter by
// another name is unknown.
func TestUsageQueryReadsAnInstant(t *testing.T) {
	backend, _, _, _ := memoryBucketBackend(t, memoryInventory{
		objects: map[string]int64{"a": 1, "b": 1, "c": 1},
		modified: map[string]time.Time{
			"a": time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC),
			"b": time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			"c": time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC),
		},
	})
	client := localClient(t, backend)
	read := func(raw string) (int64, error) {
		t.Helper()
		response, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
			request.URL.RawQuery = raw
			return nil
		})
		if err != nil {
			return 0, err
		}
		if response.JSON200 == nil || response.JSON200.Subtree.FileCount == nil {
			t.Fatalf("%s: %s", raw, response.Body)
		}
		return *response.JSON200.Subtree.FileCount, nil
	}

	for query, want := range map[string]int64{
		"modified:>=2026-03-01T00:00:00Z":                                2, // b, c
		"modified:>=2026-03-01T02:00:00+02:00":                           2, // the same instant, with an offset
		"modified:>=2026-03-01T00:00:00Z modified:<2026-03-02T00:00:00Z": 1, // b
		"modified:<2026-03-01T00:00:00.000000001Z":                       2, // a, b: nine digits, none rounded
		"modified:2026-03-01":                                            1, // b: the day
	} {
		if got, err := read("query=" + url.QueryEscape(query)); err != nil || got != want {
			t.Errorf("%s: %d files, %v; want %d", query, got, err, want)
		}
	}

	// A raw "+" is a space: refused at the term, never read as another
	// instant.
	_, err := read("query=modified:>=2026-03-01T02:00:00+02:00")
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	wantFailureDetails(t, failure, map[string]any{"field": "query", "start": 11, "end": 30})

	_, err = read("modified_at_gte=2026-03-01T00:00:00Z")
	failure = wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if failure.Message() != "unknown query parameter" {
		t.Errorf("modified_at_gte: %q, want unknown query parameter", failure.Message())
	}
}

// TestUsageQueryIsRefusedAsFilterQueryIs refuses a usage report's query
// that cannot be read as the paths query's filter.query is refused, with
// the field query and the position of the fault in characters, and one
// given empty or twice.
func TestUsageQueryIsRefusedAsFilterQueryIs(t *testing.T) {
	client, _, _, _ := memoryBucketClient(t, nil)
	for raw, details := range map[string]map[string]any{
		"query=" + url.QueryEscape("ext:bam registered:>now-7d"): {"field": "query", "start": 8, "end": 19},
		"query=" + url.QueryEscape("a:😀 path:x"):                 {"field": "query", "start": 4, "end": 9},
		"query=sigma":           {"field": "query", "start": 0, "end": 5},
		"query=":                {"field": "query"},
		"query=%FF":             {"field": "query"},
		"query=a:b&query=c:d":   {"field": "query"},
		"query=a:b&tag=owner=x": {"field": "tag"},
	} {
		_, err := client.GetUsageWithResponse(t.Context(), "archive", nil, func(_ context.Context, request *http.Request) error {
			request.URL.RawQuery = raw
			return nil
		})
		failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
		wantFailureDetails(t, failure, details)
		if raw == "query=ext%3Abam+registered%3A%3Enow-7d" {
			if want := "query: registered: is of a registered path, not of a file; it is read in a paths query (at character 9)"; failure.Message() != want {
				t.Errorf("message %q, want %q", failure.Message(), want)
			}
		}
	}
}

// TestUsageQueryCountsTheFilesThatMeetIt reads a Bucket's usage under a
// query on size, tags, extension and modification time, and finds the
// files, their bytes and those of unknown length that meet it, in the
// figures and in the parts by size band and by extension alike.
func TestUsageQueryCountsTheFilesThatMeetIt(t *testing.T) {
	client := localClient(t, newUsageQueryBackend(t))
	parts := []apiv1.UsagePart{apiv1.UsagePartSizeBands, apiv1.UsagePartTypes}

	for _, test := range []struct {
		query          string
		files, bytes   int64
		unsized        int64
		bands          [5]int64 // empty, under 16 KiB, to 1 MiB, to 64 MiB, and over
		extensionFiles map[string]int64
	}{
		// A file of unknown length is in no band.
		{"file_size:0", 1, 0, 0, [5]int64{1, 0, 0, 0, 0}, map[string]int64{"txt": 1}},
		{"file_size:>0 file_size:<16KiB", 3, 405, 0, [5]int64{0, 3, 0, 0, 0}, map[string]int64{"bam": 2, "": 1}},
		{"file_size:>=16KiB file_size:<1MiB", 2, 36384, 0, [5]int64{0, 0, 2, 0, 0}, map[string]int64{"bam": 1, "txt": 1}},
		{"file_size:>=1MiB file_size:<64MiB", 2, 3145728, 0, [5]int64{0, 0, 0, 2, 0}, map[string]int64{"fastq": 1, "tsv": 1}},
		{"file_size:>=64MiB", 1, 104857600, 0, [5]int64{0, 0, 0, 0, 1}, map[string]int64{"cram": 1}},

		// A tag is the one that applies: atlas/old/ sets owner over atlas/.
		{"owner:ana", 3, 20100, 0, [5]int64{1, 1, 1, 0, 0}, map[string]int64{"bam": 2, "txt": 1}},
		{"project:atlas,orion", 8, 108023733, 0, [5]int64{1, 3, 1, 2, 1}, map[string]int64{"bam": 3, "cram": 1, "fastq": 1, "tsv": 1, "txt": 1, "": 1}},
		{"-owner:*", 5, 105922860, 1, [5]int64{0, 1, 1, 1, 1}, map[string]int64{"bam": 2, "cram": 1, "tsv": 1, "txt": 1}},
		{"(-owner:* OR owner:ana)", 8, 105942960, 1, [5]int64{1, 2, 2, 1, 1}, map[string]int64{"bam": 4, "cram": 1, "tsv": 1, "txt": 2}},
		{"owner:bo project:atlas", 2, 2097157, 0, [5]int64{0, 1, 0, 1, 0}, map[string]int64{"fastq": 1, "": 1}},

		// An extension is read in either case and behind a compression
		// suffix; -ext:* is a file with none.
		{"ext:bam", 4, 20400, 1, [5]int64{0, 2, 1, 0, 0}, map[string]int64{"bam": 4}},
		{"-ext:*", 1, 5, 0, [5]int64{0, 1, 0, 0, 0}, map[string]int64{"": 1}},

		// A bound on modified keeps the instant itself with >= and <=,
		// leaves it out with <, and keeps no file without a time.
		{"modified:>=2026-03-01T00:00:00Z modified:<=2026-11-24T03:09:41Z", 6, 105942560, 1, [5]int64{1, 0, 2, 1, 1}, map[string]int64{"bam": 2, "cram": 1, "tsv": 1, "txt": 2}},
		{"modified:>=2026-03-01T00:00:00Z modified:<2026-04-01T00:00:00Z", 3, 36384, 0, [5]int64{1, 0, 2, 0, 0}, map[string]int64{"bam": 1, "txt": 2}},

		// Every condition holds together.
		{"project:atlas,orion file_size:>0 file_size:<16KiB ext:bam modified:>=2026-01-01T00:00:00Z modified:<2027-02-01T00:00:00Z modified:<=2026-11-24T03:09:41Z", 1, 100, 0, [5]int64{0, 1, 0, 0, 0}, map[string]int64{"bam": 1}},
	} {
		t.Run(test.query, func(t *testing.T) {
			answer, err := client.GetUsageWithResponse(t.Context(), "archive", &apiv1.GetUsageParams{Query: &test.query, Include: &parts})
			if err != nil || answer.JSON200 == nil {
				t.Fatalf("usage = %v, %s", err, answer.Body)
			}
			body := answer.JSON200
			if body.Subtree.FileCount == nil || body.Subtree.SizeBytes == nil || body.SizeBands == nil || len(*body.SizeBands) != len(test.bands) || body.Types == nil {
				t.Fatalf("usage = %s", answer.Body)
			}

			if files, bytes, unsized := *body.Subtree.FileCount, *body.Subtree.SizeBytes, body.Subtree.UnsizedFiles; files != test.files || bytes != test.bytes || unsized != test.unsized {
				t.Errorf("%d files, %d bytes, %d unsized; want %d, %d, %d", files, bytes, unsized, test.files, test.bytes, test.unsized)
			}

			var bands [5]int64
			for index, band := range *body.SizeBands {
				bands[index] = *band.Subtree.FileCount
			}
			if bands != test.bands {
				t.Errorf("files by size band %v, want %v", bands, test.bands)
			}

			extensionFiles := map[string]int64{}
			for _, group := range body.Types.Top {
				extensionFiles[group.Label] = *group.Subtree.FileCount
			}
			if !reflect.DeepEqual(extensionFiles, test.extensionFiles) || body.Types.Distinct != int64(len(test.extensionFiles)) {
				t.Errorf("files by extension %v of %d, want %v", extensionFiles, body.Types.Distinct, test.extensionFiles)
			}
		})
	}
}

// newUsageQueryBackend serves a Bucket whose objects fall in every size
// band, one of unknown length; with extensions in either case, behind a
// compression suffix and none; modified on each side of a bound, with
// none and after the listing's end; under paths tagged at two depths, one
// overriding the other, and under none.
func newUsageQueryBackend(t *testing.T) Backend {
	t.Helper()
	day := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	objects := map[string]int64{
		"atlas/empty.txt":       0,
		"atlas/r1.bam":          100,
		"atlas/r2.BAM":          20000,
		"atlas/old/r3.fastq.gz": 2 << 20,
		"atlas/old/notes":       5,
		"orion/big.cram":        100 << 20,
		"orion/future.bam":      300,
		"orion/sub/y.tsv.zst":   1 << 20,
		"loose/x.txt":           16 << 10,
		"loose/unknown.bam":     -1,
	}
	modified := map[string]time.Time{
		"atlas/empty.txt":       day(2026, 3, 1),
		"atlas/r1.bam":          day(2026, 3, 1).Add(-time.Second),
		"atlas/r2.BAM":          day(2026, 3, 2).Add(12 * time.Hour),
		"atlas/old/r3.fastq.gz": day(2025, 6, 1),
		"orion/big.cram":        day(2026, 11, 20),
		"orion/future.bam":      day(2027, 1, 1),
		"orion/sub/y.tsv.zst":   day(2026, 5, 1),
		"loose/x.txt":           day(2026, 3, 1).Add(time.Microsecond),
		"loose/unknown.bam":     day(2026, 4, 1),
	}
	backend, _, _, _ := memoryBucketBackend(t, memoryInventory{objects: objects, modified: modified})

	client := localClient(t, backend)
	off := false
	for path, tags := range map[string]map[string]*string{
		"atlas/":     {"project": new("atlas"), "owner": new("ana")},
		"atlas/old/": {"owner": new("bo")},
		"orion/":     {"project": new("orion")},
	} {
		response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: path, Refresh: &off, Tags: wire.Of(tags)})
		if err != nil || response.StatusCode() >= 300 {
			t.Fatalf("register %s = %v, %v", path, response, err)
		}
	}

	return backend
}
