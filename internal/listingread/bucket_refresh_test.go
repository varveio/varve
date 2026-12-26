// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

func TestBucketObserverWalkDerivesCapturedPathsInOrder(t *testing.T) {
	lister := &walkLister{batches: []listing.WalkBatch{
		{Entries: []listing.Entry{object("a", 1), object("a/", 2)}},
		{Entries: []listing.Entry{object("a/file", 3), object("a/nested/file", 4), object("ab/file", 5)}},
	}}
	paths := []string{"", "a/", "a/nested/", "a/file", "missing/"}

	results := observeBucket(t, lister, paths, observation.Limits{})

	if lister.walkPrefix != "" || lister.lookups != 0 {
		t.Fatalf("lister calls = walk %q, lookups %d", lister.walkPrefix, lister.lookups)
	}
	assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageFull, 5, 15)
	assertBucketResult(t, results[1], observation.KindObjectAndPrefix, observation.CoverageFull, 3, 9)
	assertBucketResult(t, results[2], observation.KindPrefix, observation.CoverageFull, 1, 4)
	assertBucketResult(t, results[3], observation.KindObject, observation.CoverageFull, 1, 3)
	assertBucketResult(t, results[4], observation.KindAbsent, observation.CoverageFull, 0, 0)
	for _, result := range results {
		if !result.Result.StartedAt.Equal(results[0].Result.StartedAt) || !result.Result.ObservedAt.Equal(results[0].Result.ObservedAt) {
			t.Fatalf("result %q did not share the walk's window", result.Path)
		}
	}
}

func TestBucketObserverMarkerShapes(t *testing.T) {
	modifiedAt := time.Date(2026, 8, 16, 12, 0, 0, 0, time.UTC)
	marker := object("a/b/", 1)
	marker.LastModified = &modifiedAt
	tests := []struct {
		name    string
		entries []listing.Entry
		kind    observation.Kind
	}{
		{name: "marker only", entries: []listing.Entry{marker}, kind: observation.KindObject},
		{name: "both", entries: []listing.Entry{marker, object("a/b/x", 2)}, kind: observation.KindObjectAndPrefix},
		{name: "descendants only", entries: []listing.Entry{object("a/b/x", 2)}, kind: observation.KindPrefix},
		{name: "nothing", kind: observation.KindAbsent},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lister := &walkLister{batches: []listing.WalkBatch{{Entries: test.entries}}}

			result := observeBucket(t, lister, []string{"a/b/"}, observation.Limits{})[0].Result

			if lister.walkPrefix != "a/b/" || result.Kind != test.kind {
				t.Fatalf("walk %q, result = %#v", lister.walkPrefix, result)
			}
			if result.Exact != nil && (result.Exact.Bytes != 1 || result.Exact.ModifiedAt == nil || !result.Exact.ModifiedAt.Equal(modifiedAt)) {
				t.Fatalf("exact = %#v", result.Exact)
			}
		})
	}
}

func TestBucketObserverExactKeyIsOneLookup(t *testing.T) {
	present := object("object", 7)
	lister := &walkLister{lookup: listing.LookupResult{State: listing.LookupPresent, Entry: &present}}

	results := observeBucket(t, lister, []string{"object"}, observation.Limits{})

	assertBucketResult(t, results[0], observation.KindObject, observation.CoverageFull, 1, 7)
	if lister.walks != 0 || lister.lookups != 1 || lister.lookupKey != "object" {
		t.Fatalf("calls = walks %d, lookups %d for %q", lister.walks, lister.lookups, lister.lookupKey)
	}

	lister.lookup = listing.LookupResult{State: listing.LookupAbsent}
	assertBucketResult(t, observeBucket(t, lister, []string{"object"}, observation.Limits{})[0], observation.KindAbsent, observation.CoverageFull, 0, 0)

	lister.lookup = listing.LookupResult{State: listing.LookupUnknown, Reason: errors.New("credential=secret")}
	results, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: lister, version: "test"}, observation.Target{Path: "object"}, []string{"object"}, observation.Limits{})
	if results != nil || err.Error() != "bucket provider request failed" {
		t.Fatalf("unknown key = (%#v, %v)", results, err)
	}
	assertBucketRefreshCode(t, err, apierr.CodeUnavailable)
}

// TestBucketObserverEntryBudgetLeavesLowerBounds stops the walk on its
// second key below the addressed prefix: every path the walk took anything
// at is truncated with what it took, and a path it took nothing at keeps
// its prior observation. A Bucket's walk enters no folder, so none is
// counted over budget.
func TestBucketObserverEntryBudgetLeavesLowerBounds(t *testing.T) {
	lister := &walkLister{batches: []listing.WalkBatch{
		{Entries: []listing.Entry{object("scope/", 1), object("scope/direct", 2), object("scope/unreached/value", 4)}},
	}}

	results := observeBucket(t, lister, []string{"scope/", "scope/unreached/"}, observation.Limits{MaxEntries: 1})

	assertBucketResult(t, results[0], observation.KindObjectAndPrefix, observation.CoverageTruncated, 2, 3)
	if results[0].Result.Exclusions.Budget != 0 {
		t.Fatalf("budget exclusion = %d", results[0].Result.Exclusions.Budget)
	}
	if results[1].Meaningful {
		t.Fatal("a path the walk took nothing at was meaningful")
	}
}

// TestBucketObserverEntryBudgetDoesNotCountTheAddressedObject reads a
// prefix holding the object at exactly it and one key below it under a
// limit of one entry: the limit counts only the key below, so the read
// ends whole.
func TestBucketObserverEntryBudgetDoesNotCountTheAddressedObject(t *testing.T) {
	lister := &walkLister{batches: []listing.WalkBatch{
		{Entries: []listing.Entry{object("scope/", 1), object("scope/a", 2)}},
	}}

	results := observeBucket(t, lister, []string{"scope/"}, observation.Limits{MaxEntries: 1})

	assertBucketResult(t, results[0], observation.KindObjectAndPrefix, observation.CoverageFull, 2, 3)
}

func TestBucketObserverDurationBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := observation.Limits{MaxDuration: time.Millisecond}
		waiting := &walkLister{wait: true}
		_, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: waiting, version: "test"}, observation.Target{Path: "scope/"}, []string{"scope/"}, limits)
		assertBucketRefreshCode(t, err, apierr.CodeNoMeaningfulResult)

		started := &walkLister{wait: true, batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 2)}}}}
		results := observeBucket(t, started, []string{"scope/", "scope/unreached/"}, limits)
		assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageTruncated, 1, 2)
		if results[1].Meaningful {
			t.Fatal("a path the walk took nothing at was meaningful")
		}
	})
}

// TestBucketObserverUnreadTruncatesOnlyItsPaths gives a finished walk one
// place it could not read: the paths that hold it are truncated and count
// it by class, and a sibling path stays full.
func TestBucketObserverUnreadTruncatesOnlyItsPaths(t *testing.T) {
	lister := &walkLister{batches: []listing.WalkBatch{
		{Entries: []listing.Entry{object("a/x", 1), object("b/x", 2)}},
		{Unread: []listing.Unread{{Key: []byte("a/locked/"), Reason: listing.ErrAuth}}},
	}}

	results := observeBucket(t, lister, []string{"", "a/", "a/locked/deeper/", "b/"}, observation.Limits{})

	assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageTruncated, 2, 3)
	assertBucketResult(t, results[1], observation.KindPrefix, observation.CoverageTruncated, 1, 1)
	if results[1].Result.Exclusions != (observation.Exclusions{PermissionDenied: 1}) {
		t.Fatalf("exclusions = %#v", results[1].Result.Exclusions)
	}
	if results[2].Meaningful {
		t.Fatal("a path under an unread place was meaningful")
	}
	assertBucketResult(t, results[3], observation.KindPrefix, observation.CoverageFull, 1, 2)
}

func TestBucketObserverFailuresReturnNoResults(t *testing.T) {
	tests := map[string]*walkLister{
		"walk":     {batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 1)}}}, walkErr: errors.New("secret provider failure")},
		"overflow": {batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/a", math.MaxInt64), object("scope/b", 1)}}}},
		"no size":  {batches: []listing.WalkBatch{{Entries: []listing.Entry{{Key: []byte("scope/a"), Kind: listing.KindObject}}}}},
	}
	for name, lister := range tests {
		t.Run(name, func(t *testing.T) {
			results, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: lister, version: "test"}, observation.Target{Path: "scope/"}, []string{"scope/"}, observation.Limits{})

			if results != nil {
				t.Fatalf("results = %#v", results)
			}
			assertBucketRefreshCode(t, err, apierr.CodeUnavailable)
		})
	}
}

// TestBucketObserverTallyFailureOutlivesTheDeadline takes one batch, then
// overflows a sum on the next, which also holds the object at exactly a
// registered path, while the time limit passes before the walk returns:
// the refresh fails and publishes nothing of either batch.
func TestBucketObserverTallyFailureOutlivesTheDeadline(t *testing.T) {
	lister := &walkLister{
		batches: []listing.WalkBatch{
			{Entries: []listing.Entry{object("p/x", 1)}},
			{Entries: []listing.Entry{object("p/", 1), object("z", math.MaxInt64)}},
		},
		wait: true,
	}

	results, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: lister, version: "test"}, observation.Target{}, []string{"", "p/"}, observation.Limits{MaxDuration: 20 * time.Millisecond})

	if results != nil {
		t.Fatalf("results = %#v", results)
	}
	assertBucketRefreshCode(t, err, apierr.CodeUnavailable)
}

func TestBucketObserverCallerCancellationReturnsNoResults(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	lister := &walkLister{batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 1)}}}, afterBatches: cancel, wait: true}

	results, err := observation.ObserveMany(ctx, &bucketObserver{lister: lister, version: "test"}, observation.Target{Path: "scope/"}, []string{"scope/"}, observation.Limits{})

	if results != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("ObserveMany() = (%#v, %v), want nil/context.Canceled", results, err)
	}
}

// TestBucketObserverProbeEndsAWalkThatCannotReachTheProvider walks one
// batch and then waits, as swath's walk does while it asks again for a
// page it cannot get, while the page asked beside it finds the provider
// cannot be reached: the refresh fails with the reason network and
// returns nothing of the batch.
func TestBucketObserverProbeEndsAWalkThatCannotReachTheProvider(t *testing.T) {
	lister := &walkLister{
		batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 3)}}},
		wait:    true,
		pageErr: fmt.Errorf("%w: %w", listing.ErrUnavailable, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}),
	}

	results, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: lister, version: "test"}, observation.Target{Path: "scope/"}, []string{"scope/"}, observation.Limits{})

	var refused *storage.BucketUnreachableError
	if results != nil || !errors.As(err, &refused) || refused.Reason != "network" || lister.pages != 1 {
		t.Fatalf("ObserveMany() = (%#v, %v) after %d pages, want unreachable (network)", results, err, lister.pages)
	}
}

// TestBucketObserverLeavesARefusedProbeToTheWalk refuses the page asked
// beside the walk, as a provider that grants listing a prefix's keys and
// not its level does: the walk's observation is the refresh's.
func TestBucketObserverLeavesARefusedProbeToTheWalk(t *testing.T) {
	lister := &walkLister{
		batches: []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 3)}}},
		pageErr: fmt.Errorf("delimiter listing: %w", listing.ErrAuth),
	}

	results := observeBucket(t, lister, []string{"scope/"}, observation.Limits{})

	assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageFull, 1, 3)
}

// TestBucketObserverLeavesTheAzureNamespaceToTheWalk refuses the page
// asked beside the walk of an Azure container whose account's namespace
// the walk refuses: the container is not listable, as the walk answers.
func TestBucketObserverLeavesTheAzureNamespaceToTheWalk(t *testing.T) {
	denied := fmt.Errorf("container listing: %w", listing.ErrAuth)
	hierarchical := &walkLister{pageErr: denied, walkErr: refusedFor(listing.ErrNotFlat, fmt.Errorf("%w: Azure Blob: account media has a hierarchical namespace (Get Account Information); only flat accounts are listed", listing.ErrUnsupported))}
	observer := &bucketObserver{lister: hierarchical, provider: storage.BucketProviderAzure, version: "test"}
	results, err := observation.ObserveMany(context.Background(), observer, observation.Target{Path: "scope/"}, []string{"scope/"}, observation.Limits{})
	if results != nil || !errors.Is(err, storage.ErrNotListable) {
		t.Fatalf("ObserveMany() = (%#v, %v), want not listable", results, err)
	}
}

// TestAzureNotListableByReason takes swath's refusals of an Azure
// namespace or of a level's order by their reason, not their words: a
// provider's refusal that holds the words is not one of them.
func TestAzureNotListableByReason(t *testing.T) {
	const unordered = "Azure Blob container \"images\" lists the level of \"deep/\" in an order that is not byte order"
	for _, test := range []struct {
		name string
		err  error
		want bool
	}{
		{"unordered level", refusedFor(listing.ErrUnorderedLevel, fmt.Errorf("%w: %s", listing.ErrUnsupported, unordered)), true},
		{"not flat", refusedFor(listing.ErrNotFlat, fmt.Errorf("%w: Azure Blob: account media has a hierarchical namespace (Get Account Information); only flat accounts are listed", listing.ErrUnsupported)), true},
		{"the words alone", fmt.Errorf("%w: 400 InvalidQueryParameterValue: %s", listing.ErrUnsupported, unordered), false},
		{"another refusal", fmt.Errorf("%w: 400 InvalidQueryParameterValue", listing.ErrUnsupported), false},
	} {
		if got := notListable(test.err); got != test.want {
			t.Errorf("%s: notListable(%v) = %t, want %t", test.name, test.err, got, test.want)
		}
	}
}

func refusedFor(reason, err error) error {
	return testReasonErr{err, reason}
}

type testReasonErr struct {
	error
	reason error
}

func (err testReasonErr) Unwrap() []error {
	return []error{err.error, err.reason}
}

// TestBucketObserverKeepsWhatTheWalkFoundBeforeTheDeadline holds the page
// asked beside the walk, and the walk after its one batch, until the time
// limit passes: the batch is observed, as a walk the deadline stopped.
func TestBucketObserverKeepsWhatTheWalkFoundBeforeTheDeadline(t *testing.T) {
	lister := &walkLister{
		batches:  []listing.WalkBatch{{Entries: []listing.Entry{object("scope/value", 3)}}},
		wait:     true,
		pageHold: true,
	}

	results := observeBucket(t, lister, []string{"scope/"}, observation.Limits{MaxDuration: 20 * time.Millisecond})

	assertBucketResult(t, results[0], observation.KindPrefix, observation.CoverageTruncated, 1, 3)
}

func TestBucketObserverRejectsDuplicateCapturedPaths(t *testing.T) {
	lister := &walkLister{}

	results, err := (&bucketObserver{lister: lister, version: "test"}).ObserveMany(context.Background(), observation.Target{}, []string{"", "a/", "a/"}, observation.Limits{})

	if err == nil || results != nil || lister.walks != 0 || lister.lookups != 0 {
		t.Fatalf("ObserveMany() = (%#v, %v) after %d walks, %d lookups", results, err, lister.walks, lister.lookups)
	}
}

func observeBucket(t *testing.T, lister *walkLister, paths []string, limits observation.Limits) []observation.TargetResult {
	t.Helper()

	results, err := observation.ObserveMany(context.Background(), &bucketObserver{lister: lister, version: "test"}, observation.Target{Path: paths[0]}, paths, limits)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(results))
	for index, result := range results {
		got[index] = result.Path
	}
	if !reflect.DeepEqual(got, paths) {
		t.Fatalf("result paths = %q, want %q", got, paths)
	}

	return results
}

func assertBucketResult(t *testing.T, result observation.TargetResult, kind observation.Kind, coverage observation.Coverage, objects, bytes int64) {
	t.Helper()

	got := result.Result
	if !result.Meaningful || got.Kind != kind || got.Coverage != coverage {
		t.Fatalf("%q result = %#v, want meaningful %s %s", result.Path, result, kind, coverage)
	}
	if kind == observation.KindPrefix || kind == observation.KindObjectAndPrefix {
		if got.Stats == nil || got.Stats.Count != objects || got.Stats.Bytes != bytes {
			t.Fatalf("%q stats = %#v", result.Path, got.Stats)
		}
	} else if got.Stats != nil {
		t.Fatalf("%q unexpected stats = %#v", result.Path, got.Stats)
	}
	if kind == observation.KindObject && (got.Exact == nil || got.Exact.Bytes != bytes) {
		t.Fatalf("%q exact = %#v", result.Path, got.Exact)
	}
	if got.StartedAt.IsZero() || got.ObservedAt.Before(got.StartedAt) || got.Producer != "varve" || got.ProducerVersion != "test" {
		t.Fatalf("%q provenance = %#v", result.Path, got)
	}
}

func assertBucketRefreshCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func object(key string, size int64) listing.Entry {
	return listing.Entry{Key: []byte(key), Kind: listing.KindObject, Size: &size}
}

// walkLister walks its batches in order, answers every Page with an empty
// level or pageErr, and every Lookup with lookup. A Walk or Page asked
// once its context has ended returns its error, as swath's do. With wait
// set, the walk waits for its context to end after its batches and
// returns its error, and an emit that fails waits for it before returning
// that failure; afterBatches runs before the first wait. With pageHold
// set, a Page waits for its context to end and returns its error.
type walkLister struct {
	swathsource.Lister
	batches      []listing.WalkBatch
	walkErr      error
	wait         bool
	afterBatches func()
	pageErr      error
	pageHold     bool
	pages        int
	lookup       listing.LookupResult
	walks        int
	walkPrefix   string
	lookups      int
	lookupKey    string
	closed       bool
}

func (lister *walkLister) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	lister.walks++
	lister.walkPrefix = string(request.Prefix)
	if err := ctx.Err(); err != nil {
		return listing.WalkSummary{}, err
	}
	for _, batch := range lister.batches {
		if err := emit(batch); err != nil {
			if lister.wait {
				<-ctx.Done()
			}
			return listing.WalkSummary{}, err
		}
	}
	if lister.afterBatches != nil {
		lister.afterBatches()
	}
	if lister.wait {
		<-ctx.Done()
		return listing.WalkSummary{}, ctx.Err()
	}

	return listing.WalkSummary{}, lister.walkErr
}

func (lister *walkLister) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	lister.pages++
	if lister.pageHold {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return listing.Page{}, err
	}

	return listing.Page{}, lister.pageErr
}

func (lister *walkLister) Lookup(_ context.Context, key []byte) (listing.LookupResult, error) {
	lister.lookups++
	lister.lookupKey = string(key)
	return lister.lookup, nil
}

func (lister *walkLister) Close() error {
	lister.closed = true
	return nil
}
