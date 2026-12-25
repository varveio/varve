// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/usage"
)

// nanosecondTime and microsecondTime are an instant a listing may write
// and the same instant cut to the microsecond.
var (
	nanosecondTime  = time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	microsecondTime = time.Date(2026, 12, 1, 10, 0, 0, 123456000, time.UTC)
)

// A Filesystem listing's space measurement is kept to the microsecond,
// and one that only its nanoseconds keep from year 1's first instant is
// no measurement.
func TestFilesystemSpaceIsMeasuredToTheMicrosecond(t *testing.T) {
	measure := func(at time.Time) *usage.FilesystemSpace {
		return filesystemSpace(reader.Metadata{Filesystem: &reader.FilesystemSpace{TotalBytes: new(int64(10)), FreeBytes: new(int64(5)), AvailableBytes: new(int64(4)), MeasuredAt: &at}}, nanosecondTime)
	}

	if space := measure(nanosecondTime); space == nil || !space.MeasuredAt.Equal(microsecondTime) {
		t.Errorf("space = %+v, want measured at %v", space, microsecondTime)
	}
	if space := measure(time.Time{}.Add(time.Nanosecond)); space != nil {
		t.Errorf("space measured in year 1's first microsecond = %+v, want none", space)
	}
}

// keyReadFinish dates a key by its refreshed range, or else by the
// listing, to the microsecond.
func TestKeyReadFinishIsToTheMicrosecond(t *testing.T) {
	input := usageListing{metadata: reader.Metadata{
		Coverage:        &reader.Coverage{ListingFinishedAt: new(nanosecondTime.Add(time.Hour))},
		RefreshedRanges: []reader.RefreshedRange{{StartKey: []byte("a/"), EndKey: []byte("b/"), ListingFinishedAt: nanosecondTime}},
	}}

	if got := input.keyReadFinish([]byte("a/x")); got == nil || !got.Equal(microsecondTime) {
		t.Errorf("refreshed key read at %v, want %v", got, microsecondTime)
	}
	if got, want := input.keyReadFinish([]byte("c/x")), microsecondTime.Add(time.Hour); got == nil || !got.Equal(want) {
		t.Errorf("listed key read at %v, want %v", got, want)
	}
}

// finishedSummaries answers each target with evidence that finished at
// finished.
type finishedSummaries struct {
	swathsource.Inventory
	finished time.Time
}

func (inventory finishedSummaries) Summarize(_ context.Context, targets []listing.Target, _ listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	summaries := make([]listing.TargetSummary, len(targets))
	for i := range summaries {
		summaries[i].Evidence.Finished = &inventory.finished
	}
	return summaries, listing.Evidence{}, nil
}

// readRowEvidence dates a usage report's row by its read's finish, to the
// microsecond.
func TestRowEvidenceIsToTheMicrosecond(t *testing.T) {
	input := usageListing{id: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, lister: finishedSummaries{finished: nanosecondTime}}
	var result usage.Result
	if err := input.readRowEvidence(t.Context(), usage.Request{}, &result); err != nil {
		t.Fatal(err)
	}
	if result.RowObservedAt == nil || !result.RowObservedAt.Equal(microsecondTime) {
		t.Errorf("row observed at %v, want %v", result.RowObservedAt, microsecondTime)
	}
}
