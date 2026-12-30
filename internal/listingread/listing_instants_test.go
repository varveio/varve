// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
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

// keptSummaries keeps the targets an inventory is asked to summarize and
// what it answers.
type keptSummaries struct {
	swathsource.Inventory
	targets   []listing.Target
	summaries []listing.TargetSummary
}

func (inventory *keptSummaries) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	summaries, evidence, err := inventory.Inventory.Summarize(ctx, targets, options)
	inventory.targets, inventory.summaries = targets, summaries
	return summaries, evidence, err
}

// The rows of a report on a refreshed listing are dated by the evidence of
// their keys, without counting any key's totals: the root and a folder
// outside the refreshed range by the listing, the refreshed folder by its
// refresh, also where that left a place unread.
func TestRowEvidenceCountsNoTotals(t *testing.T) {
	for name, test := range map[string]struct{ fixture, refreshed, other, unread string }{
		"Bucket":                     {fixture: swathtest.S3Objects, refreshed: "a/", other: "deep/"},
		"hierarchical Bucket":        {fixture: swathtest.AzureObjects, refreshed: "a/", other: "logs/"},
		"Filesystem":                 {fixture: swathtest.LocalEntries, refreshed: "dir/", other: "empty/"},
		"Filesystem's partial range": {fixture: swathtest.LocalEntries, refreshed: "dir/", other: "empty/", unread: "dir/nested/"},
	} {
		t.Run(name, func(t *testing.T) {
			listed := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			refreshed := listed.Add(time.Hour)
			directory := swathtest.Copy(t, swathtest.Dataset(t, test.fixture))
			swathtest.EditManifest(t, directory, func(manifest map[string]any) {
				extension := swathtest.Extension(manifest)
				coverage := extension["coverage"].(map[string]any)
				coverage["listing_started_at"], coverage["listing_finished_at"] = listed, listed
				window := map[string]any{
					"start_key_base64":    []byte(test.refreshed),
					"end_key_base64":      []byte(strings.TrimSuffix(test.refreshed, "/") + "0"),
					"listing_started_at":  refreshed,
					"listing_finished_at": refreshed,
				}
				if test.unread != "" {
					extension["version"] = reader.PartialMetadataVersion
					window["unread"] = []any{map[string]any{"key_base64": []byte(test.unread), "reason": reader.UnreadPermissionDenied}}
				}
				extension["refreshed_ranges"] = []any{window}
			})
			opened, err := openLocalDataset(t.Context(), directory, seekparquet.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			defer opened.Close()
			inventory, err := opened.inventory()
			if err != nil {
				t.Fatal(err)
			}

			kept := &keptSummaries{Inventory: inventory}
			input := usageListing{metadata: opened.Metadata(), lister: kept}
			result := usage.Result{Children: []usage.Folder{{Group: usage.Group{Label: test.refreshed}}, {Group: usage.Group{Label: test.other}}}}
			if err := input.readRowEvidence(t.Context(), usage.Request{ChildDepth: 1}, &result); err != nil {
				t.Fatal(err)
			}
			for row, dated := range map[string]struct {
				got  *time.Time
				want time.Time
			}{
				"root":         {result.RowObservedAt, listed},
				test.refreshed: {result.Children[0].ObservedAt, refreshed},
				test.other:     {result.Children[1].ObservedAt, listed},
			} {
				if dated.got == nil || !dated.got.Equal(dated.want) {
					t.Errorf("%s observed at %v, want %v", row, dated.got, dated.want)
				}
			}

			counted, _, err := inventory.Summarize(t.Context(), kept.targets, listing.SummaryOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(counted) != 3 || counted[0].Totals.Entries == 0 || len(kept.summaries) != 3 {
				t.Fatalf("counted %+v, dated %+v, want three keys each and entries counted at the root", counted, kept.summaries)
			}
			for i, summary := range kept.summaries {
				if summary.Totals.Entries != 0 {
					t.Errorf("%q: dating it counted %d entries, want none", kept.targets[i].Key, summary.Totals.Entries)
				}
				if !reflect.DeepEqual(summary.Evidence, counted[i].Evidence) {
					t.Errorf("%q: evidence %+v, want %+v as a count gives", kept.targets[i].Key, summary.Evidence, counted[i].Evidence)
				}
			}
		})
	}
}
