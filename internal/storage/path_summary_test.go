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

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/pathsummary"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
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

// failingLayouts is a usage report source whose Bucket layouts fail with err.
type failingLayouts struct {
	overflowingUsage
	err error
}

func (source failingLayouts) BucketLayouts(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathsummary.Summary, error) {
	return pathsummary.Summary{}, source.err
}

// BucketFiles counts no object, so that the layouts are read.
func (failingLayouts) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	return new(int64(0)), nil
}

// TestPathLayoutsKeepsTheIdentityOfASourceFailure: only a listing that
// cannot be read is INVENTORY_NOT_USABLE; another failure of the layout
// source reaches the caller as it was.
func TestPathLayoutsKeepsTheIdentityOfASourceFailure(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := storage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	failure := apierr.New(apierr.CodeNotImplemented, "the inventory does not record the lengths needed for this usage report", nil)
	service := storage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingLayouts{err: failure}}, nil, nil)

	_, err := service.PathLayouts(ctx, bucket, "", storage.LayoutsRequest{})
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeNotImplemented || reported.HTTPStatus() != http.StatusNotImplemented {
		t.Fatalf("PathLayouts() error = %v, want NOT_IMPLEMENTED", err)
	}
}

// TestPathLayoutsAnswersARefusedListingAsUnreadable: a listing the layout
// source refuses, such as one whose manifest changed since it was attached,
// is INVENTORY_NOT_USABLE with the reason unreadable, as getLayouts
// requires.
func TestPathLayoutsAnswersARefusedListingAsUnreadable(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := storage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	refusal := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused: not the attached dataset; re-attach a Swath dataset", nil)
	service := storage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingLayouts{err: refusal}}, nil, nil)

	_, err := service.PathLayouts(ctx, bucket, "", storage.LayoutsRequest{})
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeInventoryNotUsable || reported.HTTPStatus() != http.StatusConflict {
		t.Fatalf("PathLayouts() error = %v, want INVENTORY_NOT_USABLE", err)
	}
	if reason := reported.Details()["reason"]; reason != "unreadable" {
		t.Fatalf("PathLayouts() reason = %v, want unreadable", reason)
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

// countedLayouts is a layout source whose listing holds files objects
// under any path, nil where it does not place them, and that notes each
// count and read in reads; a read with no limit stops early where stopped
// is set. read, where set, is how each read of objects ends: its failure,
// a wait for its context, a panic, or a move to another version.
type countedLayouts struct {
	overflowingUsage
	files   *int64
	stopped bool
	reads   *[]string
	read    func(ctx context.Context) error
}

func (source countedLayouts) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	*source.reads = append(*source.reads, "count")
	return source.files, nil
}

func (source countedLayouts) readObjects(ctx context.Context, name string) error {
	*source.reads = append(*source.reads, name)
	if source.read != nil {
		return source.read(ctx)
	}
	return nil
}

func (source countedLayouts) BucketLayouts(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathsummary.Summary, error) {
	return pathsummary.Summary{}, source.readObjects(ctx, "read")
}

func (source countedLayouts) LargeBucketLayouts(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string) (pathsummary.Summary, bool, error) {
	return pathsummary.Summary{}, source.stopped, source.readObjects(ctx, "large")
}

// layoutsTest is a Bucket of a record whose layouts source is source.
type layoutsTest struct {
	store  *storesqlite.Store
	bucket extid.StorageID
}

func newLayoutsTest(t *testing.T) layoutsTest {
	t.Helper()
	store := openTestStore(t.Context(), t, filepath.Join(t.TempDir(), "varve.db"))
	adder := storage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})
	return layoutsTest{store: store, bucket: bucket}
}

// layouts asks the summary of path of the test's Bucket over repository
// and source, noting in reads where its reading begins and ends.
func (test layoutsTest) layouts(ctx context.Context, repository countedInventoryInUse, source countedLayouts, path string, readLarge bool) (storage.Layouts, error) {
	repository.recordedInventoryInUse = recordedInventoryInUse{test.store}
	service := storage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
	begin := func(ctx context.Context) (context.Context, func(), error) {
		*source.reads = append(*source.reads, "begin")
		return ctx, func() { *source.reads = append(*source.reads, "end") }, nil
	}
	return service.PathLayouts(ctx, test.bucket, path, storage.LayoutsRequest{ReadLarge: readLarge, Begin: begin})
}

// TestPathLayoutsOfALargePath summarizes a path of a Bucket with no stored
// layouts by its count of objects: at the limit it is read; above it, it is
// refused with LAYOUTS_ROW_LIMIT and the reason, having read no
// object; with ReadLarge it is read with no limit, and a read that stopped
// says so, with the count. A count the record holds, 0 among them, reads
// nothing and begins no reading; a count of the key index begins it, once,
// and a count neither knows is read under the summary's own limits. Under a
// listing of one prefix the reason is prefix_listing.
func TestPathLayoutsOfALargePath(t *testing.T) {
	test := newLayoutsTest(t)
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
		{name: "the root counted by the record", path: "", repository: countedInventoryInUse{rootFiles: new(limit + 1)}, reason: "figures_not_counted", reads: []string{}},
		{name: "an empty root, not placed", path: "", repository: countedInventoryInUse{rootFiles: new(int64(0))}, reads: []string{"begin", "read", "end"}},
		{name: "a listing of one prefix", path: "big/", repository: countedInventoryInUse{prefix: "big/"}, files: new(limit + 1), reason: "prefix_listing", reads: []string{"begin", "count", "end"}},
		{name: "read large", path: "big/", files: new(limit + 1), readLarge: true, reads: []string{"begin", "count", "large", "end"}},
		{name: "read large, stopped", path: "big/", files: new(limit + 1), readLarge: true, stopped: true, reads: []string{"begin", "count", "large", "end"}},
		{name: "read large of the root counted by the record", path: "", repository: countedInventoryInUse{rootFiles: new(limit + 1)}, readLarge: true, stopped: true, reads: []string{"begin", "large", "end"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := []string{}
			answer, err := test.layouts(t.Context(), tc.repository, countedLayouts{files: tc.files, stopped: tc.stopped, reads: &reads}, tc.path, tc.readLarge)
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("reads = %v, want %v", reads, tc.reads)
			}
			if tc.reason == "" {
				if err != nil || answer.Stopped != tc.stopped {
					t.Fatalf("PathLayouts() = stopped %v, %v", answer.Stopped, err)
				}
				return
			}
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeLayoutsRowLimit {
				t.Fatalf("PathLayouts() error = %v, want LAYOUTS_ROW_LIMIT", err)
			}
			details := refusal.Details()
			if details["reason"] != tc.reason || details["entries_read"] != int64(0) || details["limit_rows"] != limit ||
				details["file_count"] != limit+1 || strings.Contains(refusal.Message(), "storage.") {
				t.Fatalf("PathLayouts() refusal = %v %v", refusal.Message(), details)
			}
		})
	}
}

// TestPathLayoutsEndsItsReading ends the reading it began once, whatever
// ends the read of objects: its failure, the end of its context, which it
// answers at once, a panic, and a move to another version, after which
// the summary is decided again, once, with no second beginning; a second
// move is UNAVAILABLE.
func TestPathLayoutsEndsItsReading(t *testing.T) {
	test := newLayoutsTest(t)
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
				_, err = test.layouts(ctx, countedInventoryInUse{}, countedLayouts{files: new(int64(3)), reads: &reads, read: read}, "big/", false)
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
// has, for every path, the stored layouts summary, complete.
type storedInventoryInUse struct {
	countedInventoryInUse
	summary []byte
}

func (record storedInventoryInUse) StoredLayouts(context.Context, extid.StorageID, string) (storage.StoredLayouts, error) {
	return storage.StoredLayouts{InventoryID: &extid.Payload{1}, Complete: true, Summary: record.summary}, nil
}

// TestPathLayoutsReadsASmallPathOverItsEstimate: a stored summary that was
// counted answers with no read, and so does a stored estimate of a path
// of more than storage.ScanFileLimit objects; a smaller path with a stored
// estimate is read, and its estimate answers only where its listing is
// refused, by a read-only server or as unreadable, never for another
// failure.
func TestPathLayoutsReadsASmallPathOverItsEstimate(t *testing.T) {
	test := newLayoutsTest(t)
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
			stored := pathsummary.Summary{Version: "stored", Total: pathsummary.Measure{Count: tc.files}}
			if tc.estimate {
				stored.Inference.Estimate = &pathsummary.Estimate{Eligible: tc.files}
			}
			encoded, err := pathsummary.EncodeStored(stored)
			if err != nil {
				t.Fatal(err)
			}
			reads := []string{}
			source := countedLayouts{files: &tc.files, reads: &reads, read: func(context.Context) error { return tc.read }}
			repository := storedInventoryInUse{countedInventoryInUse: countedInventoryInUse{recordedInventoryInUse: recordedInventoryInUse{test.store}}, summary: encoded}
			service := storage.New(repository, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: source}, nil, nil)
			begin := func(ctx context.Context) (context.Context, func(), error) {
				reads = append(reads, "begin")
				return ctx, func() { reads = append(reads, "end") }, nil
			}

			answer, err := service.PathLayouts(t.Context(), test.bucket, "big/", storage.LayoutsRequest{Begin: begin})
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("reads = %v, want %v", reads, tc.reads)
			}
			if !errors.Is(err, tc.err) {
				t.Fatalf("PathLayouts() error = %v, want %v", err, tc.err)
			}
			if answered := answer.Summary.Version == "stored"; err == nil && answered != tc.answered {
				t.Fatalf("PathLayouts() answered the stored summary %t, want %t", answered, tc.answered)
			}
		})
	}
}
