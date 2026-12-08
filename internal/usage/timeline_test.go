// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"slices"
	"testing"
	"time"
)

// timeline computes the usage report of rows and fails unless its bins are
// contiguous and each bin, and Older, holds exactly the rows dated in it that
// pass the request's modification filter.
func timeline(t *testing.T, request Request, rows ...testRow) Result {
	t.Helper()

	result := compute(t, request, rows...)
	bins := result.Timeline.Bins
	want := make([]Measure, len(bins))
	var older Measure
	for _, item := range rows {
		if item.LastModified == nil {
			continue
		}

		modified := time.UnixMicro(*item.LastModified)
		var window Range[time.Time]
		if request.Filter.Modified != nil {
			window = *request.Filter.Modified
		}
		if modified.After(published) || (window.GTE != nil && modified.Before(*window.GTE)) || (window.LT != nil && !modified.Before(*window.LT)) {
			continue
		}

		index := slices.IndexFunc(bins, func(bin TimeBin) bool { return !modified.Before(bin.Start) && modified.Before(bin.End) })
		switch {
		case index >= 0:
			want[index].add(*item.Size)
		case len(bins) == 0 || modified.Before(bins[0].Start):
			older.add(*item.Size)
		default:
			t.Fatalf("%s at %s is in no bin of %+v", item.Key, modified, bins)
		}
	}

	for index, bin := range bins {
		if index > 0 && !bin.Start.Equal(bins[index-1].End) {
			t.Fatalf("bin %d starts %s, after %s", index, bin.Start, bins[index-1].End)
		}
		if bin.Measure != want[index] {
			t.Fatalf("bin %s holds %+v, want %+v", bin.Start, bin.Measure, want[index])
		}
	}
	if result.Timeline.Older != older {
		t.Fatalf("older = %+v, want %+v", result.Timeline.Older, older)
	}

	return result
}

func TestTimelineChoosesHoursForRecentWrites(t *testing.T) {
	rows := []testRow{row("a", 1, time.Minute, ""), row("b", 2, 3*time.Hour, ""), row("c", 3, 30*time.Hour, "")}

	result := timeline(t, Request{Parts: AllParts}, rows...)

	if result.Timeline.Resolution != ResolutionHour {
		t.Fatalf("resolution = %v, want hours", result.Timeline.Resolution)
	}
	if bins := result.Timeline.Bins; !bins[len(bins)-1].Start.Equal(published.Truncate(time.Hour)) {
		t.Fatalf("last bin starts %s", bins[len(bins)-1].Start)
	}
}

func TestTimelineKeepsTheOldestDatesThatFit(t *testing.T) {
	var rows []testRow
	for index := range 300 {
		rows = append(rows, row(string(rune('a'+index%26))+string(rune('a'+index/26)), 1, time.Duration(index)*24*time.Hour, ""))
	}

	result := timeline(t, Request{Parts: AllParts}, rows...)

	if result.Timeline.Resolution != ResolutionWeek || result.Timeline.Older != (Measure{}) {
		t.Fatalf("resolution = %v, older = %+v", result.Timeline.Resolution, result.Timeline.Older)
	}
}

func TestTimelineLeavesAStrayOldDateToOlder(t *testing.T) {
	var rows []testRow
	for index := range 300 {
		rows = append(rows, row(string(rune('a'+index%26))+string(rune('a'+index/26)), 1, time.Duration(index)*24*time.Hour, ""))
	}
	rows = append(rows, row("epoch", 9, published.Sub(time.Unix(0, 0)), ""))

	result := timeline(t, Request{Parts: AllParts}, rows...)

	if result.Timeline.Resolution != ResolutionWeek {
		t.Fatalf("resolution = %v, want weeks", result.Timeline.Resolution)
	}
	if result.Timeline.Older != (Measure{Objects: 1, Bytes: 9}) {
		t.Fatalf("older = %+v", result.Timeline.Older)
	}

	years := timeline(t, Request{Parts: AllParts, Resolution: ResolutionYear}, rows...)

	if years.Timeline.Older != (Measure{}) || !years.Timeline.Bins[0].Start.Equal(time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("years start %s, older %+v", years.Timeline.Bins[0].Start, years.Timeline.Older)
	}
}

func TestTimelineZoomsIntoAFilteredRange(t *testing.T) {
	day := 24 * time.Hour
	rows := []testRow{row("a", 1, 40*day, ""), row("b", 1, 400*day, ""), row("c", 1, 800*day, "")}
	from, before := time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC)

	result := timeline(t, Request{Parts: AllParts, Filter: Filter{Modified: &Range[time.Time]{GTE: &from, LT: &before}}}, rows...)

	bins := result.Timeline.Bins
	if result.Timeline.Resolution != ResolutionDay || len(bins) != 31 || result.Total.Objects != 1 {
		t.Fatalf("resolution = %v with %d bins over %+v, want 31 days", result.Timeline.Resolution, len(bins), result.Total)
	}
	if !bins[0].Start.Equal(from) || !bins[len(bins)-1].End.Equal(before) {
		t.Fatalf("bins span %s to %s", bins[0].Start, bins[len(bins)-1].End)
	}
}

func TestTimelineWeeksStartOnMonday(t *testing.T) {
	result := compute(t, Request{Parts: AllParts, Resolution: ResolutionWeek}, row("a", 1, 0, ""))

	if start := result.Timeline.Bins[0].Start; start.Weekday() != time.Monday || published.Sub(start) >= 7*24*time.Hour {
		t.Fatalf("week starts %s", start)
	}
}

func TestTimelineShowsAnOldFilteredWindowByTheDay(t *testing.T) {
	rows := []testRow{row("a", 1, 7*24*time.Hour, ""), row("b", 1, time.Hour, "")}
	before := published.Add(-6 * 24 * time.Hour).Truncate(time.Hour)

	result := timeline(t, Request{Parts: AllParts, Resolution: ResolutionHour, Filter: Filter{Modified: &Range[time.Time]{LT: &before}}}, rows...)

	if result.Timeline.Resolution != ResolutionDay || result.Timeline.Older != (Measure{}) {
		t.Fatalf("resolution = %v, older = %+v", result.Timeline.Resolution, result.Timeline.Older)
	}
}

func TestTimelineCountsOnlyWholeBinsAtTheOldestDay(t *testing.T) {
	early := published.Sub(time.Date(1926, 1, 1, 0, 0, 0, 0, time.UTC))
	late := published.Sub(time.Date(1926, 12, 1, 0, 0, 0, 0, time.UTC))

	result := timeline(t, Request{Parts: AllParts, Resolution: ResolutionYear}, row("a", 1, early, ""), row("b", 1, late, ""), row("c", 1, 0, ""))

	if result.Timeline.Older.Objects != 2 || result.Timeline.Bins[0].Start.Year() != 1927 {
		t.Fatalf("first bin %s, older %+v", result.Timeline.Bins[0].Start, result.Timeline.Older)
	}
}

func TestTimelineKeepsAutoWithinItsBinsWhenTheFilterSetsTheStart(t *testing.T) {
	from := time.Date(1930, 1, 1, 0, 0, 0, 0, time.UTC)

	result := timeline(t, Request{Parts: AllParts, Filter: Filter{Modified: &Range[time.Time]{GTE: &from}}}, row("a", 1, published.Sub(from), ""), row("b", 1, 0, ""))

	if len(result.Timeline.Bins) > autoBins || result.Timeline.Older.Objects != 1 {
		t.Fatalf("%d bins, older %+v", len(result.Timeline.Bins), result.Timeline.Older)
	}
}

func TestModificationBoundsBetweenMicrosecondsKeepTheirRange(t *testing.T) {
	at := published.Add(-24 * time.Hour)
	before := at.Add(time.Nanosecond)

	kept := timeline(t, Request{Parts: AllParts, Filter: Filter{Modified: &Range[time.Time]{LT: &before}}}, row("a", 1, 24*time.Hour, ""))
	dropped := timeline(t, Request{Parts: AllParts, Filter: Filter{Modified: &Range[time.Time]{GTE: &before}}}, row("a", 1, 24*time.Hour, ""))

	if kept.Total.Objects != 1 || dropped.Total.Objects != 0 {
		t.Fatalf("before kept %d, from kept %d", kept.Total.Objects, dropped.Total.Objects)
	}
}
