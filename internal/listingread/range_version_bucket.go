// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"strings"

	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
)

var (
	// errNoPrefix declines a read of a Bucket's exact key, which looks one
	// object up and walks no prefix.
	errNoPrefix = errors.New("the read walks no key prefix")

	// errWalkRefused declines a Bucket at a Cloudflare R2 endpoint
	// (swathsource.WalkRefused). Swath walks such a prefix folder by
	// folder, and no test here holds the rows a refresh would write in
	// for it to a fresh listing's. For a registered prefix the read is
	// made plainly: it records the walked figures and writes nothing into
	// the inventory.
	errWalkRefused = errors.New("the store's live walk is refused")
)

// bucketRanges is a Bucket's live observer as a version of its inventory
// in use asks it (versionRanges): a range is a key prefix ending in "/",
// whose keys swath replaces, every key that begins with it and no other
// (refresh.Prepare), and its rows are measured as a refresh from the
// inventory measures a Bucket's, by one fold of them (view.Summarize).
type bucketRanges struct {
	*bucketObserver
}

// refusal refuses nothing: every listing of a Bucket that use admitted
// may take a version, and swath refuses one it cannot reproduce
// (refresh.ErrIncompatibleDataset).
func (ranges *bucketRanges) refusal(reader.Metadata) error {
	return nil
}

// arm hands the walk of the prefix path to prepare. A path that does not
// end in "/" is an exact key, which the read looks up and does not walk,
// and a Bucket whose live walk swath refuses hands on none.
func (ranges *bucketRanges) arm(_ context.Context, path string, _ swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error) {
	return ranges.bucketObserver.arm(path, prepare)
}

func (ranges *bucketRanges) scopes(_ context.Context, path string, _ swathsource.Inventory, _ *rangePrepare) ([]string, bool, error) {
	if err := ranges.walks(path); err != nil {
		return nil, false, err
	}
	return []string{path}, false, nil
}

// walks refuses a read of path that walks no prefix: an exact key
// (errNoPrefix), or a store whose live walk swath refuses (errWalkRefused).
func (observer *bucketObserver) walks(path string) error {
	if !strings.HasSuffix(path, "/") {
		return errNoPrefix
	}
	if observer.walkRefused {
		return errWalkRefused
	}
	return nil
}

func (observer *bucketObserver) arm(path string, prepare *rangePrepare) (*bucketCapture, error) {
	if err := observer.walks(path); err != nil {
		return nil, err
	}

	capture := &bucketCapture{prefix: path, prepare: prepare}
	observer.capture = capture
	return capture, nil
}

// disarm drops the capture of the next read.
func (ranges *bucketRanges) disarm() {
	ranges.capture = nil
}

// key is a registered path as it is: a Bucket's path is its key.
func (ranges *bucketRanges) key(path string) string {
	return path
}

// replaced sums the rows at or under prefix in both versions
// (summarizeReplaced): every one of them is at or under each of keys that
// prefix begins with.
func (ranges *bucketRanges) replaced(ctx context.Context, measure versionMeasure, prefix string, keys []string) (hidden, patch replacedRows, err error) {
	if hidden, err = summarizeReplaced(ctx, measure.capture.listed, prefix, keys); err != nil {
		return replacedRows{}, replacedRows{}, err
	}
	patch, err = summarizeReplaced(ctx, measure.rows, prefix, keys)
	return hidden, patch, err
}

// keepsOthers is true: a prefix is measured by one fold of the rows whose
// keys begin with it, and a version changes no row outside its range.
func (ranges *bucketRanges) keepsOthers(context.Context, versionMeasure) (bool, error) {
	return true, nil
}

// measured measures paths from the new version's rows as a refresh from
// the inventory does, each by one fold. A read of a prefix records no places,
// so read changes nothing.
func (ranges *bucketRanges) measured(ctx context.Context, measure versionMeasure, paths []string, _ bool) ([]observation.TargetResult, error) {
	observer := &inventoryObserver{
		unreadEntriesOnly: measure.unreadOnly,
		inventory:         measure.rows,
		metadata:          measure.metadata,
		publishedAt:       measure.readAt,
		version:           ranges.version,
		readError:         func(_ context.Context, err error) error { return err },
	}
	return observer.ObserveMany(ctx, observation.Target{Path: paths[0]}, paths, observation.Limits{})
}

// summarizeReplaced folds the rows listed holds at or under prefix, as a
// refresh from a Bucket's inventory folds a prefix (inventoryObserver),
// into the sums settling a saved figure reads (replacedRows): the same
// totals for each of keys that prefix begins with, and none for another.
// A fold that did not read every row there, or a row without its length
// or time, leaves the sums incomplete.
func summarizeReplaced(ctx context.Context, listed swathsource.Inventory, prefix string, keys []string) (replacedRows, error) {
	summaries, _, err := listed.Summarize(objfile.WithCacheMode(ctx, objfile.CacheBypass), []listing.Target{{Key: []byte(prefix), Subtree: true}}, listing.SummaryOptions{})
	if err != nil {
		return replacedRows{}, err
	}
	if len(summaries) != 1 {
		return replacedRows{}, errors.New("local: the fold of a replaced prefix has no total")
	}
	summary := summaries[0]

	totals := du.Totals{Files: summary.Entries, Newest: summary.Newest}
	if summary.Bytes != nil {
		totals.Size = *summary.Bytes
	} else {
		totals.SizeMissing = summary.Entries
	}
	if summary.Newest == nil && summary.Entries > 0 {
		totals.NewestMissing = 1
	}

	rows := replacedRows{sums: make(map[string]du.Totals, len(keys)), incomplete: !summary.Complete}
	for _, key := range keys {
		if strings.HasPrefix(prefix, key) {
			totals.Prefix = key
			rows.sums[key] = totals
		}
	}
	return rows, nil
}

// bucketCapture hands one refresh's walk of a Bucket's prefix to prepare,
// which writes it into a version of the inventory in use. The observer
// takes it as its next walk starts (bucketObserver.walk). A capture
// serves one refresh.
type bucketCapture struct {
	prefix  string
	prepare *rangePrepare

	// walked is a walk of the prefix through prepare that finished.
	walked bool
}

// Prefix is the key prefix the capture was armed for.
func (capture *bucketCapture) Prefix() string {
	return capture.prefix
}

// Err is nil when the refresh walked the prefix through prepare and
// finished, and errReadNotWhole otherwise.
func (capture *bucketCapture) Err() error {
	if !capture.walked {
		return errReadNotWhole
	}
	return nil
}

// walk is the observer's walk of request.Prefix through lister: through
// prepare when it is the captured prefix of a live source, which then
// takes the walk's batches as swath walks it, and lister's own otherwise.
func (capture *bucketCapture) walk(ctx context.Context, lister swathsource.Lister, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	live, ok := lister.(*source.Source)
	if !ok || string(request.Prefix) != capture.prefix {
		return lister.Walk(ctx, request, emit)
	}

	summary, err := capture.prepare.walkObjects(ctx, live, request, emit)
	capture.walked = err == nil
	return summary, err
}
