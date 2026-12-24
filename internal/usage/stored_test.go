// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// storedRegistrations are figurePaths with descriptions and tags, some of
// them set on a path above the one that owns the objects.
func storedRegistrations() []Registration {
	return []Registration{
		{Path: "", Tags: map[string]string{"team": "core"}},
		{Path: "a/", Description: "atlas", Tags: map[string]string{"team": "maps", "tier": "hot"}},
		{Path: "a/b/", Tags: map[string]string{"tier": "cold"}},
		{Path: "a/b/c/", Tags: map[string]string{"owner": "ana"}},
		{Path: "a/x.txt", Tags: map[string]string{"tier": "warm"}},
		{Path: "e/", Description: "empty"},
		{Path: "n/m/", Tags: map[string]string{"owner": "bo"}},
	}
}

// storedFor is the stored totals of path from a build of the test Bucket.
func storedFor(figures Figures, path string) Stored {
	stored := Stored{Profile: figures.Paths[path].Profile, Own: map[string]OwnFigures{}}
	for registered, own := range figures.Paths {
		if strings.HasPrefix(registered, path) {
			stored.Own[registered] = own.Own
		}
	}
	return stored
}

// bucketView is a result as a Bucket's usage report shows it: a child
// folder that holds only the object at its own key is a direct object
// (BucketDirect), and no row has an observation time.
func bucketView(result Result) Result {
	var children []Folder
	for _, folder := range result.Children {
		if folder.SoleObject() {
			result.DirectClasses = append(result.DirectClasses, folder.Classes...)
			continue
		}
		folder.ObservedAt = nil
		children = append(children, folder)
	}
	result.Direct = BucketDirect(result.Direct, result.Children)
	result.Children = children

	var classes classIndex
	classes = newClassIndex(figureMinimums)
	var split classSplit
	for _, class := range result.DirectClasses {
		slot := classes.of([]byte(class.Label))
		split.grow(slot.index + 1)
		split[slot.index].merge(classMeasure{Measure: class.Measure, billable: class.Billable, atMinimum: class.AtMinimum})
	}
	result.DirectClasses = classes.groups(split)
	result.RowObservedAt = nil
	return result
}

// The answer from stored totals equals a scan's, for the root and every
// registered folder of a Bucket with nested registered paths, one an
// object's exact key and one holding nothing, objects under no registered
// path, mixed classes, objects without a length or a time, folder markers,
// and tags inherited from above: the summary, children, classes and their
// billable bytes, registered paths, described share, tags, size and age
// bands, extensions, and the timeline by month, quarter and year.
func TestStoredMatchesTheScan(t *testing.T) {
	run := writeRun(t, figureRows())
	registrations := storedRegistrations()
	paths := make([]string, 0, len(registrations))
	for _, registration := range registrations {
		paths = append(paths, registration.Path)
	}
	figures, err := AnalyzeInventory(t.Context(), run.Objects.(memoryRun), FiguresRequest{Paths: paths, ClassMinimums: figureMinimums, Workers: 3, Reference: published})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"", "a/", "a/b/", "a/b/c/", "e/", "n/m/"} {
		for _, resolution := range []Resolution{ResolutionMonth, ResolutionQuarter, ResolutionYear} {
			request := Request{
				Scope:         path,
				TopChildren:   1 << 30,
				ChildDepth:    1,
				Registrations: registrations,
				ClassMinimums: figureMinimums,
				Parts:         StoredParts,
				Resolution:    resolution,
				Reference:     published,
				DescribeRoot:  true,
			}
			scanned, err := Compute(t.Context(), run, request)
			if err != nil {
				t.Fatal(err)
			}
			stored, missing, err := FromStored(request, storedFor(figures, path))
			if err != nil {
				t.Fatal(err)
			}
			if missing != 0 {
				t.Errorf("%q: missing parts %b", path, missing)
			}

			want := bucketView(scanned)
			stored.RowObservedAt = nil
			for _, field := range []string{"Scoped", "Total", "ScopedMarkers", "Direct", "DirectClasses", "Children", "Classes",
				"Registered", "Unregistered", "Described", "Tags", "Sizes", "Ages", "Types", "Timeline", "Other", "OtherChildren"} {
				got := reflect.ValueOf(stored).FieldByName(field).Interface()
				expected := reflect.ValueOf(want).FieldByName(field).Interface()
				if !reflect.DeepEqual(got, expected) && !(isEmpty(got) && isEmpty(expected)) {
					t.Errorf("%q at %v: %s = %+v\nscan gives %+v", path, resolution, field, got, expected)
				}
			}
		}
	}
}

func isEmpty(value any) bool {
	reflected := reflect.ValueOf(value)
	return reflected.Kind() == reflect.Slice && reflected.Len() == 0
}

// A request stored totals cannot answer is refused, and parts they do
// not hold are named as missing: those that need each file, and a
// timeline finer than a month.
func TestStoredLeavesOutWhatItDoesNotHold(t *testing.T) {
	run := writeRun(t, figureRows())
	figures, err := AnalyzeInventory(t.Context(), run.Objects.(memoryRun), FiguresRequest{Paths: figurePaths, ClassMinimums: figureMinimums, Reference: published})
	if err != nil {
		t.Fatal(err)
	}
	registrations := []Registration{{Path: ""}}
	for _, path := range figurePaths {
		registrations = append(registrations, Registration{Path: path})
	}
	base := Request{Scope: "a/", ChildDepth: 1, Registrations: registrations, ClassMinimums: figureMinimums, Reference: published}
	stored := storedFor(figures, "a/")

	request := base
	request.Parts = AllParts
	request.Resolution = ResolutionDay
	_, missing, err := FromStored(request, stored)
	if err != nil {
		t.Fatal(err)
	}
	if want := PartMedianSize | PartTopPercentBytes | PartHints | PartLargestFiles | PartInspection | PartTimeline; missing != want {
		t.Errorf("missing = %b, want %b", missing, want)
	}

	for _, refusal := range []struct {
		name   string
		reason Unanswered
		change func(*Request)
	}{
		{"a filter", UnansweredFilter, func(request *Request) { request.Filter = Filter{Types: []string{"csv"}} }},
		{"two levels", UnansweredTree, func(request *Request) { request.ChildDepth = 2 }},
		{"other class minimums", UnansweredFigures, func(request *Request) { request.ClassMinimums = map[string]int64{"NEARLINE": 1} }},
		// No own totals are read, so the profile's classes alone refuse it.
		{"other class minimums, no path registered", UnansweredFigures, func(request *Request) {
			request.ClassMinimums, request.Registrations = map[string]int64{"NEARLINE": 1}, nil
		}},
	} {
		request := base
		refusal.change(&request)
		var unanswered *UnansweredError
		if _, _, err := FromStored(request, stored); !errors.As(err, &unanswered) || unanswered.Reason != refusal.reason {
			t.Errorf("%s: err = %v, want it refused for %s", refusal.name, err, refusal.reason)
		}
	}
	largest := base
	largest.Largest = true
	if _, _, err := FromStored(largest, stored); err == nil {
		t.Error("the largest view was answered from stored totals")
	}

	auto := base
	auto.Parts = PartTimeline
	result, missing, err := FromStored(auto, stored)
	if err != nil || missing != 0 || result.Timeline.Resolution < ResolutionMonth {
		t.Errorf("automatic timeline at %v, missing %b, %v", result.Timeline.Resolution, missing, err)
	}
	if !slices.IsSortedFunc(result.Timeline.Bins, func(left, right TimeBin) int { return left.Start.Compare(right.Start) }) {
		t.Errorf("bins out of order: %+v", result.Timeline.Bins)
	}
}

func TestClassesAtMinimums(t *testing.T) {
	class := func(label string, minimum int64) OwnClass {
		return OwnClass{ClassGroup: ClassGroup{Group: Group{Label: label}}, Minimum: minimum}
	}
	card := map[string]int64{"STANDARD_IA": 131072, "GLACIER_IR": 131072}
	tests := []struct {
		name     string
		classes  []OwnClass
		minimums map[string]int64
		want     bool
	}{
		{"no classes", nil, card, true},
		{"every class at the card's minimum", []OwnClass{class("STANDARD_IA", 131072), class("GLACIER_IR", 131072)}, card, true},
		{"a class the card does not name, at 0", []OwnClass{class("STANDARD", 0)}, card, true},
		{"a class the card does not name, at a minimum", []OwnClass{class("STANDARD", 4096)}, card, false},
		{"one class at an older minimum", []OwnClass{class("STANDARD_IA", 131072), class("GLACIER_IR", 65536)}, card, false},
		{"first class at an older minimum", []OwnClass{class("STANDARD_IA", 65536), class("GLACIER_IR", 131072)}, card, false},
		{"no rate card, every class at 0", []OwnClass{class("STANDARD_IA", 0)}, nil, true},
		{"no rate card, a class at a minimum", []OwnClass{class("STANDARD_IA", 131072)}, nil, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ClassesAtMinimums(test.classes, test.minimums); got != test.want {
				t.Fatalf("ClassesAtMinimums() = %v, want %v", got, test.want)
			}
		})
	}
}
