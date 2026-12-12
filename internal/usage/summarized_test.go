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

// memorySummaries answers Page and Summarize over rows in key order, by
// swath's rules for an object store's inventory, and counts the calls.
type memorySummaries struct {
	rows      []testRow
	pages     int
	summaries int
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
		summary.Totals = totalsOf(counted)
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
				Totals:       totalsOf(groups[name]),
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
// lack one, a sum that overflows, and the newest time, unknown when one
// lacks it.
func totalsOf(items []testRow) listing.Totals {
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
// named "", minimums with sizes at, below and above them, registrations
// nested, exact beside a folder, repeated, above the scope and outside
// it, and each ranking and child limit.
func TestSummarizedMatchesScan(t *testing.T) {
	keys := []string{
		"a/", "a//x", "a/b", "a/b/", "a/b/c", "a/b/c/d", "a/b/e/", "a/c/x", "ab/c",
		"x", "y.txt", "z/", "z/1", "z/2/3", "m/n/o/p", "/lead",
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
	}
	rng := rand.New(rand.NewSource(7))
	for round := range 40 {
		var rows []testRow
		for _, key := range keys {
			if rng.Intn(4) == 0 {
				continue
			}
			size := sizes[rng.Intn(len(sizes))]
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
				if summaries.summaries != 1 {
					t.Fatalf("%s: %d Summarize calls, want 1", name, summaries.summaries)
				}
				if !reflect.DeepEqual(got, scanned) {
					t.Fatalf("%s, %+v:\nsummarized %+v\nscanned    %+v", name, request, got, scanned)
				}
			}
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
		if summaries.summaries != 0 || summaries.pages != 0 {
			t.Fatalf("%s: %d pages and %d summaries read, want a scan", name, summaries.pages, summaries.summaries)
		}
	}
}

// A sum that overflows, which the scan wraps and Summarize does not give,
// is scanned after one Summarize, with the scan's result; billable bytes
// that wrap, from sizes that do not, are summarized and wrap as the
// scan's. A scope with exactly summaryEntryLimit entries directly in it is
// summarized, and one with more is scanned without a Summarize.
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
		summaries int
		scanned   bool
	}{
		{"overflow", []testRow{row("a/b", math.MaxInt64, 0, ""), row("a/c", 2, 0, "")}, nil, 1, true},
		{"billable wraps", []testRow{row("a/b", 1, 0, "IA"), row("a/c", 1, 0, "IA")}, map[string]int64{"IA": math.MaxInt64}, 1, false},
		{"at the limit", flat(summaryEntryLimit), nil, 1, false},
		{"above the limit", flat(summaryEntryLimit + 1), nil, 0, true},
		{"more registered paths than the limit", flat(10), nil, 0, true},
		{"children over many pages", nested(summaryPageEntries + 5), nil, 1, false},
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
		if summaries.pages == 0 || summaries.summaries != test.summaries {
			t.Fatalf("%s: %d pages, %d Summarize calls, want some pages and %d", test.name, summaries.pages, summaries.summaries, test.summaries)
		}
		if scanned := scans > 0; scanned != test.scanned {
			t.Fatalf("%s: %d scans, want a scan %t", test.name, scans, test.scanned)
		}
		if !reflect.DeepEqual(got, scanned) {
			t.Fatalf("%s: summarized %+v, scanned %+v", test.name, got, scanned)
		}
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
