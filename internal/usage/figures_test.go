// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// figureRows is a small Bucket with nested registered paths, one of them
// an object's exact key and one holding nothing, objects under no
// registered path, several storage classes, objects without a length and
// without a time, and a folder marker.
func figureRows() []testRow {
	unsized := func(key, class string, age time.Duration) testRow {
		result := row(key, 0, age, class)
		result.Size = new(unknownLength)
		return result
	}
	undated := func(item testRow) testRow {
		item.LastModified = nil
		return item
	}
	return []testRow{
		row("a/b/c/1.parquet", 100, 2*time.Hour, "STANDARD"),
		row("a/b/c/2.PARQUET", 20_000, 40*24*time.Hour, "NEARLINE"),
		unsized("a/b/c/d/3.csv.gz", "NEARLINE", 3*time.Hour),
		row("a/b/4.txt", 0, 400*24*time.Hour, ""),
		row("a/b/", 0, 400*24*time.Hour, ""),
		row("a/x.txt", 5, time.Hour, "STANDARD"),
		row("a/x.txt.bak", 7, time.Hour, "STANDARD"),
		row("a/y/5.json", 3<<20, 100*24*time.Hour, "STANDARD_IA"),
		row("a/y/z/6.json", 70<<20, 200*24*time.Hour, "STANDARD_IA"),
		undated(row("a/7", 12, 0, "STANDARD")),
		row("top.bin", 70<<20, 10*24*time.Hour, ""),
		row("q/r/8.tif", 2_000, 50*24*time.Hour, "STANDARD"),
		undated(unsized("q/9", "", 0)),
		row("e", 1, time.Hour, "STANDARD"),
		row("m/", 0, 30*time.Hour, "STANDARD"),
		unsized("u/", "STANDARD", 5*time.Hour),
		row("n/m/", 0, 3*time.Hour, ""),
	}
}

var (
	figurePaths    = []string{"a/", "a/b/", "a/b/c/", "a/x.txt", "e/", "n/m/"}
	figureMinimums = map[string]int64{"STANDARD_IA": 128 << 10, "NEARLINE": 32 << 10}
)

func buildTestFigures(t *testing.T, workers int) Figures {
	t.Helper()

	run := writeRun(t, figureRows())
	figures, err := BuildFigures(t.Context(), run.Objects.(memoryRun), FiguresRequest{Paths: figurePaths, ClassMinimums: figureMinimums, Workers: workers, Reference: published})
	if err != nil {
		t.Fatal(err)
	}
	return figures
}

// Each registered path's profile and own figures are what a usage report
// of the path, by the same registered paths and class minimums, counts:
// its total, direct objects, size bands, extensions, storage classes and
// child folders, and each path's own objects.
func TestFiguresMatchTheUsageReport(t *testing.T) {
	figures := buildTestFigures(t, 3)
	if figures.Objects != int64(len(figureRows())) {
		t.Errorf("objects = %d, want %d", figures.Objects, len(figureRows()))
	}

	registrations := []Registration{{Path: ""}}
	for _, path := range figurePaths {
		registrations = append(registrations, Registration{Path: path})
	}
	run := writeRun(t, figureRows())
	for _, path := range append([]string{""}, figurePaths...) {
		got, ok := figures.Paths[path]
		if !ok {
			t.Fatalf("no figures for %q", path)
		}
		if !strings.HasSuffix(path, "/") && path != "" {
			continue
		}
		t.Run(path, func(t *testing.T) {
			result, err := Compute(t.Context(), run, Request{
				Scope:         path,
				TopChildren:   1000,
				Registrations: registrations,
				ClassMinimums: figureMinimums,
				Parts:         PartSizes | PartTypes | PartAges,
				Reference:     published,
			})
			if err != nil {
				t.Fatal(err)
			}
			profile := got.Profile

			if want := profileCount(result.Total); profile.Total.ProfileCount != want {
				t.Errorf("total = %+v, want %+v", profile.Total.ProfileCount, want)
			}
			if want := profileCount(BucketDirect(result.Direct, result.Children)); profile.Direct.ProfileCount != want {
				t.Errorf("direct = %+v, want %+v", profile.Direct, want)
			}
			for band, size := range result.Sizes {
				if want := profileGroup(size.Label, size.Measure); profile.Sizes[band] != want {
					t.Errorf("size band %d = %+v, want %+v", band, profile.Sizes[band], want)
				}
			}
			for band, age := range result.Ages {
				if want := profileGroup(age.Label, age.Measure); profile.Ages[band] != want {
					t.Errorf("age band %d = %+v, want %+v", band, profile.Ages[band], want)
				}
			}
			if profile.Extensions.Distinct != result.Types.Distinct {
				t.Errorf("distinct extensions = %d, want %d", profile.Extensions.Distinct, result.Types.Distinct)
			}
			for index, extension := range result.Types.Top {
				if want := profileGroup(extension.Label, extension.Measure); profile.Extensions.Top[index] != want {
					t.Errorf("extension %d = %+v, want %+v", index, profile.Extensions.Top[index], want)
				}
			}
			profileClassesOf := func(groups []ClassGroup) []ProfileClass {
				classes := []ProfileClass{}
				for _, class := range groups {
					classes = append(classes, ProfileClass{
						StorageClass: class.Label, Files: class.Objects, Bytes: class.Bytes, UnsizedFiles: class.Unsized,
						BillableBytes: class.Billable, FilesAtMinimum: class.AtMinimum, MinimumBytes: figureMinimums[class.Label],
					})
				}
				return classes
			}
			if classes := profileClassesOf(result.Classes); !slices.Equal(profile.Classes, classes) {
				t.Errorf("classes = %+v, want %+v", profile.Classes, classes)
			}
			direct := slices.Clone(result.DirectClasses)
			children := []ProfileChild{}
			for _, folder := range result.Children {
				if folder.SoleObject() {
					direct = append(direct, folder.Classes...)
					continue
				}
				// A child's folder markers are those of a usage report of it.
				inside, err := Compute(t.Context(), run, Request{Scope: path + folder.Label, Registrations: registrations, ClassMinimums: figureMinimums, Reference: published})
				if err != nil {
					t.Fatal(err)
				}
				children = append(children, ProfileChild{
					Name: folder.Label, ProfileMeasure: ProfileMeasure{ProfileCount: profileCount(folder.Measure), LastModifiedAt: folder.Newest},
					FolderMarkers: inside.ScopedMarkers, Exact: folder.Exact, Classes: profileClassesOf(folder.Classes),
				})
			}
			var directClasses []ProfileClass
			for _, class := range profileClassesOf(direct) {
				if at := slices.IndexFunc(directClasses, func(held ProfileClass) bool { return held.StorageClass == class.StorageClass }); at >= 0 {
					held := &directClasses[at]
					held.Files, held.Bytes, held.UnsizedFiles = held.Files+class.Files, held.Bytes+class.Bytes, held.UnsizedFiles+class.UnsizedFiles
					held.BillableBytes, held.FilesAtMinimum = held.BillableBytes+class.BillableBytes, held.FilesAtMinimum+class.FilesAtMinimum
					continue
				}
				directClasses = append(directClasses, class)
			}
			slices.SortFunc(directClasses, func(left, right ProfileClass) int {
				return cmp.Or(cmp.Compare(right.Bytes, left.Bytes), strings.Compare(left.StorageClass, right.StorageClass))
			})
			if !reflect.DeepEqual(profile.Direct.Classes, directClasses) && len(directClasses)+len(profile.Direct.Classes) > 0 {
				t.Errorf("direct classes = %+v, want %+v", profile.Direct.Classes, directClasses)
			}
			if !reflect.DeepEqual(profile.Children.Top, children) {
				t.Errorf("children = %+v, want %+v", profile.Children.Top, children)
			}
			if profile.Children.Folders != int64(len(children)) {
				t.Errorf("child folders = %d, want %d", profile.Children.Folders, len(children))
			}
			if profile.FolderMarkers != result.ScopedMarkers {
				t.Errorf("folder markers = %d, want %d", profile.FolderMarkers, result.ScopedMarkers)
			}

			for _, registered := range result.Registered {
				own := figures.Paths[registered.Path].Own
				if own.Measure != registered.Own {
					t.Errorf("own of %q = %+v, want %+v", registered.Path, own.Measure, registered.Own)
				}
			}
		})
	}
}

// Own figures of the small Bucket, path by path: an object belongs to its
// exact key's registration, then to the nearest folder registered above
// it, then to the root; an empty registered path owns a measured zero;
// a path owning an object with no time has no newest time.
func TestOwnFigures(t *testing.T) {
	figures := buildTestFigures(t, 2)
	want := map[string]Measure{
		"":        {Objects: 6, Bytes: 70<<20 + 2_000 + 1, Unsized: 2},
		"a/":      {Objects: 4, Bytes: 7 + 3<<20 + 70<<20 + 12},
		"a/b/":    {Objects: 2},
		"a/b/c/":  {Objects: 3, Bytes: 20_100, Unsized: 1},
		"a/x.txt": {Objects: 1, Bytes: 5},
		"e/":      {},
		"n/m/":    {Objects: 1},
	}
	for path, measure := range want {
		if got := figures.Paths[path].Own.Measure; got != measure {
			t.Errorf("own of %q = %+v, want %+v", path, got, measure)
		}
	}
	if len(figures.Paths) != len(want) {
		t.Errorf("paths = %d, want %d", len(figures.Paths), len(want))
	}

	if newest := figures.Paths["a/"].Own.Newest; newest != nil {
		t.Errorf("newest of a/ = %v, want none: it owns an undated object", newest)
	}
	if newest := figures.Paths["e/"].Own.Newest; newest != nil {
		t.Errorf("newest of e/ = %v, want none: it owns nothing", newest)
	}
	if newest := figures.Paths["a/b/c/"].Own.Newest; newest == nil || !newest.Equal(published.Add(-2*time.Hour)) {
		t.Errorf("newest of a/b/c/ = %v, want %v", newest, published.Add(-2*time.Hour))
	}

	classes := figures.Paths["a/b/c/"].Own.Classes
	wantClasses := []OwnClass{
		{ClassGroup: ClassGroup{Group: Group{Label: "NEARLINE", Measure: Measure{Objects: 2, Bytes: 20_000, Unsized: 1}}, Billable: 32 << 10, AtMinimum: 1}, Minimum: 32 << 10},
		{ClassGroup: ClassGroup{Group: Group{Label: "STANDARD", Measure: Measure{Objects: 1, Bytes: 100}}, Billable: 100}, Minimum: 0},
	}
	if !reflect.DeepEqual(classes, wantClasses) {
		t.Errorf("classes of a/b/c/ = %+v, want %+v", classes, wantClasses)
	}

	// The root's profile is every object; a/'s folds in the paths below,
	// its exact key's object among its direct ones.
	root := figures.Paths[""].Profile
	if root.Total.Files != int64(len(figureRows())) || root.Coverage.UnsizedFiles != 3 || root.Coverage.UndatedFiles != 2 {
		t.Errorf("root profile total %+v, coverage %+v", root.Total, root.Coverage)
	}
	a := figures.Paths["a/"].Profile
	if a.Direct.Files != 3 || a.Direct.Bytes != 24 || a.Total.Files != 10 {
		t.Errorf("a/ direct %+v, total %+v, want 3 direct of 10", a.Direct, a.Total)
	}
	if empty := figures.Paths["e/"].Profile; empty.Total.Files != 0 || len(empty.Children.Top) != 0 || empty.Coverage.State != "full" {
		t.Errorf("profile of an empty path = %+v", empty)
	}
	var dated int64
	for _, month := range root.Months {
		dated += month.Files
	}
	if dated != root.Total.Files-root.Coverage.UndatedFiles {
		t.Errorf("months count %d objects, want %d", dated, root.Total.Files-root.Coverage.UndatedFiles)
	}
	if first := root.Months[0].Label; first != published.Add(-400*24*time.Hour).Format("2006-01") {
		t.Errorf("oldest month = %s", first)
	}
}

// The same listing read in 1, 2 and 7 ranges gives the same figures.
func TestFiguresDoNotDependOnLanes(t *testing.T) {
	want := buildTestFigures(t, 1)
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	for _, workers := range []int{2, 7} {
		got := buildTestFigures(t, workers)
		gotJSON, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("%d ranges:\n%s\nwant\n%s", workers, gotJSON, wantJSON)
		}
	}
}

// wideRows is a level of folders, each of three objects, whose sizes do
// not follow their names, and whose objects name more extensions than a
// profile keeps: names of digits alone, and one large extension, parquet,
// met last in key order. folders holds each folder's bytes and objects,
// and extensions each extension's.
func wideRows(count int) (rows []testRow, folders, extensions map[string]Measure) {
	folders, extensions = map[string]Measure{}, map[string]Measure{}
	for index := range count * 3 {
		folder := fmt.Sprintf("%06d/", index/3)
		size := int64(index*7919) % 10007
		extension := fmt.Sprint(index % (trackedExtensions + 300))
		if index >= count*3-10 {
			extension, size = "parquet", 1<<30
		}
		rows = append(rows, row(fmt.Sprintf("%sf%d.%s", folder, index, extension), size, time.Hour, ""))
		measure := folders[folder]
		measure.add(size)
		folders[folder] = measure
		measure = extensions[extension]
		measure.add(size)
		extensions[extension] = measure
	}
	slices.SortFunc(rows, func(left, right testRow) int { return strings.Compare(left.Key, right.Key) })
	return rows, folders, extensions
}

// Every extension and child folder a profile names has whole figures, past
// either limit too, and they add up with the rest to the total. Child
// folders are listed exactly below the limit on folder pieces; extensions
// are kept by a fixed order past theirs, so the profile is the same on 1,
// 2 and 7 ranges, and the large extension met last is named.
func TestProfileListsAreExact(t *testing.T) {
	rows, folders, extensions := wideRows(5000)
	largest := slices.Collect(maps.Keys(folders))
	slices.SortFunc(largest, func(left, right string) int {
		return cmp.Or(cmp.Compare(folders[right].Bytes, folders[left].Bytes), strings.Compare(left, right))
	})

	var first []byte
	for _, workers := range []int{1, 2, 7} {
		figures, err := BuildFigures(t.Context(), memoryRun(rows), FiguresRequest{Workers: workers})
		if err != nil {
			t.Fatal(err)
		}
		profile := figures.Paths[""].Profile
		children := profile.Children
		if len(children.Top) != ListedChildren || children.Folders != int64(len(folders)) || children.Capped {
			t.Errorf("%d ranges: %d folders listed of %d, capped %t", workers, len(children.Top), children.Folders, children.Capped)
		}
		for index, child := range children.Top {
			if child.Name != largest[index] || child.ProfileCount != profileCount(folders[largest[index]]) {
				t.Errorf("%d ranges: folder %d = %+v; want %s, %+v", workers, index, child, largest[index], folders[largest[index]])
			}
		}
		wantListsAddUp(t, profile)

		named := profile.Extensions
		if !named.Capped || named.Distinct != trackedExtensions || named.Top[0].Label != "parquet" {
			t.Errorf("%d ranges: extensions %d kept, capped %t, first %q", workers, named.Distinct, named.Capped, named.Top[0].Label)
		}
		for _, extension := range named.Top {
			if want := profileGroup(extension.Label, extensions[extension.Label]); extension != want {
				t.Errorf("%d ranges: extension %+v, want %+v", workers, extension, want)
			}
		}

		data, err := json.Marshal(figures)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = data
		} else if string(data) != string(first) {
			t.Errorf("%d ranges give other figures than 1", workers)
		}
	}
}

// wantListsAddUp checks that each list of a profile adds up, with its
// rest, to the total.
func wantListsAddUp(t *testing.T, profile Profile) {
	t.Helper()
	var folders, extensions ProfileCount
	for _, child := range profile.Children.Top {
		folders = addCounts(folders, child.ProfileCount)
	}
	for _, extension := range profile.Extensions.Top {
		extensions = addCounts(extensions, ProfileCount{Files: extension.Files, Bytes: extension.Bytes, UnsizedFiles: extension.UnsizedFiles})
	}
	folders = addCounts(addCounts(folders, profile.Children.Other), profile.Direct.ProfileCount)
	extensions = addCounts(extensions, profile.Extensions.Other)
	if folders != profile.Total.ProfileCount || extensions != profile.Total.ProfileCount {
		t.Errorf("folders add up to %+v and extensions to %+v, want %+v", folders, extensions, profile.Total.ProfileCount)
	}
}

func addCounts(left, right ProfileCount) ProfileCount {
	return ProfileCount{Files: left.Files + right.Files, Bytes: left.Bytes + right.Bytes, UnsizedFiles: left.UnsizedFiles + right.UnsizedFiles}
}

// A key that holds a NUL, and lengths that add up past the largest
// figure, fail the build, as they fail a usage report.
func TestFiguresRefuseWhatAUsageReportRefuses(t *testing.T) {
	nul := []testRow{row("a\x00b", 1, time.Hour, "")}
	if _, err := BuildFigures(t.Context(), memoryRun(nul), FiguresRequest{Workers: 1}); !errors.Is(err, ErrInvalidObject) {
		t.Errorf("a key with a NUL: %v, want %v", err, ErrInvalidObject)
	}
	var large []testRow
	for index := range 3 {
		large = append(large, row(fmt.Sprintf("%d", index), math.MaxInt64/2, time.Hour, ""))
	}
	for _, workers := range []int{1, 3} {
		if _, err := BuildFigures(t.Context(), memoryRun(large), FiguresRequest{Workers: workers}); !errors.Is(err, ErrSizeOverflow) {
			t.Errorf("%d ranges: lengths past the largest figure: %v, want %v", workers, err, ErrSizeOverflow)
		}
	}
}

// Below the limit a profile names the extensions with the most bytes,
// whatever their names, and says nothing was left out.
func TestProfileNamesTheLargestExtensions(t *testing.T) {
	var rows []testRow
	for index := range 2000 {
		rows = append(rows, row(fmt.Sprintf("f%d.%c%c%c", index, 'a'+index%26, 'a'+index/26%26, 'a'+index/676), 1, time.Hour, ""))
	}
	rows = append(rows, row("z.parquet", 1<<30, time.Hour, ""))
	slices.SortFunc(rows, func(left, right testRow) int { return strings.Compare(left.Key, right.Key) })
	for _, workers := range []int{1, 2, 7} {
		figures, err := BuildFigures(t.Context(), memoryRun(rows), FiguresRequest{Workers: workers})
		if err != nil {
			t.Fatal(err)
		}
		extensions := figures.Paths[""].Profile.Extensions
		if extensions.Capped || extensions.Distinct != 2001 || extensions.Top[0].Label != "parquet" || extensions.Top[0].Bytes != 1<<30 {
			t.Errorf("%d ranges: %d extensions, capped %t, first %+v", workers, extensions.Distinct, extensions.Capped, extensions.Top[0])
		}
	}
}

// A listing that names more storage classes than a build counts fails
// it, in one range and when ranges that each met fewer are added up.
func TestFiguresRefuseTooManyStorageClasses(t *testing.T) {
	var rows []testRow
	for index := range trackedClasses + 44 {
		rows = append(rows, row(fmt.Sprintf("%04d", index), 1, time.Hour, fmt.Sprintf("CLASS_%d", index)))
	}
	for _, workers := range []int{1, 3} {
		if _, err := BuildFigures(t.Context(), memoryRun(rows), FiguresRequest{Workers: workers}); !errors.Is(err, ErrStorageClasses) {
			t.Errorf("%d ranges: %v, want %v", workers, err, ErrStorageClasses)
		}
	}
}
