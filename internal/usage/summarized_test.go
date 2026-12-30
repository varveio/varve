// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"math/rand"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// memorySummaries answers Rows, Page and Summarize over rows in key order,
// by swath's rules for an object store's inventory, and counts the calls,
// keeping each Rows' prefix and each Summarize's targets and options.
type memorySummaries struct {
	rows      []testRow
	counted   []string
	pages     int
	summaries int
	calls     []summarizeCall
}

// summarizeCall is the request of one Summarize.
type summarizeCall struct {
	targets []listing.Target
	options listing.SummaryOptions
}

func (run *memorySummaries) Rows(_ context.Context, prefix []byte) (int64, error) {
	run.counted = append(run.counted, string(prefix))
	var rows int64
	for _, item := range run.rows {
		if strings.HasPrefix(item.Key, string(prefix)) {
			rows++
		}
	}
	return rows, nil
}

func (run *memorySummaries) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	run.pages++
	var page listing.Page
	var level []listing.Entry
	for _, item := range run.rows {
		key := []byte(item.Key)
		if !bytes.HasPrefix(key, request.Prefix) {
			continue
		}
		rest := key[len(request.Prefix):]
		switch slash := bytes.IndexByte(rest, '/'); {
		case len(rest) == 0:
			if request.Token == "" {
				page.Self = &listing.Entry{Key: key, Kind: listing.KindObject}
			}
		case slash >= 0:
			child := key[:len(request.Prefix)+slash+1]
			if n := len(level); n == 0 || !bytes.Equal(level[n-1].Key, child) {
				level = append(level, listing.Entry{Key: child, Kind: listing.KindPrefix})
			}
		default:
			level = append(level, listing.Entry{Key: key, Kind: listing.KindObject})
		}
	}
	slices.SortFunc(level, func(a, b listing.Entry) int { return bytes.Compare(a.Key, b.Key) })
	from := 0
	if request.Token != "" {
		from, _ = strconv.Atoi(request.Token)
	}
	to := min(from+request.Limit, len(level))
	page.Entries = level[from:to]
	if to < len(level) {
		page.Next = strconv.Itoa(to)
	}

	return page, nil
}

func (run *memorySummaries) Summarize(_ context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	run.summaries++
	run.calls = append(run.calls, summarizeCall{targets: targets, options: options})
	markers := options.CountFolderMarkers
	summaries := make([]listing.TargetSummary, len(targets))
	for i, target := range targets {
		summary := &summaries[i]
		var counted []testRow
		groups := map[string][]testRow{}
		var order []string
		for _, item := range run.rows {
			key := []byte(item.Key)
			if bytes.Equal(key, target.Key) {
				summary.Self = &listing.Entry{Key: key, Kind: listing.KindObject}
				if !unsized(item.Size) {
					summary.Self.Size = item.Size
				}
			}
			if !bytes.Equal(key, target.Key) && !(target.Subtree && bytes.HasPrefix(key, target.Key)) {
				continue
			}
			counted = append(counted, item)
			name := fmt.Sprintf("%v/%d", classKey(item.StorageClass), band(item.Size, options.Split.SizeBounds))
			if groups[name] == nil {
				order = append(order, name)
			}
			groups[name] = append(groups[name], item)
		}
		summary.Totals = totalsOf(counted, markers)
		// Swath orders groups by class, none first, then by band.
		slices.SortFunc(order, func(a, b string) int {
			left, right := groups[a][0], groups[b][0]
			if (left.StorageClass == nil) != (right.StorageClass == nil) {
				if left.StorageClass == nil {
					return -1
				}
				return 1
			}
			if left.StorageClass != nil && *left.StorageClass != *right.StorageClass {
				return strings.Compare(*left.StorageClass, *right.StorageClass)
			}
			return band(left.Size, options.Split.SizeBounds) - band(right.Size, options.Split.SizeBounds)
		})
		for _, name := range order {
			first := groups[name][0]
			summary.Groups = append(summary.Groups, listing.Group{
				StorageClass: first.StorageClass,
				SizeBand:     band(first.Size, options.Split.SizeBounds),
				Totals:       totalsOf(groups[name], markers),
			})
		}
	}

	return summaries, listing.Evidence{}, nil
}

// classKey tells a class with no name from one named "".
func classKey(class *string) string {
	if class == nil {
		return "none"
	}
	return "=" + *class
}

// band is a size's band among bounds, -1 for none; 0 without bounds.
func band(size *int64, bounds []int64) int {
	if len(bounds) == 0 {
		return 0
	}
	if unsized(size) {
		return -1
	}
	at := 0
	for at < len(bounds) && *size >= bounds[at] {
		at++
	}
	return at
}

// unsized reports a test row's size that memoryRun scans as unknown.
func unsized(size *int64) bool { return size == nil || *size == unknownLength }

// totalsOf counts items as swath does: the sizes they have and how many
// lack one, a sum that overflows, the newest time, unknown when one lacks
// it, and with markers the objects of 0 bytes whose key ends in "/".
func totalsOf(items []testRow, markers bool) listing.Totals {
	totals := listing.Totals{Entries: int64(len(items))}
	var known uint64
	newest := int64(math.MinInt64)
	dated := len(items) > 0
	for _, item := range items {
		if item.LastModified == nil {
			dated = false
		} else {
			newest = max(newest, *item.LastModified)
		}
		if unsized(item.Size) {
			totals.SizeMissing++
			continue
		}
		if markers && *item.Size == 0 && strings.HasSuffix(item.Key, "/") {
			totals.FolderMarkers++
		}
		sum, carry := bits.Add64(known, uint64(*item.Size), 0)
		totals.BytesOverflow = totals.BytesOverflow || carry != 0 || sum > math.MaxInt64
		known = sum
	}
	if !totals.BytesOverflow && (totals.SizeMissing < totals.Entries || totals.Entries == 0) {
		sum := int64(known)
		totals.KnownBytes = &sum
	}
	if dated {
		at := time.UnixMicro(newest).UTC()
		totals.Newest = &at
	}

	return totals
}

// summarizedRuns returns run with Summaries over the same rows, and the
// summaries to count its calls.
func summarizedRun(run Run) (Run, *memorySummaries) {
	summaries := &memorySummaries{rows: run.Objects.(memoryRun)}
	run.Summaries = summaries
	return run, summaries
}

// A summary computed from the counts of each child and registered path
// is the scanned one, field for field: scopes at and below the root and
// absent, the object at the scope's own key and at a child's, literal
// empty components, unsized objects and times, classes with no name and
// named "", minimums with sizes at, below and above them, minimums of 1,
// 0 and below, and repeated, registrations
// nested, exact beside a folder, repeated, above the scope and outside
// it, and each ranking and child limit. Keys that end in "/" are often
// empty, so folder markers are at several depths, at the scope's own key
// and at a child's, beside empty objects of other names, objects of bytes
// that end in "/" and unsized ones. Each report takes one Summarize of its
// scope, its children and the registered paths below it, and one more
// exactly when a child of its scope holds an object of 0 bytes.
func TestSummarizedMatchesScan(t *testing.T) {
	keys := []string{
		"a/", "a//x", "a/b", "a/b/", "a/b/c", "a/b/c/d", "a/b/c/d/", "a/b/e/", "a/c/x", "ab/c",
		"x", "y.txt", "z/", "z/1", "z/2/3", "m/n/", "m/n/o/p", "/lead",
	}
	classes := []*string{nil, ptr(""), ptr("STANDARD"), ptr("STANDARD_IA"), ptr("GLACIER")}
	sizes := []int64{0, 1, 4, 5, 6, 127, 128, 129, 40959, 40960, 1 << 20}
	registrations := [][]Registration{
		nil,
		{{Path: "a/", Description: "a"}},
		{{Path: ""}, {Path: "a/"}, {Path: "a/b/"}, {Path: "a/b"}, {Path: "a/b/c/"}},
		{{Path: "a/b/", Description: "first"}, {Path: "a/b/", Description: "second"}, {Path: "z/"}},
		{{Path: "a/b/e/", Description: "deep"}, {Path: "x"}, {Path: "ab/"}, {Path: "q/"}},
		{{Path: "a/"}, {Path: "a/b/", MountedRoot: true}, {Path: "a/b/c/"}},
	}
	minimums := []map[string]int64{
		nil,
		{"STANDARD_IA": 128},
		{"STANDARD_IA": 128, "GLACIER": 40960, "": 5, "STANDARD": 128, "ZERO": 0, "NEGATIVE": -3},
		{"": 1, "STANDARD": 0, "STANDARD_IA": -3, "GLACIER": 1},
	}
	rng := rand.New(rand.NewSource(7))
	var marked int
	var calls [3]int // reports by their number of Summarize calls
	for round := range 40 {
		var rows []testRow
		for _, key := range keys {
			if rng.Intn(4) == 0 {
				continue
			}
			size := sizes[rng.Intn(len(sizes))]
			if strings.HasSuffix(key, "/") && rng.Intn(2) == 0 {
				size = 0
			}
			age := time.Duration(rng.Intn(1000)) * time.Hour
			if rng.Intn(5) == 0 {
				age = 70 * 365 * 24 * time.Hour // before 1970
			}
			item := row(key, size, age, "")
			item.StorageClass = classes[rng.Intn(len(classes))]
			if rng.Intn(6) == 0 {
				item.Size = new(unknownLength)
			}
			if rng.Intn(6) == 0 {
				item.LastModified = nil
			}
			rows = append(rows, item)
		}
		for _, scope := range []string{"", "a/", "a/b/", "z/", "absent/"} {
			for _, top := range []int{0, 1, math.MaxInt} {
				request := Request{
					Scope:         scope,
					TopChildren:   top,
					ChildDepth:    rng.Intn(2),
					Ranking:       []Ranking{RankByBytes, RankByObjects}[rng.Intn(2)],
					Registrations: registrations[rng.Intn(len(registrations))],
					ClassMinimums: minimums[rng.Intn(len(minimums))],
				}
				name := fmt.Sprintf("round %d scope %q top %d", round, scope, top)
				scanned, err := Compute(context.Background(), writeRun(t, rows), request)
				if err != nil {
					t.Fatalf("%s: scan: %v", name, err)
				}
				run, summaries := summarizedRun(writeRun(t, rows))
				got, err := Compute(context.Background(), run, request)
				if err != nil {
					t.Fatalf("%s: summarized: %v", name, err)
				}
				if want := wantSummaries(rows, request); summaries.summaries != want {
					t.Fatalf("%s: %d Summarize calls, want %d", name, summaries.summaries, want)
				}
				if !reflect.DeepEqual(got, scanned) {
					t.Fatalf("%s, %+v:\nsummarized %+v\nscanned    %+v", name, request, got, scanned)
				}
				if scanned.TotalMarkers > 0 {
					marked++
				}
				calls[summaries.summaries]++
			}
		}
	}
	if marked == 0 || calls[1] == 0 || calls[2] == 0 {
		t.Fatalf("%d reports with folder markers, and %v with each number of Summarize calls: want some of each", marked, calls)
	}
}

// wantSummaries is how many Summarize calls a summarized report over rows
// makes: one for its scope, the scope's children and the registered paths
// below it, and one more for its folder markers when a child of the scope
// holds an object of 0 bytes.
func wantSummaries(rows []testRow, request Request) int {
	for _, item := range rows {
		rest, ok := strings.CutPrefix(item.Key, request.Scope)
		if ok && strings.Contains(rest, "/") && !unsized(item.Size) && *item.Size == 0 {
			return 2
		}
	}
	return 1
}

// A summarized report counts folder markers as the scan does, reading keys
// in a last Summarize only for the children that hold an object of 0
// bytes: none for empty objects directly in the scope or a marker at the
// scope's own key alone, which the counts answer, and only the children
// with one otherwise.
func TestSummarizedReadsKeysOnlyWhereAnObjectIsEmpty(t *testing.T) {
	unsizedMarker := row("u/", 0, 0, "")
	unsizedMarker.Size = new(unknownLength)
	base := []testRow{row("a/", 3, 0, ""), row("a/b", 5, 0, ""), row("c", 0, 0, ""), row("d/e", 7, 0, ""), unsizedMarker}
	for _, test := range []struct {
		name    string
		scope   string
		rows    []testRow
		marked  []string // the children whose keys the second Summarize reads
		markers int64
	}{
		{"no empty object below the scope's level", "", base, nil, 0},
		{"an empty object that is no marker", "", append(slices.Clone(base), row("d/f", 0, 0, "")), []string{"d/"}, 0},
		{"markers at a child's key and deeper", "", append(slices.Clone(base), row("d/", 0, 0, ""), row("m/n/", 0, 0, ""), row("m/n/o/", 0, 0, "")), []string{"d/", "m/"}, 3},
		{"a marker at the scope's own key", "d/", append(slices.Clone(base), row("d/", 0, 0, "")), nil, 1},
		{"a marker at the scope's key and below", "m/", []testRow{row("m/", 0, 0, ""), row("m/x", 0, 0, ""), row("m/n/", 0, 0, ""), row("m/p/q", 1, 0, "")}, []string{"m/n/"}, 2},
	} {
		request := Request{Scope: test.scope}
		scanned, err := Compute(context.Background(), writeRun(t, test.rows), request)
		if err != nil {
			t.Fatal(err)
		}
		run, summaries := summarizedRun(writeRun(t, test.rows))
		got, err := Compute(context.Background(), run, request)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, scanned) || got.TotalMarkers != test.markers || got.ScopedMarkers != test.markers {
			t.Fatalf("%s: summarized %+v\nscanned %+v\nwant %d markers", test.name, got, scanned, test.markers)
		}
		counts := summaries.calls
		if last := counts[len(counts)-1]; last.options.CountFolderMarkers {
			counts = counts[:len(counts)-1]
		}
		var marked []string
		if len(counts) < len(summaries.calls) {
			last := summaries.calls[len(counts)]
			if len(last.options.Split.SizeBounds) > 0 || last.options.Split.StorageClass {
				t.Fatalf("%s: last Summarize options %+v, want the folder markers alone", test.name, last.options)
			}
			for _, target := range last.targets {
				if !target.Subtree {
					t.Fatalf("%s: last Summarize target %+v, want a subtree", test.name, target)
				}
				marked = append(marked, string(target.Key))
			}
		}
		for _, call := range counts {
			if call.options.CountFolderMarkers {
				t.Fatalf("%s: a Summarize before the last reads every key for folder markers", test.name)
			}
		}
		if want := wantSummaries(test.rows, request); len(summaries.calls) != want || !slices.Equal(marked, test.marked) {
			t.Fatalf("%s: %d Summarize calls reading the keys of %q, want %d reading %q", test.name, len(summaries.calls), marked, want, test.marked)
		}
	}
}

// A request for more than the summary, or for a Filesystem, is scanned.
func TestSummarizedOnlyTheSummary(t *testing.T) {
	rows := []testRow{row("a/b", 1, 0, ""), row("a/c/d", 2, time.Hour, "")}
	for name, request := range map[string]Request{
		"a panel":     {Parts: PartSizes},
		"a filter":    {Filter: Filter{Types: []string{}}},
		"largest":     {Largest: true},
		"depth two":   {ChildDepth: 2},
		"collapse":    {CollapseSingleChild: true},
		"filesystem":  {FilesystemMeasures: true},
		"components":  {Components: true},
		"nothing":     {Filter: Filter{Nothing: true}},
		"modified":    {Filter: Filter{Modified: &Range[time.Time]{}}},
		"tagged only": {Filter: Filter{Tags: []TagFilter{{Key: "k"}}}},
	} {
		run, summaries := summarizedRun(writeRun(t, rows))
		if _, err := Compute(context.Background(), run, request); err != nil && name != "filesystem" && name != "components" {
			t.Fatalf("%s: %v", name, err)
		}
		if summaries.summaries != 0 || summaries.pages != 0 && !request.CollapseSingleChild {
			t.Fatalf("%s: %d pages and %d summaries read, want a scan", name, summaries.pages, summaries.summaries)
		}
	}
}

// A sum that overflows, which the scan wraps and Summarize does not give,
// is scanned after its Summarize, with the scan's result; billable
// bytes that wrap, from sizes that do not, are summarized and wrap as the
// scan's. A scope with exactly summaryEntryLimit entries directly in it is
// summarized, one with more is scanned without a Summarize, and one with
// more registered paths below it is scanned without a read.
func TestSummarizedFallsBackToTheScan(t *testing.T) {
	nested := func(n int) []testRow {
		rows := make([]testRow, 0, n)
		for i := range n {
			rows = append(rows, row(fmt.Sprintf("d%06d/x", i), int64(i), 0, ""))
		}
		return rows
	}
	flat := func(n int) []testRow {
		rows := make([]testRow, 0, n)
		for i := range n {
			rows = append(rows, row(fmt.Sprintf("f%06d", i), 1, 0, ""))
		}
		return rows
	}
	for _, test := range []struct {
		name      string
		rows      []testRow
		minimums  map[string]int64
		paged     bool
		summaries int
		scanned   bool
	}{
		{"overflow", []testRow{row("a/b", math.MaxInt64, 0, ""), row("a/c", 2, 0, "")}, nil, true, 1, true},
		{"billable wraps", []testRow{row("a/b", 1, 0, "IA"), row("a/c", 1, 0, "IA")}, map[string]int64{"IA": math.MaxInt64}, true, 1, false},
		{"at the limit", flat(summaryEntryLimit), nil, true, 1, false},
		{"above the limit", flat(summaryEntryLimit + 1), nil, true, 0, true},
		{"more registered paths than the limit", flat(10), nil, false, 0, true},
		{"children over many pages", nested(summaryPageEntries + 5), nil, true, 2, false},
	} {
		request := Request{ClassMinimums: test.minimums}
		if test.name == "more registered paths than the limit" {
			for i := range summaryEntryLimit + 1 {
				request.Registrations = append(request.Registrations, Registration{Path: fmt.Sprintf("r%06d/", i)})
			}
		}
		scanned, err := Compute(context.Background(), writeRun(t, test.rows), request)
		if err != nil {
			t.Fatal(err)
		}
		run, summaries := summarizedRun(writeRun(t, test.rows))
		scans := 0
		run.Objects = countedScans{Scanner: run.Objects, scans: &scans}
		got, err := Compute(context.Background(), run, request)
		if err != nil {
			t.Fatal(err)
		}
		if paged := summaries.pages > 0; paged != test.paged || summaries.summaries != test.summaries {
			t.Fatalf("%s: %d pages, %d Summarize calls, want pages %t and %d calls", test.name, summaries.pages, summaries.summaries, test.paged, test.summaries)
		}
		if scanned := scans > 0; scanned != test.scanned {
			t.Fatalf("%s: %d scans, want a scan %t", test.name, scans, test.scanned)
		}
		if !reflect.DeepEqual(got, scanned) {
			t.Fatalf("%s: summarized %+v, scanned %+v", test.name, got, scanned)
		}
	}
}

// A report is summarized only when its scope holds SummaryTargetRows rows
// for each target, which its Rows says before any Summarize: with fewer for
// its registered paths below it, it is scanned before its level is paged;
// with fewer once its children are counted too, after; and with as many,
// one Summarize counts the scope, its children and its registered paths, so
// that the values under the scope are read once. A Run with no SummaryTargetRows summarizes whatever the rows.
func TestSummarizedOnlyWhereCheaperThanTheScan(t *testing.T) {
	var rows []testRow
	for i := range 2 * SummaryTargetRows {
		rows = append(rows, row(fmt.Sprintf("a/%06d", i), 1, 0, ""))
	}
	for _, test := range []struct {
		name          string
		registrations []Registration
		targetRows    int64
		paged         bool
		targets       [][]string // each Summarize call's targets
		scanned       bool
	}{
		{"as many rows as its targets need", nil, SummaryTargetRows, true, [][]string{{"", "a/"}}, false},
		{"a registered path above or at the scope", []Registration{{Path: ""}}, SummaryTargetRows, true, [][]string{{"", "a/"}}, false},
		{"a registered path at a child", []Registration{{Path: "a/"}}, SummaryTargetRows, true, [][]string{{"", "a/"}}, false},
		{"fewer once its children are counted", []Registration{{Path: "a/r/"}}, SummaryTargetRows, true, nil, true},
		{"fewer for its registered paths", []Registration{{Path: "a/r/"}, {Path: "a/s"}}, SummaryTargetRows, false, nil, true},
		{"no bound", []Registration{{Path: "a/r/"}, {Path: "a/s"}}, 0, true, [][]string{{"", "a/", "a/r/", "a/s"}}, false},
	} {
		request := Request{Registrations: test.registrations}
		scanned, err := Compute(context.Background(), writeRun(t, rows), request)
		if err != nil {
			t.Fatal(err)
		}
		run, summaries := summarizedRun(writeRun(t, rows))
		run.SummaryTargetRows = test.targetRows
		scans := 0
		run.Objects = countedScans{Scanner: run.Objects, scans: &scans}
		got, err := Compute(context.Background(), run, request)
		if err != nil {
			t.Fatal(err)
		}
		var targets [][]string
		for _, call := range summaries.calls {
			var keys []string
			for _, target := range call.targets {
				keys = append(keys, string(target.Key))
			}
			targets = append(targets, keys)
		}
		if paged := summaries.pages > 0; paged != test.paged || !reflect.DeepEqual(targets, test.targets) || (scans > 0) != test.scanned || !slices.Equal(summaries.counted, []string{""}) {
			t.Fatalf("%s: %d pages, Rows of %q, Summarize targets %q and %d scans; want pages %t, Rows of the scope alone, targets %q and a scan %t",
				test.name, summaries.pages, summaries.counted, targets, scans, test.paged, test.targets, test.scanned)
		}
		if !reflect.DeepEqual(got, scanned) {
			t.Fatalf("%s: summarized %+v, scanned %+v", test.name, got, scanned)
		}
	}
}

// One Summarize gives every figure of a report whose children are cut: the
// total and the registered paths count the children outside the returned
// ones, and the direct files are those below no child.
func TestSummarizedTotalsCountChildrenLeftOut(t *testing.T) {
	run, summaries := summarizedRun(writeRun(t, []testRow{
		row("s/a/1", 100, 0, "IA"), row("s/a/2", 200, 0, ""), row("s/b/1", 10, 0, "IA"),
		row("s/c/1", 5, 0, ""), row("s/file", 7, 0, ""), row("t/x", 1000, 0, ""),
	}))
	got, err := Compute(context.Background(), run, Request{
		Scope: "s/", TopChildren: 1, ChildDepth: 1,
		Registrations: []Registration{{Path: "s/b/"}, {Path: "t/"}},
		ClassMinimums: map[string]int64{"IA": 128},
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(summaries.calls) != 1 {
		t.Fatalf("%d Summarize calls, want 1", len(summaries.calls))
	}
	var targets []string
	for _, target := range summaries.calls[0].targets {
		targets = append(targets, string(target.Key))
	}
	if want := []string{"s/", "s/a/", "s/b/", "s/c/"}; !slices.Equal(targets, want) {
		t.Fatalf("Summarize targets %q, want %q", targets, want)
	}
	if got.Total.Objects != 5 || got.Total.Bytes != 322 || got.Direct.Objects != 1 || got.Direct.Bytes != 7 {
		t.Errorf("total %+v, direct %+v; want 5 objects of 322 bytes, and 1 of 7", got.Total, got.Direct)
	}
	if len(got.Children) != 1 || got.Children[0].Label != "a/" || got.Children[0].Bytes != 300 || got.OtherChildren != 2 || got.Other.Bytes != 15 {
		t.Errorf("children %+v and %d others %+v; want a/ of 300 bytes and 2 others of 15", got.Children, got.OtherChildren, got.Other)
	}
	if got.Unregistered.Objects != 4 || got.Unregistered.Bytes != 312 {
		t.Errorf("unregistered %+v, want 4 objects of 312 bytes", got.Unregistered)
	}
}

// countedScans counts the scans of a Scanner.
type countedScans struct {
	Scanner
	scans *int
}

func (objects countedScans) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(Batch) error) error {
	*objects.scans++
	return objects.Scanner.ScanBatches(ctx, prefix, workers, fn)
}

func ptr[T any](value T) *T { return &value }

// A Summarize that fails fails the report, without a scan.
func TestSummarizedReadFailure(t *testing.T) {
	failure := errors.New("refused")
	run, _ := summarizedRun(writeRun(t, []testRow{row("a/b", 1, 0, "")}))
	run.Summaries = failingSummaries{Summarizer: run.Summaries, err: failure}
	scans := 0
	run.Objects = countedScans{Scanner: run.Objects, scans: &scans}
	if _, err := Compute(context.Background(), run, Request{}); !errors.Is(err, failure) || scans != 0 {
		t.Fatalf("error %v after %d scans, want the Summarize failure and none", err, scans)
	}
}

// failingSummaries pages as Summarizer does and fails every Summarize.
type failingSummaries struct {
	Summarizer
	err error
}

func (run failingSummaries) Summarize(context.Context, []listing.Target, listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	return nil, listing.Evidence{}, run.err
}

// A folder whose only times are outside the years 1 to 9999, which RFC
// 3339 cannot carry, has no newest time, as a scanned one has none
// (entryBatch.LastModified); memoryRun does not apply that rule, so the
// result is checked directly.
func TestSummarizedLeavesUnwritableTimesUnknown(t *testing.T) {
	late := row("a/x", 1, 0, "")
	late.LastModified = ptr(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro())
	early := row("b/y", 1, 0, "")
	early.LastModified = ptr(time.Date(0, 6, 1, 0, 0, 0, 0, time.UTC).UnixMicro())
	run, _ := summarizedRun(writeRun(t, []testRow{late, early, row("c/z", 1, 0, "")}))
	got, err := Compute(context.Background(), run, Request{})
	if err != nil {
		t.Fatal(err)
	}
	for _, child := range got.Children {
		if dated := child.Newest != nil; dated != (child.Label == "c/") {
			t.Errorf("%s: newest %v", child.Label, child.Newest)
		}
	}
}
