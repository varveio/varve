// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// deepRows is a listing with a folder of many objects (big/), folders
// nested under it, a folder of one object, keys at folder boundaries
// ("big" and "big0" around big/, a folder marker, "big/003!/a" beside
// big/003/, empty segments), and folders of about
// minimum objects, so that some reach a minimum and some do not.
func deepRows() []testRow {
	var rows []testRow
	add := func(key string, size int64) {
		rows = append(rows, row(key, size, time.Duration(len(key))*time.Hour, []string{"", "STANDARD", "NEARLINE"}[len(key)%3]))
	}
	add("big", 1)
	add("big/", 0)
	for index := range 300 {
		add(fmt.Sprintf("big/%03d/x.%d", index%7, index), int64(index))
		add(fmt.Sprintf("big/%03d/y/%d.parquet", index%7, index), int64(index*3))
	}
	for index := range 40 {
		add(fmt.Sprintf("big/z/%02d/deep/%d.csv", index%4, index), int64(index))
	}
	// Keys that sort among a folder's without being in it, an empty
	// segment and a key under the root's empty segment.
	for _, key := range []string{"big/003", "big/003!/a", "big/003-b/c", "big/003.d/e", "big//x", "big//y/z", "/lead", "//twice"} {
		add(key, 5)
	}
	add("big0", 2)
	add("one/only.txt", 9)
	for index := range 12 {
		add(fmt.Sprintf("q/%02d/k", index), 1)
		add(fmt.Sprintf("q/r/%02d", index), 1)
	}
	rows = append(rows, figureRows()...)
	slices.SortFunc(rows, func(left, right testRow) int { return strings.Compare(left.Key, right.Key) })
	return rows
}

func figuresJSON(t *testing.T, figures Figures) string {
	t.Helper()
	data, err := json.Marshal(figures)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The figures do not depend on how the listing is cut into ranges: one
// range, a range for each object, a cut inside the largest folder, a cut
// right before and right after a folder, and cuts at random places all
// give byte-identical figures, with or without a folder minimum, and
// whatever the objects a range logs before it counts a folder in full.
func TestFiguresDoNotDependOnRanges(t *testing.T) {
	previous := lightObjects
	defer func() { lightObjects = previous }()
	for _, light := range []int{previous, 1, 2, 5, 64} {
		lightObjects = light
		figuresDoNotDependOnRanges(t)
	}
}

func figuresDoNotDependOnRanges(t *testing.T) {
	rows := deepRows()
	paths := append(slices.Clone(figurePaths), "big/003/", "q/r/")
	index := func(key string) int {
		return slices.IndexFunc(rows, func(item testRow) bool { return item.Key == key })
	}
	random := rand.New(rand.NewPCG(1, 2))
	cuts := map[string][]int{
		"one range":          nil,
		"inside big/":        {index("big/") + 100},
		"before big/":        {index("big/")},
		"after big/":         {index("big0")},
		"at big/003/":        {index("big/003/x.3")},
		"one object a range": {},
	}
	for at := 1; at < len(rows); at++ {
		cuts["one object a range"] = append(cuts["one object a range"], at)
	}
	for trial := range 20 {
		var some []int
		for range 1 + random.IntN(12) {
			some = append(some, 1+random.IntN(len(rows)-1))
		}
		slices.Sort(some)
		cuts[fmt.Sprintf("random %d", trial)] = slices.Compact(some)
	}

	for _, minimum := range []int64{0, 13, 100} {
		request := FiguresRequest{Paths: paths, ClassMinimums: figureMinimums, Reference: published, FolderMinimum: minimum}
		lightest := lightObjects
		lightObjects = 1 << 20
		want, err := AnalyzeInventory(t.Context(), cutRun{rows: rows}, request)
		lightObjects = lightest
		if err != nil {
			t.Fatal(err)
		}
		wantJSON := figuresJSON(t, want)
		for name, at := range cuts {
			got, err := AnalyzeInventory(t.Context(), cutRun{rows: rows, cuts: at}, request)
			if err != nil {
				t.Fatal(err)
			}
			if gotJSON := figuresJSON(t, got); gotJSON != wantJSON {
				t.Errorf("minimum %d, %s: figures differ from one range's\n%s\nwant\n%s", minimum, name, gotJSON, wantJSON)
			}
		}
	}
}

// bruteFolders counts every folder of rows, a key prefix ending in "/"
// but the root, by brute force.
func bruteFolders(rows []testRow) map[string]int64 {
	counts := map[string]int64{}
	for _, item := range rows {
		for at, char := range item.Key {
			if char == '/' {
				counts[item.Key[:at+1]]++
			}
		}
	}
	return counts
}

// The folders a build finds are those a count of every folder finds, at
// a minimum, one less, half of it and one less than half: each with its
// objects, and each a path of the figures beside the registered ones. Each
// path's own objects and profile are then those of a usage report of the
// listing with those registered paths.
func TestFiguresFindEveryFolderOfAMinimum(t *testing.T) {
	rows := deepRows()
	counts := bruteFolders(rows)
	for _, minimum := range []int64{40, 39, 20, 19, 2} {
		figures, err := AnalyzeInventory(t.Context(), cutRun{rows: rows, cuts: []int{50, 51, 300, 600}}, FiguresRequest{Paths: figurePaths, ClassMinimums: figureMinimums, Reference: published, FolderMinimum: minimum})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]int64{}
		for folder, objects := range counts {
			if objects >= minimum {
				want[folder] = objects
			}
		}
		if !maps.Equal(figures.Folders, want) {
			t.Errorf("minimum %d: folders %v, want %v", minimum, figures.Folders, want)
		}
		paths := append([]string{""}, figurePaths...)
		paths = append(paths, slices.Collect(maps.Keys(want))...)
		slices.Sort(paths)
		if got := slices.Sorted(maps.Keys(figures.Paths)); !slices.Equal(got, slices.Compact(paths)) {
			t.Errorf("minimum %d: paths %q, want %q", minimum, got, slices.Compact(paths))
		}
		checkOwnFigures(t, rows, figures)
	}
}

// checkOwnFigures checks that each path's own objects and whole subtree are
// those of a usage report of the listing that registers every path of the
// figures.
func checkOwnFigures(t *testing.T, rows []testRow, figures Figures) {
	t.Helper()
	for _, mismatch := range ownFiguresMismatches(t, rows, figures) {
		t.Error(mismatch)
	}
}

// ownFiguresMismatches are the paths of figures whose own objects or whole
// subtree are not those checkOwnFigures expects, each described.
func ownFiguresMismatches(t *testing.T, rows []testRow, figures Figures) []string {
	t.Helper()
	var mismatches []string
	var registrations []Registration
	for path := range figures.Paths {
		registrations = append(registrations, Registration{Path: path})
	}
	run := writeRun(t, rows)
	result, err := Compute(t.Context(), run, Request{TopChildren: 1000, Registrations: registrations, ClassMinimums: figureMinimums, Reference: published})
	if err != nil {
		t.Fatal(err)
	}
	owned := map[string]Measure{}
	for _, registered := range result.Registered {
		owned[registered.Path] = registered.Own
	}
	// The report lists the largest registeredRows paths: one it leaves out
	// owns nothing, unless the list is full. Each object is owned once, so
	// the paths' own totals sum to the listing's, those left out included.
	full := len(result.Registered) == registeredRows
	var sum Measure
	for path, figure := range figures.Paths {
		sum.merge(figure.Own.Measure)
		if want, listed := owned[path]; (listed || !full) && figure.Own.Measure != want {
			mismatches = append(mismatches, fmt.Sprintf("own of %q = %+v, want %+v", path, figure.Own.Measure, want))
		}
		if !strings.HasSuffix(path, "/") {
			continue
		}
		scoped, err := Compute(t.Context(), run, Request{Scope: path, Registrations: registrations, ClassMinimums: figureMinimums, Reference: published})
		if err != nil {
			t.Fatal(err)
		}
		if want := profileCount(scoped.Total); figure.Profile.Total.ProfileCount != want {
			mismatches = append(mismatches, fmt.Sprintf("profile of %q = %+v, want %+v", path, figure.Profile.Total.ProfileCount, want))
		}
	}
	if sum != result.Total {
		mismatches = append(mismatches, fmt.Sprintf("own of every path = %+v, want the listing's %+v", sum, result.Total))
	}
	return mismatches
}

// The check of own totals refuses a path that owns no object given one,
// as the root is when a/ below it owns a/x.
func TestCheckOwnFiguresRefusesAnObjectOwnedTwice(t *testing.T) {
	rows := []testRow{row("a/x", 1, time.Hour, "")}
	figures, err := AnalyzeInventory(t.Context(), cutRun{rows: rows}, FiguresRequest{Paths: []string{"a/"}, ClassMinimums: figureMinimums, Reference: published})
	if err != nil {
		t.Fatal(err)
	}
	if mismatches := ownFiguresMismatches(t, rows, figures); len(mismatches) != 0 {
		t.Fatal(mismatches)
	}
	root := figures.Paths[""]
	root.Own.Objects++
	root.Own.Bytes++
	figures.Paths[""] = root
	if len(ownFiguresMismatches(t, rows, figures)) == 0 {
		t.Error("the root owning a/x beside a/ passed the check")
	}
}

// keySample is a sample that keeps every key, to check whose objects a
// build gives each sample.
type keySample struct{ keys []string }

func (sample *keySample) Add(key []byte, _ int64) error {
	sample.keys = append(sample.keys, string(key))
	return nil
}

func (*keySample) Kept() {}

func (sample *keySample) Merge(other FolderSample) error {
	sample.keys = append(sample.keys, other.(*keySample).keys...)
	return nil
}

func sampledKeys(figures Figures) map[string][]string {
	keys := map[string][]string{}
	for path, figure := range figures.Paths {
		if figure.Sample != nil {
			keys[path] = slices.Sorted(slices.Values(figure.Sample.(*keySample).keys))
		}
	}
	return keys
}

// Taking paths out of figures after the build (Figures.Fold) gives the
// figures, and the samples of own objects, of a build without them: their
// own objects join the nearest path above that stays.
func TestFiguresFoldPathsAfterTheBuild(t *testing.T) {
	rows := deepRows()
	request := FiguresRequest{
		Paths: figurePaths, ClassMinimums: figureMinimums, Reference: published, FolderMinimum: 20,
		Sample: func() FolderSample { return &keySample{} },
	}
	built, err := AnalyzeInventory(t.Context(), cutRun{rows: rows, cuts: []int{100, 400}}, request)
	if err != nil {
		t.Fatal(err)
	}
	remove := []string{"big/", "big/z/", "a/b/", "a/x.txt"}
	if err := built.Fold(remove); err != nil {
		t.Fatal(err)
	}

	var stay []string
	for path := range built.Paths {
		stay = append(stay, path)
	}
	request.Paths, request.FolderMinimum = stay, 0
	want, err := AnalyzeInventory(t.Context(), cutRun{rows: rows}, request)
	if err != nil {
		t.Fatal(err)
	}
	built.Folders = nil
	if got, wantJSON := figuresJSON(t, built), figuresJSON(t, want); got != wantJSON {
		t.Errorf("folded figures\n%s\nwant\n%s", got, wantJSON)
	}
	if got, wantKeys := sampledKeys(built), sampledKeys(want); !maps.EqualFunc(got, wantKeys, slices.Equal) {
		t.Errorf("folded samples %v, want %v", got, wantKeys)
	}
}

// failingRange fails after its first batch, or blocks until its context
// ends.
type failingRange struct {
	rows  []testRow
	fail  error
	block bool
}

func (read failingRange) Scan(ctx context.Context, fn func(Batch) error) error {
	if err := fn(lendBatch(read.rows, nil)); err != nil {
		return err
	}
	if read.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return read.fail
}

type failingListing []OrderedRange

func (ranges failingListing) Ranges(context.Context, int) ([]OrderedRange, error) {
	return ranges, nil
}

// A range that fails fails the build with its error and stops the others;
// a canceled build returns its context's error; keys out of order in a
// range fail it, in one batch or between two.
func TestFiguresFailWithARange(t *testing.T) {
	rows := deepRows()
	broken := errors.New("a range could not be read")
	listing := failingListing{failingRange{rows: rows[:10], block: true}, failingRange{rows: rows[10:20], fail: broken}}
	if _, err := AnalyzeInventory(t.Context(), listing, FiguresRequest{}); !errors.Is(err, broken) {
		t.Errorf("a failing range: %v, want %v", err, broken)
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	if _, err := AnalyzeInventory(ctx, failingListing{failingRange{rows: rows[:10], block: true}}, FiguresRequest{}); !errors.Is(err, context.Canceled) {
		t.Errorf("a canceled build: %v, want %v", err, context.Canceled)
	}

	reversed := slices.Clone(rows[:5])
	slices.Reverse(reversed)
	if _, err := AnalyzeInventory(t.Context(), cutRun{rows: reversed}, FiguresRequest{}); !errors.Is(err, ErrInvalidObject) {
		t.Errorf("keys out of order: %v, want %v", err, ErrInvalidObject)
	}

	ascending := make([]testRow, 1024, 1025)
	for index := range ascending {
		ascending[index] = row(fmt.Sprintf("%04d", index), 1, time.Hour, "")
	}
	between := append(ascending, row("1023", 1, time.Hour, ""))
	if _, err := AnalyzeInventory(t.Context(), rangesListing{memoryRange(between)}, FiguresRequest{}); !errors.Is(err, ErrInvalidObject) {
		t.Errorf("a key repeated in the next batch: %v, want %v", err, ErrInvalidObject)
	}
}

// rangesListing is a listing read in the ranges given, as they are.
type rangesListing []OrderedRange

func (ranges rangesListing) Ranges(context.Context, int) ([]OrderedRange, error) {
	return ranges, nil
}

func keyRows(keys ...string) memoryRange {
	var rows []testRow
	for _, key := range keys {
		rows = append(rows, row(key, 1, time.Hour, ""))
	}
	return rows
}

// Keys must ascend across ranges as within one: a key repeated across a
// cut, or a range that begins before the last key of the range before
// it, an empty range between them or not, fails the build as one range
// of the same keys does, counted or only observed; so does the empty key
// twice.
func TestFiguresRefuseRangesOutOfOrder(t *testing.T) {
	for name, listing := range map[string]rangesListing{
		"a key repeated across the cut": {keyRows("a/0", "a/1"), keyRows("a/1", "a/2")},
		"a range that begins before":    {keyRows("a/0", "b/0", "c/0"), keyRows("b/1", "z/0")},
		"past an empty range":           {keyRows("a/0", "b/0"), keyRows(), keyRows("a/5")},
		"the empty key repeated":        {keyRows(""), keyRows("")},
	} {
		for _, request := range []FiguresRequest{
			{Paths: []string{"a/1"}, FolderMinimum: 2},
			{ObserveOnly: true, Observe: func() FiguresObserver { return countingObserver{} }},
		} {
			if _, err := AnalyzeInventory(t.Context(), listing, request); !errors.Is(err, ErrInvalidObject) {
				t.Errorf("%s (observe only %t): %v, want %v", name, request.ObserveOnly, err, ErrInvalidObject)
			}
		}
	}
	if _, err := AnalyzeInventory(t.Context(), rangesListing{keyRows("a/0", "a/1"), keyRows(), keyRows("a/2")}, FiguresRequest{}); err != nil {
		t.Errorf("ascending ranges with an empty one between: %v", err)
	}
}

type countingObserver struct{}

func (countingObserver) Object([]byte, int64) error { return nil }

// Past FoundLimit a build keeps no figures of the folders it finds outside
// the registered paths, and only counts them, once each, a folder read in
// several ranges too; a folder whose name Nameable refuses it counts
// apart and never keeps.
func TestFiguresKeepFoundFoldersToTheLimit(t *testing.T) {
	var rows []testRow
	for folder := range 3000 {
		for _, name := range []string{"x", "y"} {
			rows = append(rows, row(fmt.Sprintf("f%04d/%s", folder, name), 1, time.Hour, ""))
		}
	}
	rows = append(rows, row("\xff/x", 1, time.Hour, ""))
	request := FiguresRequest{
		Paths:         []string{"f0007/"},
		FolderMinimum: 1,
		FoundLimit:    10,
		Nameable:      utf8.ValidString,
		Sample:        func() FolderSample { return &keySample{} },
	}
	figures, err := AnalyzeInventory(t.Context(), cutRun{rows: rows, cuts: []int{1001, 3001, 4501}}, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(figures.Paths) != 12 || len(figures.Folders) != 11 || figures.Unkept != 2989 || figures.Unnamed != 1 {
		t.Errorf("%d paths, %d folders, %d unkept, %d unnamed; want 12, 11 (10 found and f0007/), 2989 and 1",
			len(figures.Paths), len(figures.Folders), figures.Unkept, figures.Unnamed)
	}
	if root := figures.Paths[""]; root.Profile.Total.Files != 6001 || figures.Objects != 6001 {
		t.Errorf("root profile %d files of %d objects, want 6001", root.Profile.Total.Files, figures.Objects)
	}
	checkOwnFigures(t, rows, figures)
}
