// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

func TestInventoryResultMatchesLiveKindRules(t *testing.T) {
	publishedAt := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	modified := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	yearOne := time.Time{}
	size := func(bytes int64) *int64 { return &bytes }
	object := func(bytes int64, modified *time.Time) *listing.Entry {
		return &listing.Entry{Kind: listing.KindObject, Size: size(bytes), LastModified: modified}
	}
	present, absent := listing.LookupPresent, listing.LookupAbsent
	summary := func(state listing.LookupState, self *listing.Entry, entries, bytes int64, newest *time.Time) listing.TargetSummary {
		return listing.TargetSummary{State: state, Self: self, Totals: listing.Totals{Entries: entries, Bytes: size(bytes), KnownBytes: size(bytes), Newest: newest}, Complete: true}
	}
	for _, test := range []struct {
		name    string
		path    string
		summary listing.TargetSummary
		kind    observation.Kind
		exact   *observation.Exact
		stats   *observation.Stats
	}{
		{"empty root", "", summary(listing.LookupUnknown, nil, 0, 0, nil), observation.KindPrefix, nil, &observation.Stats{}},
		{"root", "", summary(listing.LookupUnknown, nil, 3, 9, &modified), observation.KindPrefix, nil, &observation.Stats{Count: 3, Bytes: 9, ModifiedAt: &modified}},
		{"absent prefix", "a/", summary(absent, nil, 0, 0, nil), observation.KindAbsent, nil, nil},
		{"prefix", "a/", summary(absent, nil, 2, 5, nil), observation.KindPrefix, nil, &observation.Stats{Count: 2, Bytes: 5}},
		{"object at prefix key", "a/", summary(present, object(4, &modified), 1, 4, &modified), observation.KindObject, &observation.Exact{Bytes: 4, ModifiedAt: &modified}, nil},
		{"object and prefix", "a/", summary(present, object(4, &modified), 3, 10, nil), observation.KindObjectAndPrefix, &observation.Exact{Bytes: 4, ModifiedAt: &modified}, &observation.Stats{Count: 3, Bytes: 10}},
		{"exact object", "a", summary(present, object(7, nil), 1, 7, nil), observation.KindObject, &observation.Exact{Bytes: 7}, nil},
		{"nested exact object", "a/b", summary(present, object(7, &modified), 1, 7, &modified), observation.KindObject, &observation.Exact{Bytes: 7, ModifiedAt: &modified}, nil},
		{"absent object", "a/b", summary(absent, nil, 0, 0, nil), observation.KindAbsent, nil, nil},
		{"dated in year 1", "a/", summary(absent, nil, 2, 5, &yearOne), observation.KindPrefix, nil, &observation.Stats{Count: 2, Bytes: 5, ModifiedAt: &yearOne}},
		{"prefix with an unsized object", "a/", withUnsized(summary(absent, nil, 3, 5, nil), 1), observation.KindPrefix, nil, &observation.Stats{Count: 3, Bytes: 5, UnsizedFiles: 1}},
		{"prefix of unsized objects", "a/", withUnsized(summary(absent, nil, 2, 0, nil), 2), observation.KindPrefix, nil, &observation.Stats{Count: 2, UnsizedFiles: 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, meaningful, err := inventoryResult(test.path, test.summary, publishedAt, "1")
			if err != nil || !meaningful {
				t.Fatalf("result = (%v, %v)", meaningful, err)
			}
			if result.Kind != test.kind || !reflect.DeepEqual(result.Exact, test.exact) || !reflect.DeepEqual(result.Stats, test.stats) {
				t.Fatalf("result = %+v (exact %+v, stats %+v)", result, result.Exact, result.Stats)
			}
			if result.Coverage != observation.CoverageFull || !result.StartedAt.Equal(publishedAt) || !result.ObservedAt.Equal(publishedAt) || result.Producer != "varve" || result.ProducerVersion != "1" {
				t.Fatalf("result evidence = %+v", result)
			}
		})
	}

	partial := summary(absent, nil, 2, 5, nil)
	partial.Complete = false
	if result, meaningful, err := inventoryResult("a/", partial, publishedAt, "1"); err != nil || !meaningful || result.Coverage != observation.CoverageTruncated {
		t.Fatalf("incomplete summary = (%+v, %v, %v), want a truncated prefix", result, meaningful, err)
	}
	if _, meaningful, err := inventoryResult("a/", listing.TargetSummary{}, publishedAt, "1"); err != nil || meaningful {
		t.Fatalf("unknown state = (%v, %v), want not meaningful", meaningful, err)
	}
	unsized := summary(present, &listing.Entry{Kind: listing.KindObject}, 1, 0, nil)
	overflow := summary(absent, nil, 2, 0, nil)
	overflow.Bytes, overflow.KnownBytes, overflow.BytesOverflow = nil, nil, true
	for _, refused := range []listing.TargetSummary{unsized, overflow} {
		if _, _, err := inventoryResult("a/", refused, publishedAt, "1"); !errors.Is(err, errRefusedInventory) {
			t.Fatalf("summary %+v = %v, want a refusal", refused, err)
		}
	}
}

// withUnsized is summary with missing of its objects of no size: their
// sum is that of the others', and none when every object has none.
func withUnsized(summary listing.TargetSummary, missing int64) listing.TargetSummary {
	summary.Bytes, summary.SizeMissing = nil, missing
	if missing == summary.Entries {
		summary.KnownBytes = nil
	}
	return summary
}

// fakeSummaries answers Summarize with summaries or err; any other listing
// call panics.
type fakeSummaries struct {
	swathsource.Lister
	summaries []listing.TargetSummary
	err       error
	targets   []listing.Target
}

func (fake *fakeSummaries) Summarize(_ context.Context, targets []listing.Target, _ listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	fake.targets = targets
	return fake.summaries, listing.Evidence{}, fake.err
}

func (fake *fakeSummaries) Close() error {
	return nil
}

func TestInventoryObserverReturnsCompleteResultsAndMapsErrors(t *testing.T) {
	publishedAt := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	bytes := func(value int64) *int64 { return &value }
	fake := &fakeSummaries{summaries: []listing.TargetSummary{
		{State: listing.LookupAbsent, Totals: listing.Totals{Entries: 2, Bytes: bytes(3)}, Complete: true},
		{State: listing.LookupAbsent, Totals: listing.Totals{Bytes: bytes(0)}, Complete: true},
	}}
	observer := &inventoryObserver{inventory: fake, publishedAt: publishedAt, version: "1", readError: inventoryRefreshError}
	paths := []string{"a/", "a/b/"}
	results, err := observation.ObserveMany(context.Background(), observer, observation.Target{Path: "a/"}, paths, observation.Limits{})
	wantTargets := []listing.Target{{Key: []byte("a/"), Subtree: true}, {Key: []byte("a/b/"), Subtree: true}}
	if err != nil || !reflect.DeepEqual(fake.targets, wantTargets) || len(results) != 2 || !results[1].Meaningful || results[1].Result.Kind != observation.KindAbsent {
		t.Fatalf("observe = (%+v, %v), targets %v", results, err, fake.targets)
	}
	if _, err := observer.ObserveMany(context.Background(), observation.Target{Path: "a/"}, paths, observation.Limits{MaxEntries: 1}); err == nil {
		t.Fatal("limits accepted")
	}

	for _, test := range []struct {
		err     error
		code    apierr.Code
		refusal bool
	}{
		{&reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("null")}, apierr.CodeInvalidRequest, true},
		{fmt.Errorf("%w: a key holds a NUL byte", listing.ErrInvalidPage), apierr.CodeInvalidRequest, true},
		{fmt.Errorf("%w: %w", listing.ErrInvalidPage, &reader.SemanticError{Kind: reader.KindRow, Column: "size", Err: errors.New("negative")}), apierr.CodeInvalidRequest, true},
		{refuseInventory("coverage.complete false"), apierr.CodeInvalidRequest, true},
		{errors.New("secret remote detail"), apierr.CodeUnavailable, false},
	} {
		observer.inventory = &fakeSummaries{err: test.err}
		_, err := observer.ObserveMany(context.Background(), observation.Target{Path: "a/"}, paths, observation.Limits{})
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != test.code || strings.Contains(err.Error(), "secret") {
			t.Fatalf("%v mapped to %v, want %s", test.err, err, test.code)
		}
		if refused := strings.HasSuffix(err.Error(), "; re-attach a Swath dataset"); refused != test.refusal {
			t.Fatalf("%v mapped to %q, want the recovery only for a refusal", test.err, err)
		}
	}

	overflow := listing.TargetSummary{State: listing.LookupAbsent, Totals: listing.Totals{BytesOverflow: true}, Complete: true}
	observer.inventory = &fakeSummaries{summaries: []listing.TargetSummary{overflow, overflow}}
	_, err = observer.ObserveMany(context.Background(), observation.Target{Path: "a/"}, paths, observation.Limits{})
	if portable := (*apierr.Error)(nil); !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest {
		t.Fatalf("refused summary = %v, want INVALID_REQUEST", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	observer.inventory = &fakeSummaries{err: errors.New("read aborted")}
	if _, err := observer.ObserveMany(ctx, observation.Target{Path: "a/"}, paths, observation.Limits{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled observe = %v", err)
	}

	// An imported directory's refusal names the dataset as invalid, with no
	// re-attach recovery; another failure is UNAVAILABLE, as the streamed
	// import reports it.
	observer.readError = swathImportError
	observer.inventory = &fakeSummaries{err: refuseInventory("coverage.complete false")}
	_, err = observer.ObserveMany(context.Background(), observation.Target{Path: "a/"}, paths, observation.Limits{})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || strings.Contains(err.Error(), "re-attach") {
		t.Fatalf("import refusal = %v, want INVALID_REQUEST without the re-attach recovery", err)
	}
	failure := errors.New("disk read failed")
	observer.inventory = &fakeSummaries{err: failure}
	_, err = observer.ObserveMany(context.Background(), observation.Target{Path: "a/"}, paths, observation.Limits{})
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || !errors.Is(err, failure) {
		t.Fatalf("import read failure = %v, want UNAVAILABLE wrapping the cause", err)
	}
}

func TestInventoryRefreshLeaseOutlivesHandleReplacement(t *testing.T) {
	ctx := context.Background()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	first, second := swathtest.Copy(t, directory), swathtest.Copy(t, directory)
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	t.Cleanup(func() { _ = browser.Close() })
	resolver := newRefreshObserverResolver("1", browser, resolverOptions{})
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}

	observer, err := resolver.ResolveInventory(ctx, id, binding, fixtureHandle(t, first))
	if err != nil {
		t.Fatal(err)
	}
	browser.mu.Lock()
	held := browser.open[id.String()].listing
	browser.mu.Unlock()

	replacement, err := browser.acquire(ctx, bucketInventorySource(storage.BucketProviderS3, "", "fixture-bucket"), id, fixtureHandle(t, second))
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.release()
	if err := summarizeRoot(ctx, held.dataset); err != nil {
		t.Fatalf("replacement closed the leased run: %v", err)
	}
	if browser.openCount() != 1 || replacement.location != second {
		t.Fatalf("current inventory = %d, %q", browser.openCount(), replacement.location)
	}

	closer := observer.(interface{ Close() error })
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := summarizeRoot(ctx, held.dataset); !errors.Is(err, seekparquet.ErrClosed) {
		t.Fatalf("last release left the retired run open: %v", err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := summarizeRoot(ctx, replacement.listing.dataset); err != nil {
		t.Fatalf("repeated release closed the current run: %v", err)
	}
}

// summarizeRoot reads the whole of dataset through its listing view.
func summarizeRoot(ctx context.Context, dataset *reader.Dataset) error {
	inventory, err := swathsource.OpenInventory(dataset)
	if err != nil {
		return err
	}
	_, _, err = inventory.Summarize(ctx, []listing.Target{{Subtree: true}}, listing.SummaryOptions{})
	return errors.Join(err, inventory.Close())
}

func TestInventoryRefreshOpenFailuresAreUnavailable(t *testing.T) {
	browser := &inventoryBrowser{open: make(map[string]*inventoryEntry)}
	resolver := newRefreshObserverResolver("1", browser, resolverOptions{})
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture-bucket"})
	if err != nil {
		t.Fatal(err)
	}

	handle := fixtureHandle(t, swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))
	handle.Location = t.TempDir() + "/missing"
	_, err = resolver.ResolveInventory(context.Background(), id, binding, handle)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable {
		t.Fatalf("missing run = %v", err)
	}
}
