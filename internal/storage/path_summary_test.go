// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// recordedInventoryInUse is a record in which every storage has in use an
// inventory whose record can be read.
type recordedInventoryInUse struct {
	*storesqlite.Store
}

func (recordedInventoryInUse) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	id := extid.Payload{1}

	return storage.InventoryHandleRecord{InventoryID: &id}, true, nil
}

func (recordedInventoryInUse) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{ID: id}, nil
}

// failingPatterns is a usage report source whose Bucket patterns fail with err.
type failingPatterns struct {
	overflowingUsage
	err error
}

func (source failingPatterns) BucketPatterns(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathshape.Summary, error) {
	return pathshape.Summary{}, source.err
}

// BucketFiles counts no object, so that the patterns are read.
func (failingPatterns) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	return new(int64(0)), nil
}

// TestPathPatternsKeepsTheIdentityOfASourceFailure: only a listing that
// cannot be read is INVENTORY_NOT_USABLE; another failure of the pattern
// source reaches the caller as it was.
func TestPathPatternsKeepsTheIdentityOfASourceFailure(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	failure := apierr.New(apierr.CodeNotImplemented, "the inventory does not record the lengths needed for this usage report", nil)
	service := teststorage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingPatterns{err: failure}}, nil, nil)

	_, err := service.PathPatterns(ctx, bucket, "", storage.PatternsRequest{})
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeNotImplemented || reported.HTTPStatus() != http.StatusNotImplemented {
		t.Fatalf("PathPatterns() error = %v, want NOT_IMPLEMENTED", err)
	}
}

// TestPathPatternsAnswersARefusedListingAsUnreadable: a listing the pattern
// source refuses, such as one whose manifest changed since it was attached,
// is INVENTORY_NOT_USABLE with the reason unreadable, as getPathPatterns
// requires.
func TestPathPatternsAnswersARefusedListingAsUnreadable(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	refusal := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused: not the attached dataset; re-attach a Swath dataset", nil)
	service := teststorage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingPatterns{err: refusal}}, nil, nil)

	_, err := service.PathPatterns(ctx, bucket, "", storage.PatternsRequest{})
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeInventoryNotUsable || reported.HTTPStatus() != http.StatusConflict {
		t.Fatalf("PathPatterns() error = %v, want INVENTORY_NOT_USABLE", err)
	}
	if reason := reported.Details()["reason"]; reason != "unreadable" {
		t.Fatalf("PathPatterns() reason = %v, want unreadable", reason)
	}
}

// countedInventoryInUse is recordedInventoryInUse whose inventory in use
// counts rootFiles at the root of its listing, where rootFiles is set, and
// is an imported listing of prefix, where prefix is set.
type countedInventoryInUse struct {
	recordedInventoryInUse
	prefix    string
	rootFiles *int64
}

func (record countedInventoryInUse) GetInventoryHandle(ctx context.Context, id extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	handle, ok, err := record.recordedInventoryInUse.GetInventoryHandle(ctx, id)
	handle.ScopePrefix = record.prefix
	return handle, ok, err
}

func (record countedInventoryInUse) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	inventory, err := record.recordedInventoryInUse.GetInventoryRecord(ctx, id)
	if record.rootFiles != nil {
		inventory.Result = &storage.InventoryResult{FileCount: record.rootFiles}
	}
	return inventory, err
}

// countedPatterns is a pattern source whose listing holds files objects
// under any path, nil where it does not place them, and that notes each
// count and read in reads; a read with no limit stops early where stopped
// is set. read, where set, is how each read of objects ends: its failure,
// a wait for its context, a panic, or a move to another version.
type countedPatterns struct {
	overflowingUsage
	files   *int64
	stopped bool
	reads   *[]string
	read    func(ctx context.Context) error
}

func (source countedPatterns) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	*source.reads = append(*source.reads, "count")
	return source.files, nil
}

func (source countedPatterns) readObjects(ctx context.Context, name string) error {
	*source.reads = append(*source.reads, name)
	if source.read != nil {
		return source.read(ctx)
	}
	return nil
}

func (source countedPatterns) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	return pathshape.Summary{}, source.readObjects(ctx, "read")
}

func (source countedPatterns) LargeBucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string) (pathshape.Summary, bool, error) {
	return pathshape.Summary{}, source.stopped, source.readObjects(ctx, "large")
}

// patternsTest is a Bucket of a record whose patterns source is source.
type patternsTest struct {
	store  *storesqlite.Store
	bucket extid.StorageID
}

func newPatternsTest(t *testing.T) patternsTest {
	t.Helper()
	store := openTestStore(t.Context(), t, filepath.Join(t.TempDir(), "varve.db"))
	adder := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})
	return patternsTest{store: store, bucket: bucket}
}

// patterns asks the summary of path of the test's Bucket over repository
// and source, noting in reads where its reading begins and ends.
func (test patternsTest) layouts(ctx context.Context, repository countedInventoryInUse, source countedPatterns, path string, readLarge bool) (storage.Patterns, error) {
	repository.recordedInventoryInUse = recordedInventoryInUse{test.store}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
	begin := func(ctx context.Context) (context.Context, func(), error) {
		*source.reads = append(*source.reads, "begin")
		return ctx, func() { *source.reads = append(*source.reads, "end") }, nil
	}
	return service.PathPatterns(ctx, test.bucket, path, storage.PatternsRequest{ReadLarge: readLarge, Begin: begin})
}

// TestPathPatternsOfALargePath summarizes a path of a Bucket with no stored
// patterns by its count of objects: at the limit it is read; above it, it is
// refused with PATH_PATTERNS_READ_LIMIT and the reason, having read no
// object; with ReadLarge it is read with no limit, and a read that stopped
// says so, with the count. A count the record holds, 0 among them, reads
// nothing and begins no reading; a count of the key index begins it, once,
// and a count neither knows is read under the summary's own limits. Under a
// listing of one prefix the reason is prefix_listing.
func TestPathPatternsOfALargePath(t *testing.T) {
	test := newPatternsTest(t)
	limit := storage.ScanFileLimit

	for _, tc := range []struct {
		name       string
		repository countedInventoryInUse
		path       string
		files      *int64
		readLarge  bool
		stopped    bool
		reason     string
		reads      []string
	}{
		{name: "at the limit", path: "big/", files: &limit, reads: []string{"begin", "count", "read", "end"}},
		{name: "above the limit", path: "big/", files: new(limit + 1), reason: "not_registered", reads: []string{"begin", "count", "end"}},
		{name: "not counted", path: "big/", reads: []string{"begin", "count", "read", "end"}},
		{name: "the root counted by the record", path: "", repository: countedInventoryInUse{rootFiles: new(limit + 1)}, reason: "not_analyzed", reads: []string{}},
		{name: "an empty root, not placed", path: "", repository: countedInventoryInUse{rootFiles: new(int64(0))}, reads: []string{"begin", "read", "end"}},
		{name: "a listing of one prefix", path: "big/", repository: countedInventoryInUse{prefix: "big/"}, files: new(limit + 1), reason: "prefix_listing", reads: []string{"begin", "count", "end"}},
		{name: "read large", path: "big/", files: new(limit + 1), readLarge: true, reads: []string{"begin", "count", "large", "end"}},
		{name: "read large, stopped", path: "big/", files: new(limit + 1), readLarge: true, stopped: true, reads: []string{"begin", "count", "large", "end"}},
		{name: "read large of the root counted by the record", path: "", repository: countedInventoryInUse{rootFiles: new(limit + 1)}, readLarge: true, stopped: true, reads: []string{"begin", "large", "end"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := []string{}
			answer, err := test.layouts(t.Context(), tc.repository, countedPatterns{files: tc.files, stopped: tc.stopped, reads: &reads}, tc.path, tc.readLarge)
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("reads = %v, want %v", reads, tc.reads)
			}
			if tc.reason == "" {
				if err != nil || answer.Stopped != tc.stopped {
					t.Fatalf("PathPatterns() = stopped %v, %v", answer.Stopped, err)
				}
				return
			}
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit {
				t.Fatalf("PathPatterns() error = %v, want PATH_PATTERNS_READ_LIMIT", err)
			}
			details := refusal.Details()
			if details["reason"] != tc.reason || details["entries_read"] != int64(0) || details["limit_entries"] != limit ||
				details["file_count"] != limit+1 || strings.Contains(refusal.Message(), "storage.") {
				t.Fatalf("PathPatterns() refusal = %v %v", refusal.Message(), details)
			}
		})
	}
}

// TestPathPatternsEndsItsReading ends the reading it began once, whatever
// ends the read of objects: its failure, the end of its context, which it
// answers at once, a panic, and a move to another version, after which
// the summary is decided again, once, with no second beginning; a second
// move is UNAVAILABLE.
func TestPathPatternsEndsItsReading(t *testing.T) {
	test := newPatternsTest(t)
	failure := errors.New("the listing failed")
	moves := 0

	for _, tc := range []struct {
		name  string
		read  func(context.Context) error
		code  apierr.Code
		reads []string
	}{
		{"failure", func(context.Context) error { return failure }, "", []string{"begin", "count", "read", "end"}},
		{"cancel", func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, "", []string{"begin", "count", "read", "end"}},
		{"panic", func(context.Context) error { panic(failure) }, "", []string{"begin", "count", "read", "end"}},
		{"moved once", func(context.Context) error {
			if moves++; moves == 1 {
				return storage.ErrInventoryMoved
			}
			return nil
		}, "", []string{"begin", "count", "read", "count", "read", "end"}},
		{"moved twice", func(context.Context) error { return storage.ErrInventoryMoved }, apierr.CodeUnavailable, []string{"begin", "count", "read", "count", "read", "end"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := []string{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			read := tc.read
			if tc.name == "cancel" {
				// The context ends once the read of objects has begun.
				read = func(ctx context.Context) error {
					cancel()
					return tc.read(ctx)
				}
			}
			var err error
			func() {
				defer func() {
					if recovered := recover(); recovered != nil && recovered != failure {
						t.Errorf("recovered %v", recovered)
					}
				}()
				_, err = test.layouts(ctx, countedInventoryInUse{}, countedPatterns{files: new(int64(3)), reads: &reads, read: read}, "big/", false)
			}()
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("reads = %v, want %v", reads, tc.reads)
			}
			var refusal *apierr.Error
			switch {
			case tc.code != "" && (!errors.As(err, &refusal) || refusal.Code() != tc.code):
				t.Errorf("error = %v, want %s", err, tc.code)
			case tc.name == "failure" && !errors.Is(err, failure):
				t.Errorf("error = %v, want the failure", err)
			case tc.name == "cancel" && !errors.Is(err, context.Canceled):
				t.Errorf("error = %v, want canceled", err)
			}
		})
	}
}

// storedInventoryInUse is countedInventoryInUse whose inventory in use
// has, for every path, the stored patterns summary, complete.
type storedInventoryInUse struct {
	countedInventoryInUse
	summary []byte
}

func (record storedInventoryInUse) StoredPatterns(context.Context, extid.StorageID, string) (storage.StoredPatterns, error) {
	return storage.StoredPatterns{InventoryID: &extid.Payload{1}, Complete: true, Summary: record.summary}, nil
}

// TestPathPatternsReadsASmallPathOverItsEstimate: a stored summary that was
// counted answers with no read, and so does a stored estimate of a path
// of more than storage.ScanFileLimit objects; a smaller path with a stored
// estimate is read, and its estimate answers only where its listing is
// refused, by a read-only server or as unreadable, never for another
// failure.
func TestPathPatternsReadsASmallPathOverItsEstimate(t *testing.T) {
	test := newPatternsTest(t)
	limit := storage.ScanFileLimit
	readOnly := apierr.New(apierr.CodeReadOnly, "This Varve server is read-only and reads no inventory kept in an object store.", nil)
	unreadable := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused", nil)
	failure := errors.New("the listing failed")

	for _, tc := range []struct {
		name     string
		files    int64
		estimate bool
		read     error
		reads    []string
		answered bool
		err      error
	}{
		{name: "counted", files: 3, reads: []string{}, answered: true},
		{name: "estimate above the limit", files: limit + 1, estimate: true, reads: []string{}, answered: true},
		{name: "estimate within the limit", files: limit, estimate: true, reads: []string{"begin", "count", "read", "end"}},
		{name: "estimate, read-only server", files: 3, estimate: true, read: readOnly, reads: []string{"begin", "count", "read", "end"}, answered: true},
		{name: "estimate, unreadable listing", files: 3, estimate: true, read: unreadable, reads: []string{"begin", "count", "read", "end"}, answered: true},
		{name: "estimate, failed read", files: 3, estimate: true, read: failure, reads: []string{"begin", "count", "read", "end"}, err: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stored := pathshape.Summary{Version: "stored", Total: pathshape.Measure{Count: tc.files}}
			if tc.estimate {
				stored.Inference.Estimate = &pathshape.Estimate{Eligible: tc.files}
			}
			encoded, err := storage.EncodeStoredPatterns(stored)
			if err != nil {
				t.Fatal(err)
			}
			reads := []string{}
			source := countedPatterns{files: &tc.files, reads: &reads, read: func(context.Context) error { return tc.read }}
			repository := storedInventoryInUse{countedInventoryInUse: countedInventoryInUse{recordedInventoryInUse: recordedInventoryInUse{test.store}}, summary: encoded}
			service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
			begin := func(ctx context.Context) (context.Context, func(), error) {
				reads = append(reads, "begin")
				return ctx, func() { reads = append(reads, "end") }, nil
			}

			answer, err := service.PathPatterns(t.Context(), test.bucket, "big/", storage.PatternsRequest{Begin: begin})
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("reads = %v, want %v", reads, tc.reads)
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("PathPatterns() error = %v, want %v", err, tc.err)
			}
			if answered := answer.Summary.Version == "stored"; err == nil && answered != tc.answered {
				t.Fatalf("PathPatterns() answered the stored summary %t, want %t", answered, tc.answered)
			}
		})
	}
}

// An analysis of an earlier release stored these summaries, encoded as
// it encoded them; the second is the first with its total raised past
// the objects a summary reads on request. They answer as stored, with
// their own algorithm version and no read, until another analysis
// replaces them.
func TestPathPatternsServesEarlierStoredSummaries(t *testing.T) {
	test := newPatternsTest(t)
	type stored struct{ version, summary string }
	earlier := []stored{
		{"sample-frozen-8", `{"format":1,"algorithm_version":"sample-frozen-8","inference":{"sample_size":6,"method":"sample_frozen_recount","capped":false,"cap_reasons":[]},"total":{"file_count":6,"size_bytes":75,"unsized_files":0},"direct":{"file_count":0,"size_bytes":0,"unsized_files":0},"matched":{"file_count":6,"size_bytes":75,"unsized_files":0},"distinct":2,"abstain":false,"rows":[{"template":"run-{1}/part-1.csv","group":1,"measure":{"file_count":3,"size_bytes":39,"unsized_files":0},"fields":[{"statistics":{"fixed_width":2,"distinct":3,"top":[{"value":"01","paths":1},{"value":"03","paths":1},{"value":"05","paths":1}],"integer_span":5,"range_status":"incomplete","missing_count":2},"position":0,"name":null,"type":"COUNTER","min":"01","max":"05","multiple":true,"complete":true}],"examples":["run-01/part-1.csv","run-03/part-1.csv","run-05/part-1.csv"]},{"template":"run-{1}/part-0.csv","group":2,"measure":{"file_count":3,"size_bytes":36,"unsized_files":0},"fields":[{"statistics":{"fixed_width":2,"distinct":3,"top":[{"value":"00","paths":1},{"value":"02","paths":1},{"value":"04","paths":1}],"integer_span":5,"range_status":"incomplete","missing_count":2},"position":0,"name":null,"type":"COUNTER","min":"00","max":"04","multiple":true,"complete":true}],"examples":["run-00/part-0.csv","run-02/part-0.csv","run-04/part-0.csv"]}],"largest_files":[{"key":"run-05/part-1.csv","size_bytes":15},{"key":"run-04/part-0.csv","size_bytes":14},{"key":"run-03/part-1.csv","size_bytes":13},{"key":"run-02/part-0.csv","size_bytes":12}],"immediate_folders":[{"name":"run-05","nearest":"run-05","measure":{"file_count":1,"size_bytes":15,"unsized_files":0}},{"name":"run-04","nearest":"run-04","measure":{"file_count":1,"size_bytes":14,"unsized_files":0}},{"name":"run-03","nearest":"run-03","measure":{"file_count":1,"size_bytes":13,"unsized_files":0}},{"name":"run-02","nearest":"run-02","measure":{"file_count":1,"size_bytes":12,"unsized_files":0}},{"name":"run-01","nearest":"run-01","measure":{"file_count":1,"size_bytes":11,"unsized_files":0}},{"name":"run-00","nearest":"run-00","measure":{"file_count":1,"size_bytes":10,"unsized_files":0}}]}`},
		{"sample-frozen-8", `{"format":1,"algorithm_version":"sample-frozen-8","inference":{"sample_size":6,"method":"sample_frozen_recount","capped":false,"cap_reasons":[]},"total":{"file_count":1000001,"size_bytes":75,"unsized_files":0},"direct":{"file_count":0,"size_bytes":0,"unsized_files":0},"matched":{"file_count":6,"size_bytes":75,"unsized_files":0},"distinct":2,"abstain":false,"rows":[{"template":"run-{1}/part-1.csv","group":1,"measure":{"file_count":3,"size_bytes":39,"unsized_files":0},"fields":[{"statistics":{"fixed_width":2,"distinct":3,"top":[{"value":"01","paths":1},{"value":"03","paths":1},{"value":"05","paths":1}],"integer_span":5,"range_status":"incomplete","missing_count":2},"position":0,"name":null,"type":"COUNTER","min":"01","max":"05","multiple":true,"complete":true}],"examples":["run-01/part-1.csv","run-03/part-1.csv","run-05/part-1.csv"]},{"template":"run-{1}/part-0.csv","group":2,"measure":{"file_count":3,"size_bytes":36,"unsized_files":0},"fields":[{"statistics":{"fixed_width":2,"distinct":3,"top":[{"value":"00","paths":1},{"value":"02","paths":1},{"value":"04","paths":1}],"integer_span":5,"range_status":"incomplete","missing_count":2},"position":0,"name":null,"type":"COUNTER","min":"00","max":"04","multiple":true,"complete":true}],"examples":["run-00/part-0.csv","run-02/part-0.csv","run-04/part-0.csv"]}],"largest_files":[{"key":"run-05/part-1.csv","size_bytes":15},{"key":"run-04/part-0.csv","size_bytes":14},{"key":"run-03/part-1.csv","size_bytes":13},{"key":"run-02/part-0.csv","size_bytes":12}],"immediate_folders":[{"name":"run-05","nearest":"run-05","measure":{"file_count":1,"size_bytes":15,"unsized_files":0}},{"name":"run-04","nearest":"run-04","measure":{"file_count":1,"size_bytes":14,"unsized_files":0}},{"name":"run-03","nearest":"run-03","measure":{"file_count":1,"size_bytes":13,"unsized_files":0}},{"name":"run-02","nearest":"run-02","measure":{"file_count":1,"size_bytes":12,"unsized_files":0}},{"name":"run-01","nearest":"run-01","measure":{"file_count":1,"size_bytes":11,"unsized_files":0}},{"name":"run-00","nearest":"run-00","measure":{"file_count":1,"size_bytes":10,"unsized_files":0}}]}`},
		{"sample-estimate-1", `{"format":1,"algorithm_version":"sample-estimate-1","inference":{"sample_size":4,"method":"sample_estimate","capped":true,"cap_reasons":["sample_limit"],"estimate":{"eligible_file_count":1000001,"largest_file_count":2,"uniform_sample_size":3,"covered_file_share":1}},"total":{"file_count":1000001,"size_bytes":2999998,"unsized_files":0},"direct":{"file_count":0,"size_bytes":0,"unsized_files":0},"distinct":1,"abstain":false,"rows":[{"template":"log-{1}.txt","group":1,"measure":{"file_count":0,"size_bytes":0,"unsized_files":0},"estimated_file_share":1,"fields":[{"position":0,"name":null,"type":"COUNTER","min":"","max":"","multiple":true,"complete":false}],"examples":["log-0141733.txt","log-0284661.txt","log-0491270.txt"]}],"largest_files":[{"key":"log-0000006.txt","size_bytes":6},{"key":"log-0000013.txt","size_bytes":6},{"key":"log-0000020.txt","size_bytes":6},{"key":"log-0000027.txt","size_bytes":6}]}`},
	}
	// The analysis of sample-frozen-9 stored its summaries in the same
	// encoding.
	earlier = append(earlier, stored{"sample-frozen-9", strings.Replace(earlier[0].summary, `"sample-frozen-8"`, `"sample-frozen-9"`, 1)})
	for _, tc := range earlier {
		reads := []string{}
		source := countedPatterns{reads: &reads}
		repository := storedInventoryInUse{countedInventoryInUse: countedInventoryInUse{recordedInventoryInUse: recordedInventoryInUse{test.store}}, summary: []byte(tc.summary)}
		svc := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
		answer, err := svc.PathPatterns(t.Context(), test.bucket, "big/", storage.PatternsRequest{})
		if err != nil || len(reads) != 0 {
			t.Fatalf("%s: reads %v, error %v", tc.version, reads, err)
		}
		if got := answer.Summary; got.Version != tc.version || len(got.Top) == 0 || got.Top[0].Examples == nil {
			t.Errorf("%s: answered %+v", tc.version, got)
		}
	}
}

// A move to another version found once the reading has run out of its
// time ends the summary with that: a second attempt could only answer
// past the time limit.
func TestPathPatternsMovedPastItsTime(t *testing.T) {
	test := newPatternsTest(t)
	reads := []string{}
	source := countedPatterns{files: new(int64(3)), reads: &reads, read: func(context.Context) error { return storage.ErrInventoryMoved }}
	repository := countedInventoryInUse{recordedInventoryInUse: recordedInventoryInUse{test.store}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
	begin := func(ctx context.Context) (context.Context, func(), error) {
		reads = append(reads, "begin")
		expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
		return expired, func() { cancel(); reads = append(reads, "end") }, nil
	}
	_, err := service.PathPatterns(t.Context(), test.bucket, "big/", storage.PatternsRequest{Begin: begin})
	if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(reads, []string{"begin", "count", "read", "end"}) {
		t.Fatalf("reads %v, error %v", reads, err)
	}
}

// A second move found once the reading has run out of its time ends the
// summary with the time limit, not as a move.
func TestPathPatternsMovedTwicePastItsTime(t *testing.T) {
	test := newPatternsTest(t)
	reads, moves := []string{}, 0
	source := countedPatterns{files: new(int64(3)), reads: &reads, read: func(ctx context.Context) error {
		if moves++; moves == 2 {
			<-ctx.Done()
		}
		return storage.ErrInventoryMoved
	}}
	repository := countedInventoryInUse{recordedInventoryInUse: recordedInventoryInUse{test.store}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
	begin := func(ctx context.Context) (context.Context, func(), error) {
		reads = append(reads, "begin")
		limited, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		return limited, func() { cancel(); reads = append(reads, "end") }, nil
	}
	_, err := service.PathPatterns(t.Context(), test.bucket, "big/", storage.PatternsRequest{Begin: begin})
	if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(reads, []string{"begin", "count", "read", "count", "read", "end"}) {
		t.Fatalf("reads %v, error %v", reads, err)
	}
}

// publishedDuringLookup is a record whose inventory in use moves to
// another version, which has the root's patterns stored, while the
// summary looks up the stored patterns of the first. Each version counts
// more objects than a summary reads on request.
type publishedDuringLookup struct {
	recordedInventoryInUse
	summary   []byte
	published *bool
}

func (record publishedDuringLookup) version() (extid.Payload, string) {
	if *record.published {
		return extid.Payload{2}, "b"
	}
	return extid.Payload{1}, "a"
}

func (record publishedDuringLookup) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	id, manifest := record.version()
	return storage.InventoryHandleRecord{InventoryID: &id, ManifestSHA256: manifest}, true, nil
}

func (record publishedDuringLookup) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	manifest := map[byte]string{1: "a", 2: "b"}[id[0]]
	files := storage.ScanFileLimit + 1
	return storage.InventoryRecord{ID: id, Result: &storage.InventoryResult{FileCount: &files, ManifestSHA256: manifest}}, nil
}

func (record publishedDuringLookup) StoredPatterns(context.Context, extid.StorageID, string) (storage.StoredPatterns, error) {
	*record.published = true
	return storage.StoredPatterns{InventoryID: &extid.Payload{2}, ManifestSHA256: "b", Complete: true, Summary: record.summary}, nil
}

// A move to another version between reading the inventory in use and
// looking up its stored patterns is decided again at the new version,
// whose stored answer stands, rather than refused by the old count.
func TestPathPatternsMovedBeforeTheStoredLookup(t *testing.T) {
	test := newPatternsTest(t)
	stored, err := storage.EncodeStoredPatterns(pathshape.Summary{Version: "stored", Total: pathshape.Measure{Count: storage.ScanFileLimit + 1}})
	if err != nil {
		t.Fatal(err)
	}
	reads := []string{}
	repository := publishedDuringLookup{recordedInventoryInUse{test.store}, stored, new(false)}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: countedPatterns{reads: &reads}}, nil, nil)
	answer, err := service.PathPatterns(t.Context(), test.bucket, "", storage.PatternsRequest{})
	if err != nil || !answer.Stored || answer.Summary.Version != "stored" || len(reads) != 0 {
		t.Fatalf("answer %+v, reads %v, error %v", answer.Summary, reads, err)
	}
}

// replacedByUnanalyzed is publishedDuringLookup whose new version holds a
// few objects and has no stored patterns: the lookup gives the version in
// use and no summary.
type replacedByUnanalyzed struct{ publishedDuringLookup }

func (record replacedByUnanalyzed) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	inventory, err := record.publishedDuringLookup.GetInventoryRecord(ctx, id)
	if id[0] == 2 {
		inventory.Result.FileCount = new(int64(3))
	}
	return inventory, err
}

func (record replacedByUnanalyzed) StoredPatterns(context.Context, extid.StorageID, string) (storage.StoredPatterns, error) {
	*record.published = true
	id, manifest := record.version()
	return storage.StoredPatterns{InventoryID: &id, ManifestSHA256: manifest, Complete: true}, nil
}

// An analyzed inventory too large to read on request, replaced by one
// with no stored patterns while the summary looks them up, is decided
// again at the new version, which is read.
func TestPathPatternsReplacedByAnUnanalyzedVersion(t *testing.T) {
	test := newPatternsTest(t)
	reads := []string{}
	repository := replacedByUnanalyzed{publishedDuringLookup{recordedInventoryInUse{test.store}, nil, new(false)}}
	service := teststorage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: countedPatterns{reads: &reads}}, nil, nil)
	answer, err := service.PathPatterns(t.Context(), test.bucket, "", storage.PatternsRequest{})
	if err != nil || answer.Stored || !slices.Equal(reads, []string{"read"}) {
		t.Fatalf("reads %v, error %v", reads, err)
	}
}
