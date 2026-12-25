// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"reflect"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
)

func TestPrefixClassesNeedACompleteSizedSummary(t *testing.T) {
	split := &explore.ClassSplit{SizeBounds: []int64{100, 1000}}
	standard := "STANDARD"
	bytes := int64(50)
	sized := listing.Group{StorageClass: &standard, SizeBand: 0, Totals: listing.Totals{Entries: 2, Bytes: &bytes}}
	top := listing.Group{SizeBand: 2, Totals: listing.Totals{Entries: 1, Bytes: &bytes}}
	unsized := listing.Group{StorageClass: &standard, SizeBand: -1, Totals: listing.Totals{Entries: 1}}
	summary := func(complete bool, total *int64, groups ...listing.Group) *listing.TargetSummary {
		return &listing.TargetSummary{Complete: complete, Totals: listing.Totals{Bytes: total}, Groups: groups}
	}
	sum := int64(100)

	want := []explore.ClassBand{{Class: "STANDARD", Below: 100, Objects: 2, Bytes: 50}, {Class: "", Below: 0, Objects: 1, Bytes: 50}}
	if got := prefixClasses(summary(true, &sum, sized, top), split); !reflect.DeepEqual(got, want) {
		t.Fatalf("complete summary = %+v, want %+v", got, want)
	}
	// As swath recombines its groups, an object with no size leaves the
	// summary's byte total nil.
	for name, got := range map[string][]explore.ClassBand{
		"incomplete":  prefixClasses(summary(false, &bytes, sized), split),
		"no size":     prefixClasses(summary(true, nil, sized, unsized), split),
		"not counted": prefixClasses(nil, split),
		"no split":    prefixClasses(summary(true, &bytes, sized), nil),
	} {
		if got != nil {
			t.Fatalf("%s summary = %+v, want no bands", name, got)
		}
	}
}

func TestObjectClassesBandAnObjectBySize(t *testing.T) {
	split := &explore.ClassSplit{SizeBounds: []int64{100, 1000}}
	ia := "STANDARD_IA"
	for size, below := range map[int64]int64{0: 100, 99: 100, 100: 1000, 999: 1000, 1000: 0} {
		got := objectClasses(listing.Entry{Size: &size, StorageClass: &ia}, split)
		want := []explore.ClassBand{{Class: ia, Below: below, Objects: 1, Bytes: size}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("object of %d bytes = %+v, want %+v", size, got, want)
		}
	}
	if got := objectClasses(listing.Entry{StorageClass: &ia}, split); got != nil {
		t.Fatalf("object with no size = %+v, want no bands", got)
	}
}
