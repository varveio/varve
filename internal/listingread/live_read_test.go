// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testwalk"
	"github.com/varveio/varve/internal/usage"
)

func TestTemporaryInventoryCleanup(t *testing.T) {
	temp := t.TempDir()
	// os.TempDir reads TMPDIR on Unix, and TMP, then TEMP, on Windows.
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	rootDir := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(rootDir, name), []byte("sample"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	root, err := localfs.OpenDirectory(t.Context(), rootDir)
	if errors.Is(err, listing.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, tc := range []struct {
		name  string
		limit int64
		code  apierr.Code
	}{
		{name: "success", limit: 2},
		{name: "entry limit", limit: 1, code: apierr.CodePathPatternsReadLimit},
		{name: "interrupt", limit: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			source := &liveReads{limits: &settings{summaryRows: tc.limit}}
			held, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			defer close(release)
			ctx = storage.WithLiveProgress(ctx, func(update storage.LiveProgress) {
				if update.Phase == "finding patterns" {
					close(held)
					<-release
				}
			})
			go func() {
				summary, _, err := source.temporaryPatterns(ctx, extid.StorageID{Type: extid.Filesystem}, root, rootDir, 0)
				if tc.name == "entry limit" {
					var failure *apierr.Error
					if errors.As(err, &failure) && failure.Details()["file_count"] != int64(1) {
						t.Errorf("row-limit file_count = %v, want 1", failure.Details()["file_count"])
					}
				}
				if tc.name == "success" && summary.Total.Count != 2 {
					t.Errorf("file count = %d, want 2", summary.Total.Count)
				}
				finished <- err
			}()
			select {
			case <-held:
			case err := <-finished:
				t.Fatalf("summary never reached the hold: %v", err)
			case <-time.After(10 * time.Second):
				t.Fatal("summary never reached the hold")
			}
			dirs, err := filepath.Glob(filepath.Join(temp, "varve-summary-*", "listing.jsonl"))
			if err != nil || len(dirs) != 1 {
				t.Errorf("temporary inventory while held = %v, error = %v, want one", dirs, err)
			}

			if tc.name == "interrupt" {
				cancel()
			}
			release <- struct{}{}
			select {
			case err := <-finished:
				switch {
				case tc.name == "interrupt":
					if !errors.Is(err, context.Canceled) {
						t.Errorf("interrupted read = %v, want cancellation", err)
					}
				case tc.code != "":
					var failure *apierr.Error
					if !errors.As(err, &failure) || failure.Code() != tc.code {
						t.Errorf("summary error = %v, want %s", err, tc.code)
					}
				case err != nil:
					t.Errorf("summary failed: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("held summary did not finish")
			}

			dirs, err = filepath.Glob(filepath.Join(temp, "varve-summary-*"))
			if err != nil || len(dirs) != 0 {
				t.Errorf("temporary inventory after exit = %v, error = %v, want none", dirs, err)
			}
		})
	}
}

// walkedLister is a lister whose one question is a walk of its listing.
type walkedLister struct {
	swathsource.Lister
	walk testwalk.Listing
}

func (lister walkedLister) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return lister.walk.Walk(ctx, request, emit)
}

func (walkedLister) Close() error { return nil }

// heldLister is a lister whose walk hands on its whole listing, even
// when the walk's budget has already ended, and then holds until the
// budget ends. A real walk can deliver a batch as its budget ends.
type heldLister struct {
	swathsource.Lister
	walk testwalk.Listing
}

func (lister heldLister) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	summary, err := lister.walk.Walk(context.WithoutCancel(ctx), request, emit)
	if err != nil {
		return summary, err
	}
	<-ctx.Done()
	return summary, ctx.Err()
}

// TestLiveUsageBudgetKeepsDeliveredRows holds a walk after a known row
// until its own budget ends. The parent is still live to fold that row.
func TestLiveUsageBudgetKeepsDeliveredRows(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var facts explore.LiveRead
	sample := listing.Entry{
		Key: []byte("sample"), Kind: listing.KindFile,
		Size: new(int64(3)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1)),
	}
	lister := heldLister{walk: testwalk.Listing{Entries: []listing.Entry{sample}}}
	walk := &liveUsageWalk{Lister: lister, budget: time.Millisecond, facts: &facts}
	run := usage.Run{Objects: usage.WalkedLiveFilesystem(walk, new(uint64(1)))}
	result, err := usage.Compute(ctx, run, usage.Request{Components: true, FilesystemMeasures: true})
	if err != nil || !facts.Stopped || result.Scoped.Objects != 1 || result.Scoped.Bytes != 3 || result.Scoped.Allocation.Bytes != 4096 {
		t.Fatalf("after budget: result = %+v, stopped = %v, err = %v; want one delivered file", result.Scoped, facts.Stopped, err)
	}
}

// TestLiveUsageRecordsUnreadFolders keeps the issue of each folder a live
// walk could not read that a row of the answer names (issue #14): a child
// at the depth asked for, and not a nested mount, a deeper folder, one
// outside the scope or a file it could not stat, which it still counts.
func TestLiveUsageRecordsUnreadFolders(t *testing.T) {
	lister := walkedLister{walk: testwalk.Listing{
		Entries: []listing.Entry{
			{Key: []byte("data/locked/"), Kind: listing.KindDir, Device: new(uint64(1))},
			{Key: []byte("data/open/"), Kind: listing.KindDir, Device: new(uint64(1))},
			{Key: []byte("data/open/deep/"), Kind: listing.KindDir, Device: new(uint64(1))},
			{Key: []byte("data/mount/"), Kind: listing.KindDir, Device: new(uint64(2))},
		},
		Unread: []listing.Unread{
			{Key: []byte("data/locked/"), Reason: listing.ErrAuth},
			{Key: []byte("data/unstattable"), Reason: listing.ErrAuth},
			{Key: []byte("data/open/deep/"), Reason: listing.ErrUnavailable},
			{Key: []byte("data/mount/"), Reason: listing.ErrOtherDevice},
			{Key: []byte("other/locked/"), Reason: listing.ErrAuth},
		},
	}}
	for _, tc := range []struct {
		depth int
		want  map[string]storage.EntryIssue
	}{
		{depth: 0},
		{depth: 1, want: map[string]storage.EntryIssue{"data/locked": storage.EntryIssuePermissionDenied}},
		{depth: 2, want: map[string]storage.EntryIssue{"data/locked": storage.EntryIssuePermissionDenied, "data/open/deep": storage.EntryIssueIOError}},
	} {
		var facts explore.LiveRead
		walk := &liveUsageWalk{Lister: lister, facts: &facts, scope: "data", depth: tc.depth}
		run := usage.Run{Objects: usage.WalkedLiveFilesystem(walk, new(uint64(1)))}
		if _, err := usage.Compute(t.Context(), run, usage.Request{Scope: "data/", ChildDepth: tc.depth, FilesystemMeasures: true}); err != nil {
			t.Fatal(err)
		}
		if facts.Unread != 4 || !maps.Equal(facts.UnreadPlaces, tc.want) {
			t.Errorf("depth %d: unread = %d, places = %v; want 4 and %v", tc.depth, facts.Unread, facts.UnreadPlaces, tc.want)
		}
	}
}

// TestLiveWalksCountEveryBatch counts a live Filesystem walk and a live
// Bucket walk that hand their listings over in many batches, from several
// goroutines where the request permits it (testwalk): what each counts as
// it goes adds up to the whole listing. Run with -race.
func TestLiveWalksCountEveryBatch(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))
	var files, objects []listing.Entry
	var places []listing.Unread
	for i := range 40 {
		key, size := fmt.Appendf(nil, "d%d/f%d", i%4, i), int64(i+1)
		objects = append(objects, listing.Entry{Key: key, Kind: listing.KindObject, Size: &size})
		files = append(files, listing.Entry{
			Key: key, Kind: listing.KindFile, Size: &size, AllocatedBytes: new(int64(4096)),
			Device: new(uint64(1)), Inode: new(uint64(i + 1)), Links: new(uint32(1)),
		})
	}
	for i := range 4 {
		places = append(places, listing.Unread{Key: fmt.Appendf(nil, "locked%d/", i), Reason: listing.ErrAuth})
	}

	var mu sync.Mutex
	var reported storage.LiveProgress
	ctx := storage.WithLiveProgress(t.Context(), func(progress storage.LiveProgress) {
		mu.Lock()
		defer mu.Unlock()
		reported.Entries, reported.Bytes = max(reported.Entries, progress.Entries), max(reported.Bytes, progress.Bytes)
	})
	whole := storage.LiveProgress{Entries: 40, Bytes: 820}

	var facts explore.LiveRead
	filesystem := &liveUsageWalk{Lister: walkedLister{walk: testwalk.Listing{Entries: files, Unread: places}}, facts: &facts, depth: 1}
	result, err := usage.Compute(ctx, usage.Run{Objects: usage.WalkedLiveFilesystem(filesystem, new(uint64(1)))}, usage.Request{ChildDepth: 1, FilesystemMeasures: true})
	if err != nil || result.Scoped.Objects != 40 || facts.Unread != 4 || len(facts.UnreadPlaces) != 4 || reported != whole {
		t.Errorf("filesystem: %d files, %d places %v, progress %+v, err %v; want 40 files, 4 places, %+v", result.Scoped.Objects, facts.Unread, facts.UnreadPlaces, reported, err, whole)
	}

	reported = storage.LiveProgress{}
	bucket := &liveBucketWalk{Lister: walkedLister{walk: testwalk.Listing{Entries: objects}}, counts: storage.LiveProgress{Phase: "listing"}}
	result, err = usage.Compute(ctx, usage.Run{Objects: usage.Walked(bucket)}, usage.Request{})
	if err != nil || result.Scoped.Objects != 40 || bucket.counts.Entries != 40 || bucket.counts.Bytes != 820 || reported != whole {
		t.Fatalf("bucket: %d objects, counts %+v, progress %+v, err %v; want 40 objects, %+v", result.Scoped.Objects, bucket.counts, reported, err, whole)
	}
}

// requestedWalk is a lister that keeps each walk's request and hands on
// one file.
type requestedWalk struct {
	swathsource.Lister
	requests *[]listing.WalkRequest
}

func (walk requestedWalk) Walk(_ context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	*walk.requests = append(*walk.requests, request)
	return listing.WalkSummary{Entries: 1}, emit(listing.WalkBatch{Entries: []listing.Entry{{
		Key: []byte("sample"), Kind: listing.KindFile,
		Size: new(int64(3)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1)),
	}}})
}

// TestLiveWalksEmitOneBatchAtATime: a usage report asks its walker for
// concurrent emits, and the live walks, which count each batch without a
// lock, ask their lister for one batch at a time.
func TestLiveWalksEmitOneBatchAtATime(t *testing.T) {
	var requests []listing.WalkRequest
	lister := requestedWalk{requests: &requests}
	var facts explore.LiveRead
	filesystem := usage.WalkedLiveFilesystem(&liveUsageWalk{Lister: lister, facts: &facts, depth: 1}, new(uint64(1)))
	bucket := usage.Walked(&liveBucketWalk{Lister: lister, counts: storage.LiveProgress{Phase: "listing"}})

	for name, objects := range map[string]usage.Scanner{"filesystem": filesystem, "bucket": bucket} {
		requests = nil
		if _, err := usage.Compute(t.Context(), usage.Run{Objects: objects}, usage.Request{FilesystemMeasures: name == "filesystem"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(requests) == 0 {
			t.Fatalf("%s: the report did not walk", name)
		}
		for _, request := range requests {
			if request.ConcurrentEmit {
				t.Errorf("%s: live walk asked its lister for concurrent emits", name)
			}
		}
	}
}

// lookedUpLister is a lister whose one question is a lookup, which it
// answers with found, after it calls cancel when it has one.
type lookedUpLister struct {
	swathsource.Lister
	found  listing.LookupResult
	cancel context.CancelFunc
}

func (lister lookedUpLister) Lookup(context.Context, []byte) (listing.LookupResult, error) {
	if lister.cancel != nil {
		lister.cancel()
	}
	return lister.found, nil
}

// TestLiveTargetStopsAtANestedMountAndOnCancellation looks up the folder a
// live read of a Filesystem starts from: one on the root's device is a
// folder to read; one on another device is a nested mount, which the read
// does not walk (TestLiveUsageDoesNotWalkANestedMount); and a lookup
// canceled while it reads is the cancellation, whatever the listing
// answers, not a path that is not a folder.
func TestLiveTargetStopsAtANestedMountAndOnCancellation(t *testing.T) {
	folder := func(device uint64) listing.LookupResult {
		return listing.LookupResult{State: listing.LookupPresent, Entry: &listing.Entry{Key: []byte("data/"), Kind: listing.KindDir, Device: &device}}
	}
	gone := listing.LookupResult{State: listing.LookupUnknown, Reason: listing.ErrNotFound}
	for _, test := range []struct {
		name     string
		found    listing.LookupResult
		canceled bool
		issue    storage.EntryIssue
		err      error
	}{
		{name: "on the root's device", found: folder(1)},
		{name: "on another device", found: folder(2), issue: storage.EntryIssueNestedMount},
		{name: "canceled", found: gone, canceled: true, err: context.Canceled},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		lister := lookedUpLister{found: test.found}
		if test.canceled {
			lister.cancel = cancel
		}
		facts, err := liveTarget(ctx, lister, new(uint64(1)), "data")
		cancel()
		if !errors.Is(err, test.err) {
			t.Errorf("%s: error %v, want %v", test.name, err, test.err)
			continue
		}
		if err != nil {
			continue
		}
		var kind explore.EntryKind
		var issue storage.EntryIssue
		if facts.Kind != nil {
			kind = *facts.Kind
		}
		if facts.Issue != nil {
			issue = *facts.Issue
		}
		if kind != explore.EntryKindDirectory || issue != test.issue {
			t.Errorf("%s: kind %q, issue %q; want a folder with issue %q", test.name, kind, issue, test.issue)
		}
	}
}

// TestLiveTargetThatIsAFile opens a file, and a path below it, as the folder
// of a live read: each is refused as not a folder, on every system.
func TestLiveTargetThatIsAFile(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := localfs.OpenDirectory(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	for _, path := range []string{"a.txt", "a.txt/sub"} {
		_, err := openLiveFolder(t.Context(), root, nil, path)
		failure, ok := errors.AsType[*apierr.Error](liveReadError(t.Context(), err))
		if !ok || failure.Code() != apierr.CodeInvalidPath || failure.Details()["reason"] != storage.ReasonNotAFolder {
			t.Errorf("%s: %v from %v, want %s with the reason %s", path, failure, err, apierr.CodeInvalidPath, storage.ReasonNotAFolder)
		}
	}
}

// TestLiveBucketPatternsStopsAtTheRowLimit summarizes, live, a prefix of
// three objects with the row limit at three, which it reads in full, and
// at two, which stops at the third with PATH_PATTERNS_READ_LIMIT.
func TestLiveBucketPatternsStopsAtTheRowLimit(t *testing.T) {
	var objects []listing.Entry
	for _, key := range []string{"logs/a", "logs/b", "logs/c"} {
		objects = append(objects, listing.Entry{Key: []byte(key), Kind: listing.KindObject, Size: new(int64(5))})
	}
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	source := &liveReads{openLive: func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return walkedLister{walk: testwalk.Listing{Entries: objects}}, nil
	}}

	source.limits = &settings{summaryRows: 3}
	if summary, _, err := source.LiveBucketPatterns(t.Context(), bucket, testBucketStorageID(), "logs/", 0); err != nil || summary.Total.Count != 3 {
		t.Fatalf("summary at the limit = %d files, %v; want 3", summary.Total.Count, err)
	}
	source.limits = &settings{summaryRows: 2}
	_, _, err := source.LiveBucketPatterns(t.Context(), bucket, testBucketStorageID(), "logs/", 0)
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit ||
		refusal.Details()["entries_read"] != int64(3) || refusal.Details()["limit_entries"] != int64(2) {
		t.Fatalf("summary past the limit = %v, want PATH_PATTERNS_READ_LIMIT with entries_read 3 and limit_entries 2", err)
	}
}

// TestLiveBucketUsageOfAMissingBucket reads the usage of a Bucket its
// provider says does not exist, as a prefix, which it lists, and as an
// exact key, which it looks up: each is STORAGE_UNREACHABLE with the reason
// not_found, not a Bucket with nothing in it.
func TestLiveBucketUsageOfAMissingBucket(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "<Error><Code>NoSuchBucket</Code></Error>")
	}))
	defer provider.Close()
	bucket := testBucketRecord().WithOption(storage.OptionEndpointURL, provider.URL)
	source := &liveReads{openLive: func(ctx context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: true})
	}}

	want := map[string]any{"storage_id": testBucketStorageID().String(), "reason": "not_found"}
	for _, path := range []string{"", "logs"} {
		result, _, err := source.LiveBucketUsage(t.Context(), bucket, testBucketStorageID(), path, usage.Request{Scope: path}, 0)
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeStorageUnreachable || !maps.Equal(refusal.Details(), want) {
			t.Errorf("usage of %q = %d objects, %v; want STORAGE_UNREACHABLE with details %v", path, result.Scoped.Objects, err, want)
		}
	}
}
