// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	swathlisting "github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// summaryWire computes a summary over keys of one byte each and returns the
// report as the wire carries it.
func summaryWire(t *testing.T, keys ...string) map[string]json.RawMessage {
	t.Helper()
	summary, err := pathshape.Compute(t.Context(), func(visit func(string, int64) error) error {
		for _, key := range keys {
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	body, err := json.Marshal(patternReport(summary))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(body, &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestSummaryReportWire(t *testing.T) {
	days := []string{"ts/2026-01-01T00:00:00Z.json", "ts/2026-01-02T00:00:00Z.json", "ts/2026-01-03T00:00:00Z.json"}

	t.Run("uncovered folder", func(t *testing.T) {
		wire := summaryWire(t, append(days, "notes/readme")...)
		if got, want := string(wire["uncovered_branches"]), `[{"covered":{"allocated_bytes":null,"file_count":0,"size_bytes":0,"unmeasured_entries":0,"unsized_files":0},"name":"notes","subtree":{"allocated_bytes":null,"file_count":1,"size_bytes":1,"unmeasured_entries":0,"unsized_files":0},"unexplained_bytes":1}]`; got != want {
			t.Errorf("uncovered_branches = %s, want %s", got, want)
		}
		if got, want := string(wire["algorithm_version"]), `"sample-frozen-24"`; got != want {
			t.Errorf("algorithm_version = %s, want %s", got, want)
		}
		if got, want := string(wire["candidate_count"]), `1`; got != want {
			t.Errorf("candidate_count = %s, want %s", got, want)
		}

		var rows []struct {
			Fields []json.RawMessage `json:"fields"`
		}
		if err := json.Unmarshal(wire["rows"], &rows); err != nil || len(rows) != 1 || len(rows[0].Fields) != 1 {
			t.Fatalf("rows = %s, %v", wire["rows"], err)
		}
		want := `{"calendar_timestamp":false,"distinct":3,"distinct_more_than":null,"distinct_numbers":null,"fixed_width":20,"max":"2026-01-03T00:00:00Z","min":"2026-01-01T00:00:00Z","missing_count":null,"missing_examples":[],"name":null,"placeholder":1,"range_status":null,"same_as_field":null,"top_values":[{"file_count":1,"value":"2026-01-01T00:00:00Z"},{"file_count":1,"value":"2026-01-02T00:00:00Z"},{"file_count":1,"value":"2026-01-03T00:00:00Z"}],"type":"iso_timestamp","values":null}`
		if got := string(rows[0].Fields[0]); got != want {
			t.Errorf("field = %s\nwant %s", got, want)
		}
	})

	t.Run("no uncovered folder", func(t *testing.T) {
		wire := summaryWire(t, days...)
		for _, name := range []string{"uncovered_branches", "caps", "descriptor_files"} {
			if got := string(wire[name]); got != `[]` {
				t.Errorf("%s = %s, want []", name, got)
			}
		}
	})
}

func TestPatternFoldersPreservesSizeOrder(t *testing.T) {
	s := pathshape.Summary{Folders: []pathshape.NamedMeasure{
		{Name: "z", Measure: pathshape.Measure{Count: 1, Size: 2}},
		{Name: "a", Measure: pathshape.Measure{Count: 1, Size: 1}},
	}}
	folders := patternFolders(s)
	if len(folders) != 2 || folders[0].Name != "z" || folders[1].Name != "a" {
		t.Fatalf("folders = %+v", folders)
	}
}

// TestUncoveredBranchCoveredMeasure gives a Filesystem's uncovered folder
// the files the rows hold as a Measure: their length in size_bytes and
// their space on disk in allocated_bytes, which the folder's share is of.
func TestUncoveredBranchCoveredMeasure(t *testing.T) {
	summary, err := pathshape.ComputeFilesystem(t.Context(), func(recount bool, visit func(string, int64, int64) error) (pathshape.ScopeFigures, error) {
		var total pathshape.Measure
		file := func(key string, allocated, length int64) error {
			if recount {
				total.Count++
				total.Size += allocated
				total.Entries++
				total.Length += length
			}
			return visit(key, allocated, length)
		}
		for day := 1; day <= 9; day++ {
			if err := file(fmt.Sprintf("ts/2026-01-0%dT00:00:00Z.json", day), 4096, 10); err != nil {
				return pathshape.ScopeFigures{}, err
			}
		}
		if err := file("ts/notes", 8*4096, 3); err != nil {
			return pathshape.ScopeFigures{}, err
		}
		if !recount {
			return pathshape.ScopeFigures{}, nil
		}
		return pathshape.ScopeFigures{
			Total:    total,
			Children: []pathshape.ScopeFolder{{Label: "ts/", Measure: total}},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	report := patternReport(summary)
	if len(report.UncoveredBranches) != 1 {
		t.Fatalf("uncovered_branches = %+v", report.UncoveredBranches)
	}
	body, err := json.Marshal(report.UncoveredBranches[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"covered":{"allocated_bytes":36864,"file_count":9,"size_bytes":90,"unmeasured_entries":0,"unsized_files":0},"name":"ts","subtree":{"allocated_bytes":69632,"file_count":10,"size_bytes":93,"unmeasured_entries":0,"unsized_files":0},"unexplained_bytes":32768}`
	if got := string(body); got != want {
		t.Errorf("branch = %s\nwant %s", got, want)
	}
}

// A field carries the gaps in its range, and none of them where another
// release made the summary.
func TestPatternFieldCarriesGaps(t *testing.T) {
	two := int64(2)
	st := pathshape.FieldStatistics{Distinct: 12, DistinctNumbers: 11, Range: "incomplete", Missing: &two, MissingExamples: []string{"06", "09"}}
	for claims, want := range map[bool]string{
		true:  `{"distinct_numbers":11,"missing_count":2,"missing_examples":["06","09"],"range_status":"incomplete"}`,
		false: `{"distinct_numbers":11,"missing_count":null,"missing_examples":[],"range_status":null}`,
	} {
		field := patternField(pathshape.Evidence{Type: "COUNTER", Complete: true, Min: "1", Max: "13", Statistics: &st}, claims)
		data, err := json.Marshal(field)
		if err != nil {
			t.Fatal(err)
		}
		var all map[string]json.RawMessage
		if err := json.Unmarshal(data, &all); err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(map[string]json.RawMessage{"distinct_numbers": all["distinct_numbers"], "missing_count": all["missing_count"], "missing_examples": all["missing_examples"], "range_status": all["range_status"]})
		if err != nil || string(got) != want {
			t.Errorf("claims %v: %s, %v\nwant %s", claims, got, err, want)
		}
	}
}

// A zero-padded interior value can exceed the limit even when the
// smallest and largest spellings both fit.
func TestPatternFieldOverlongInterior(t *testing.T) {
	for _, width := range []int{pathshape.TemplateValueBytes, pathshape.TemplateValueBytes + 1} {
		middle := strings.Repeat("0", width-1) + "2"
		// Repeated values rank the long spelling outside the top five.
		keys := []string{"part-" + middle + ".bin"}
		for _, n := range []string{"01", "03", "04", "05", "06"} {
			keys = append(keys, "part-"+n+".bin", "part-"+n+".bin")
		}
		wire := summaryWire(t, keys...)
		var rows []struct {
			Fields []map[string]json.RawMessage `json:"fields"`
		}
		if err := json.Unmarshal(wire["rows"], &rows); err != nil || len(rows) != 1 || len(rows[0].Fields) != 1 {
			t.Fatalf("rows = %s, %v", wire["rows"], err)
		}
		field := rows[0].Fields[0]
		for name, want := range map[string]string{"min": `"01"`, "max": `"06"`, "range_status": `"complete"`, "missing_count": "0"} {
			if width > pathshape.TemplateValueBytes {
				want = "null"
			}
			if got := string(field[name]); got != want {
				t.Errorf("%d bytes: %s = %s, want %s", width, name, got, want)
			}
		}
	}
}

// largePatterns is a Bucket's inventory of three objects under big/, read
// with no limit (explore.PatternsRequest.ReadLarge) as a read that stops
// early where stopped is set, or that holds until its context ends, having
// read seven entries, where hold is set. reads counts its reads.
type largePatterns struct {
	memoryInventory
	stopped, hold bool
	reads         *atomic.Int32
}

func newLargePatterns(stopped, hold bool) largePatterns {
	return largePatterns{
		memoryInventory: memoryInventory{objects: map[string]int64{"big/run-1.bin": 1, "big/run-2.bin": 1, "big/run-3.bin": 1}},
		stopped:         stopped, hold: hold, reads: new(atomic.Int32),
	}
}

func (source largePatterns) LargeBucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string) (pathshape.Summary, bool, error) {
	source.reads.Add(1)
	if source.hold {
		<-ctx.Done()
		return pathshape.Summary{}, false, &pathshape.Stopped{Entries: 7, Err: ctx.Err()}
	}
	summary, err := pathshape.Compute(ctx, func(visit func(string, int64) error) error {
		for _, key := range []string{"run-1.bin", "run-2.bin"} {
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	return summary, source.stopped, err
}

func largeSummaryBackend(t *testing.T, source largePatterns) Backend {
	t.Helper()
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	return summaryBackendWithInventoryLimit(t, record, bucket, source, new(int64(2)))
}

// TestSummaryOfALargeFolder lowers the limit of a summary read on request
// below the three objects under big/: by default the answer is
// PATH_PATTERNS_READ_LIMIT with the count and the reason, and nothing is
// read; with read_large, a read that stopped early answers its objects
// with read_stopped and truncated coverage, which a read-only server does
// not keep, and one that completed has neither and may be kept; a read that
// its time limit ends is PATH_PATTERNS_TIME_LIMIT with what it read.
func TestSummaryOfALargeFolder(t *testing.T) {
	params := func(readLarge bool) *apiv1.GetPathPatternsParams {
		path := "big/"
		if !readLarge {
			return &apiv1.GetPathPatternsParams{Path: &path}
		}
		return &apiv1.GetPathPatternsParams{Path: &path, ReadLarge: new(true)}
	}

	t.Run("by default", func(t *testing.T) {
		source := newLargePatterns(false, false)
		_, err := localClient(t, largeSummaryBackend(t, source)).GetPathPatternsWithResponse(t.Context(), "archive", params(false))
		failure := wantFailure(t, err, apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity)
		wantFailureDetails(t, failure, map[string]any{"path": "big/", "entries_read": 0, "limit_entries": 2, "file_count": 3, "reason": "not_registered"})
		if source.reads.Load() != 0 {
			t.Error("a refused summary read its folder")
		}
	})

	for _, stopped := range []bool{true, false} {
		t.Run(map[bool]string{true: "stopped", false: "completed"}[stopped], func(t *testing.T) {
			ops := &operations{backend: largeSummaryBackend(t, newLargePatterns(stopped, false))}
			hold := &answerHold{}
			ctx := context.WithValue(t.Context(), answerHoldKey{}, hold)
			response, err := ops.GetPathPatterns(ctx, apiv1.GetPathPatternsRequestObject{Storage: "archive", Params: *params(true)})
			report, ok := response.(apiv1.GetPathPatterns200JSONResponse)
			if err != nil || !ok {
				t.Fatalf("read_large = %v %v", response, err)
			}
			if stopped != (report.ReadStopped != nil) || stopped != (report.Coverage == apiv1.CoverageTruncated) || report.UnreadEntriesOnly != nil ||
				stopped && (report.ReadStopped.LimitSeconds != 30 || report.ReadStopped.FileCount == nil || *report.ReadStopped.FileCount != 3) ||
				report.Subtree.FileCount == nil || *report.Subtree.FileCount != 2 {
				t.Fatalf("read_large answer = %+v", report)
			}
			if hold.unkept.Load() != stopped {
				t.Errorf("a read-only server keeps the answer: %v, want %v", !hold.unkept.Load(), !stopped)
			}
		})
	}

	t.Run("time limit", func(t *testing.T) {
		previous := patternsLimit
		patternsLimit = time.Second
		t.Cleanup(func() { patternsLimit = previous })
		_, err := localClient(t, largeSummaryBackend(t, newLargePatterns(false, true))).GetPathPatternsWithResponse(t.Context(), "archive", params(true))
		failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
		wantFailureDetails(t, failure, map[string]any{"path": "big/", "entries_read": 7, "limit_seconds": 1})
	})

	t.Run("live", func(t *testing.T) {
		live := params(true)
		live.Source = new(apiv1.SourceLive)
		_, err := localClient(t, largeSummaryBackend(t, newLargePatterns(false, false))).GetPathPatternsWithResponse(t.Context(), "archive", live)
		failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
		if failure.Details()["field"] != "read_large" {
			t.Fatalf("details = %v", failure.Details())
		}
	})
}

// storedAt is inventoryInUse whose path stored holds a complete stored
// summary of the inventory in use.
type storedAt struct {
	inventoryInUse
	stored  string
	summary []byte
}

func (record storedAt) StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error) {
	if path != record.stored {
		return record.inventoryInUse.StoredPatterns(ctx, id, path)
	}
	return storage.StoredPatterns{InventoryID: record.handle.InventoryID, ManifestSHA256: record.handle.ManifestSHA256, Complete: true, Summary: record.summary}, nil
}

// A stored answer says when another release's algorithm made it, counted or
// estimated, and one of this release does not. What another release did not
// count, or an estimate cannot, is null and never 0.
func TestStoredSummaryOfAnotherAlgorithm(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	backend := summaryBackendWithInventory(t, record, bucket, emptyHeld{})
	inventory, manifest := extid.Payload{1, 2, 3}, strings.Repeat("a", 64)
	finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}

	for _, tc := range []struct {
		version          string
		estimate         bool
		outdated         bool
		markers, skipped string
	}{
		{pathshape.AlgorithmVersion, false, false, "13", "2"},
		{"sample-frozen-17", false, true, "null", "null"},
		{pathshape.EstimateVersion, true, false, "13", "null"},
		{"sample-estimate-10", true, true, "null", "null"},
	} {
		sampled := storage.ScanFileLimit + 1
		summary := pathshape.Summary{Version: tc.version, Total: pathshape.Measure{Count: sampled}, Inference: pathshape.Inference{SampleSize: &sampled}}
		if tc.estimate {
			summary.Inference.Estimate = &pathshape.Estimate{Eligible: sampled}
		}
		if !tc.outdated {
			summary.Outside = pathshape.OutsideSummary{Unnamed: 13, FolderMarkers: 13}
			if !tc.estimate {
				summary.Outside.Skipped = 2
			}
		}
		stored, err := storage.EncodeStoredPatterns(summary)
		if err != nil {
			t.Fatal(err)
		}
		repository := storedAt{inventoryInUse{Store: record.store, id: bucket, handle: handle}, "", stored}
		backend.Service = teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
		backend.Explore = teststorage.NewExplore(repository, explore.Readers{Usages: emptyHeld{}}, nil)
		response, err := localClient(t, backend).GetPathPatternsWithResponse(t.Context(), "archive", nil)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("%s: status %d, error %v", tc.version, response.StatusCode(), err)
		}
		got := response.JSON200
		if outdated := got.OutdatedAlgorithm != nil && *got.OutdatedAlgorithm; outdated != tc.outdated || got.AlgorithmVersion != tc.version {
			t.Errorf("%s: algorithm %s, outdated %t, want %t", tc.version, got.AlgorithmVersion, outdated, tc.outdated)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(response.Body, &wire); err != nil {
			t.Fatal(err)
		}
		if markers, skipped := string(wire["outside_folder_marker_count"]), string(wire["outside_skipped_count"]); markers != tc.markers || skipped != tc.skipped {
			t.Errorf("%s: folder markers %s and skipped %s, want %s and %s", tc.version, markers, skipped, tc.markers, tc.skipped)
		}
	}
}

// heldLarge is largePatterns whose reads with no limit wait for release,
// noting in started that each began.
type heldLarge struct {
	largePatterns
	started chan struct{}
	release chan struct{}
}

func (source heldLarge) LargeBucketPatterns(ctx context.Context, bucket storage.BucketRecord, id extid.StorageID, handle storage.InventoryHandleRecord, path string) (pathshape.Summary, bool, error) {
	source.started <- struct{}{}
	<-source.release
	return source.largePatterns.LargeBucketPatterns(ctx, bucket, id, handle, path)
}

// TestReadOnlySummaryTakesATurnOnlyToRead asks a read-only server through
// its handler, with its two turns among the reads of inventories held by
// two reads of large folders (read_large): a stored answer and a refusal
// by the record's own count take no turn and answer at once, while a
// summary that counts objects from the key index waits for one and is
// UNAVAILABLE past scanWait, not PATH_PATTERNS_TIME_LIMIT, though
// patternsLimit is shorter than its wait, and so does a read_large,
// and a path without its final slash, which is decided from the inventory
// before the folder's size.
// Once the reads end, their turns are free again.
func TestReadOnlySummaryTakesATurnOnlyToRead(t *testing.T) {
	wait, previous := scanWait, patternsLimit
	scanWait, patternsLimit = 300*time.Millisecond, time.Minute
	t.Cleanup(func() { scanWait, patternsLimit = wait, previous })

	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	inventory, manifest := extid.Payload{1, 2, 3}, strings.Repeat("a", 64)
	finished, files := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC), int64(3)
	if _, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: t.TempDir(), ImportedAt: finished,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: new(finished), ListingFinishedAt: finished, ManifestSHA256: manifest, FileCount: &files},
	}); err != nil {
		t.Fatal(err)
	}
	kept, err := pathshape.Compute(t.Context(), func(visit func(string, int64) error) error { return visit("a", 1) })
	if err != nil {
		t.Fatal(err)
	}
	stored, err := storage.EncodeStoredPatterns(kept)
	if err != nil {
		t.Fatal(err)
	}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}
	repository := storedAt{inventoryInUse{Store: record.store, id: bucket, handle: handle}, "kept/", stored}
	source := heldLarge{newLargePatterns(false, false), make(chan struct{}, 2), make(chan struct{})}
	source.objects["kept/a"] = 1
	backend := Backend{
		Service:  teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil),
		Explore:  teststorage.NewExplore(repository, explore.Readers{Usages: source, ScanFileLimit: new(int64(2))}, nil),
		Store:    record.backend.Store,
		ReadOnly: true,
	}
	client := localClient(t, backend)
	ask := func(path string, readLarge bool) error {
		params := &apiv1.GetPathPatternsParams{Path: &path}
		if readLarge {
			params.ReadLarge = new(true)
		}
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", params)
		return err
	}

	held := make(chan error, 2)
	for range 2 {
		go func() { held <- ask("big/", true) }()
		<-source.started
	}
	// The reads begun keep their minute; a wait for a turn spends none of
	// the time of a read, however short.
	patternsLimit = 100 * time.Millisecond
	start := time.Now()
	if err := ask("kept/", false); err != nil {
		t.Errorf("a stored answer = %v", err)
	}
	wantFailureDetails(t, wantFailure(t, ask("", false), apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity),
		map[string]any{"path": "", "entries_read": 0, "limit_entries": 2, "file_count": 3, "reason": "not_analyzed"})
	if took := time.Since(start); took >= scanWait {
		t.Errorf("the answers that take no turn took %v", took)
	}
	wantFailure(t, ask("big/", false), apierr.CodeUnavailable, http.StatusServiceUnavailable)
	wantFailure(t, ask("big/", true), apierr.CodeUnavailable, http.StatusServiceUnavailable)
	// big, without its final slash, is decided from the inventory before
	// the folder's size is: that read takes a turn too.
	wantFailure(t, ask("big", false), apierr.CodeUnavailable, http.StatusServiceUnavailable)

	patternsLimit = time.Minute
	close(source.release)
	for range 2 {
		if err := <-held; err != nil {
			t.Errorf("a held read = %v", err)
		}
	}
	wantFailure(t, ask("big/", false), apierr.CodePathPatternsReadLimit, http.StatusUnprocessableEntity)
	source.started = make(chan struct{}, 2)
	if err := ask("big/", true); err != nil {
		t.Errorf("a read once the turns are free = %v", err)
	}
	if source.reads.Load() != 3 {
		t.Errorf("read %d times, want 3", source.reads.Load())
	}
}

// heldPatterns is a Bucket's inventory of three keys whose summary read
// holds: the pass numbered hold (1 the first, 2 the recount) reads the
// first after keys, closes held and waits until its context ends, then
// returns fail, or the context's error when fail is nil. A hold of 3 holds
// the finished summary at its return.
type heldPatterns struct {
	memoryInventory
	hold  int
	after int
	fail  error
	held  chan struct{}
}

func (source heldPatterns) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	pass := 0
	summary, err := pathshape.Compute(ctx, func(visit func(string, int64) error) error {
		pass++
		for i, key := range []string{"run-1.bin", "run-2.bin", "run-3.bin"} {
			if pass == source.hold && i == source.after {
				close(source.held)
				<-ctx.Done()
				if source.fail != nil {
					return source.fail
				}
				return ctx.Err()
			}
			if err := visit(key, 1); err != nil {
				return err
			}
		}
		return nil
	})
	if source.hold == 3 {
		close(source.held)
		<-ctx.Done()
	}
	return summary, err
}

// heldFilesystemPatterns reads measured rows and holds the completed result.
type heldFilesystemPatterns struct {
	memoryInventory
	rows []swathlisting.Entry
	held chan struct{}
}

func (source heldFilesystemPatterns) FilesystemPatterns(ctx context.Context, _ storage.FilesystemRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, explore.FilesystemPatternsGaps, error) {
	var entriesRead int64
	summary, err := pathshape.ComputeFilesystem(ctx, func(_ bool, visit func(string, int64, int64) error) (pathshape.ScopeFigures, error) {
		var entries int64
		seen := make(map[[2]uint64]struct{})
		for _, row := range source.rows {
			entries++
			if row.Kind != swathlisting.KindFile {
				continue
			}
			if *row.Links > 1 {
				identity := [2]uint64{*row.Device, *row.Inode}
				if _, ok := seen[identity]; ok {
					continue
				}
				seen[identity] = struct{}{}
			}
			if err := visit(string(row.Key), *row.Size, *row.Size); err != nil {
				return pathshape.ScopeFigures{}, err
			}
		}
		entriesRead = max(entriesRead, entries)
		return pathshape.ScopeFigures{}, nil
	})
	if err == nil {
		summary.EntriesRead = entriesRead
		close(source.held)
		<-ctx.Done()
	}
	return summary, explore.FilesystemPatternsGaps{}, err
}

func heldSummaryBackend(t *testing.T, source heldPatterns) Backend {
	t.Helper()
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	return summaryBackendWithInventory(t, record, bucket, source)
}

func summaryBackendWithInventory(t *testing.T, record testRecord, id extid.StorageID, source explore.StorageUsageSource) Backend {
	t.Helper()
	return summaryBackendWithInventoryLimit(t, record, id, source, nil)
}

func summaryBackendWithInventoryLimit(t *testing.T, record testRecord, id extid.StorageID, source explore.StorageUsageSource, scanLimit *int64) Backend {
	t.Helper()
	inventory := extid.Payload{1, 2, 3}
	finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
	manifest := strings.Repeat("a", 64)
	_, _, err := record.store.InsertExternalInventory(t.Context(), storage.ExternalInventory{
		ID: inventory, StorageID: id, Location: t.TempDir(), ImportedAt: finished,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageFull, FileCount: new(int64(0)), ListingStartedAt: new(finished), ListingFinishedAt: finished, ManifestSHA256: manifest},
	})
	if err != nil {
		t.Fatal(err)
	}

	repository := inventoryInUse{Store: record.store, id: id, handle: storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	explorer := teststorage.NewExplore(repository, explore.Readers{Usages: source, ScanFileLimit: scanLimit}, nil)

	return Backend{Service: service, Explore: explorer, Store: record.backend.Store}
}

// TestSummaryTimeLimit holds the summary's read until its limit, lowered
// to one second, ends it: the answer is PATH_PATTERNS_TIME_LIMIT with the
// distinct entries read, which in the recount are the three of the first
// pass and not those of both passes, and for a summary finished as the
// limit ends are all three. A read that fails of itself as the limit ends,
// here a listing the source refuses as unreadable, is answered by that
// failure, INVENTORY_NOT_USABLE. A caller that gives up while the read
// is held is answered CANCELED, as before the limit, even when the read
// then fails of itself.
func TestSummaryTimeLimit(t *testing.T) {
	limit := patternsLimit
	t.Cleanup(func() { patternsLimit = limit })

	t.Run("limit", func(t *testing.T) {
		patternsLimit = time.Second
		for _, tc := range []struct {
			name        string
			hold, after int
			entries     int64
		}{
			{"first pass", 1, 2, 2},
			{"recount", 2, 1, 3},
			{"at its return", 3, 0, 3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				held := make(chan struct{})
				client := localClient(t, heldSummaryBackend(t, heldPatterns{hold: tc.hold, after: tc.after, held: held}))
				_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
				select {
				case <-held:
				default:
					t.Fatal("the read was never held")
				}
				failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
				wantFailureDetails(t, failure, map[string]any{"path": "", "entries_read": tc.entries, "limit_seconds": 1})
			})
		}

		t.Run("non-files and aliases at its return", func(t *testing.T) {
			t.Parallel()
			record := newTestRecord(t)
			held := make(chan struct{})
			length, single, linked, device, inode := int64(1), uint32(1), uint32(2), uint64(1), uint64(2)
			source := heldFilesystemPatterns{held: held, rows: []swathlisting.Entry{
				{Key: []byte("runs/"), Kind: swathlisting.KindDir, Device: &device},
				{Key: []byte("runs/run-1.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &linked, Device: &device, Inode: &inode},
				{Key: []byte("runs/run-2.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &single},
				{Key: []byte("runs/run-3.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &single},
				{Key: []byte("runs/run-4.bin"), Kind: swathlisting.KindFile, Size: &length, Links: &linked, Device: &device, Inode: &inode},
			}}
			client := localClient(t, summaryBackendWithInventory(t, record, record.id, source))
			_, err := client.GetPathPatternsWithResponse(t.Context(), "work", nil)
			select {
			case <-held:
			default:
				t.Fatal("the completed Filesystem read was never held")
			}
			failure := wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
			wantFailureDetails(t, failure, map[string]any{"path": "", "entries_read": 5, "limit_seconds": 1})
		})
	})

	t.Run("unreadable as the limit ends", func(t *testing.T) {
		patternsLimit = time.Second
		held := make(chan struct{})
		unreadable := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused: not the attached dataset; re-attach a Swath dataset", nil)
		client := localClient(t, heldSummaryBackend(t, heldPatterns{hold: 1, after: 2, fail: unreadable, held: held}))
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
		select {
		case <-held:
		default:
			t.Fatal("the read was never held")
		}
		wantFailure(t, err, apierr.CodeInventoryNotUsable, http.StatusConflict)
	})

	t.Run("caller cancels", func(t *testing.T) {
		patternsLimit = time.Hour
		for _, tc := range []struct {
			name string
			fail error
		}{
			{"read ends", nil},
			{"read then fails", errors.New("the listing cannot be read")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				held := make(chan struct{})
				handler := NewHandler(heldSummaryBackend(t, heldPatterns{hold: 1, after: 2, fail: tc.fail, held: held}))
				ctx, cancel := context.WithCancel(t.Context())
				go func() {
					<-held
					cancel()
				}()
				request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/storage/archive/path-patterns", nil)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)

				var body apiv1.Error
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
					t.Fatalf("answer %d %s: %v", response.Code, response.Body, err)
				}
				if response.Code != 499 || body.Error.Code != apiv1.ErrorCode(apierr.CodeCanceled) {
					t.Fatalf("answer %d %s, want 499 CANCELED", response.Code, response.Body)
				}
			})
		}
	})
}

// A summary whose reading ran out of its time is a time limit, unless it
// is a stored answer, which read no listing.
func TestSummaryOutOfTime(t *testing.T) {
	expired, cancel := context.WithDeadlineCause(t.Context(), time.Now().Add(-time.Second), errPatternsLimit)
	defer cancel()
	<-expired.Done()
	for _, tc := range []struct {
		err    error
		stored bool
		want   bool
	}{
		{nil, true, false},
		{nil, false, true},
		{context.DeadlineExceeded, false, true},
		{errors.New("the listing failed"), false, false},
	} {
		if got := outOfTime(tc.err, expired, tc.stored); got != tc.want {
			t.Errorf("%v, stored %v: %v, want %v", tc.err, tc.stored, got, tc.want)
		}
	}
	if outOfTime(nil, t.Context(), false) || outOfTime(nil, nil, false) {
		t.Error("a reading with time left ran out of it")
	}
}

// emptyHeld is a Bucket path of no object whose read holds its finished
// summary until its context ends, as one past the time limit would.
type emptyHeld struct{ memoryInventory }

func (emptyHeld) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	summary, err := pathshape.Compute(ctx, func(func(string, int64) error) error { return nil })
	<-ctx.Done()
	return summary, err
}

// movedOnce is a Bucket path whose first read finds the inventory moved
// to another version.
type movedOnce struct{ memoryInventory }

func (movedOnce) BucketPatterns(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathshape.Summary, error) {
	return pathshape.Summary{}, explore.ErrInventoryMoved
}

// storedLate is inventoryInUse whose stored summary of the root appears
// on the second lookup, the time limit having passed meanwhile.
type storedLate struct {
	inventoryInUse
	summary []byte
	lookups *int
	wait    time.Duration
}

func (record storedLate) StoredPatterns(ctx context.Context, id extid.StorageID, path string) (storage.StoredPatterns, error) {
	if *record.lookups++; *record.lookups == 1 {
		return storage.StoredPatterns{}, nil
	}
	time.Sleep(record.wait)
	return storage.StoredPatterns{InventoryID: record.handle.InventoryID, ManifestSHA256: record.handle.ManifestSHA256, Complete: true, Summary: record.summary}, nil
}

// A read of no object that ends past its time limit is the time limit,
// as any read is; a stored answer found after a move is no read, and
// stands though the reading of the first attempt ran out of time.
func TestSummaryTimeLimitOfAnswersThatReadNothing(t *testing.T) {
	limit := patternsLimit
	t.Cleanup(func() { patternsLimit = limit })
	patternsLimit = 200 * time.Millisecond

	t.Run("empty read", func(t *testing.T) {
		record := newTestRecord(t)
		slug, region := "archive", "us-east-1"
		bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
		client := localClient(t, summaryBackendWithInventory(t, record, bucket, emptyHeld{}))
		_, err := client.GetPathPatternsWithResponse(t.Context(), "archive", nil)
		wantFailure(t, err, apierr.CodePathPatternsTimeLimit, http.StatusUnprocessableEntity)
	})

	t.Run("stored after a move", func(t *testing.T) {
		record := newTestRecord(t)
		slug, region := "archive", "us-east-1"
		bucket := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
		backend := summaryBackendWithInventory(t, record, bucket, movedOnce{})
		kept, err := pathshape.Compute(t.Context(), func(visit func(string, int64) error) error { return visit("a", 1) })
		if err != nil {
			t.Fatal(err)
		}
		stored, err := storage.EncodeStoredPatterns(kept)
		if err != nil {
			t.Fatal(err)
		}
		inventory, manifest := extid.Payload{1, 2, 3}, strings.Repeat("a", 64)
		finished := time.Date(2026, 11, 24, 3, 9, 41, 0, time.UTC)
		handle := storage.InventoryHandleRecord{InventoryID: &inventory, PublishedAt: finished, ManifestSHA256: manifest, ListingFinishedAt: &finished}
		repository := storedLate{inventoryInUse{Store: record.store, id: bucket, handle: handle}, stored, new(0), 2 * patternsLimit}
		backend.Service = teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
		backend.Explore = teststorage.NewExplore(repository, explore.Readers{Usages: movedOnce{}}, nil)
		response, err := localClient(t, backend).GetPathPatternsWithResponse(t.Context(), "archive", nil)
		if err != nil || response.JSON200 == nil || response.JSON200.Subtree.FileCount == nil || *response.JSON200.Subtree.FileCount != 1 {
			t.Fatalf("status %d, error %v", response.StatusCode(), err)
		}
	})
}
