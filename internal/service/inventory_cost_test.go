// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/objprice"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// classesFixture is an S3 listing whose objects span storage classes with
// and without a per-object minimum (testdata/gen-classes.sh).
const classesFixture = "s3-classes"

// sameEstimate reports whether two estimates have one amount, as the wire
// writes it, and the same counters.
func sameEstimate(got, want objprice.Estimate) bool {
	if (got.MonthlyUSD == nil) != (want.MonthlyUSD == nil) {
		return false
	}
	if got.MonthlyUSD != nil && objprice.FormatUSD(got.MonthlyUSD) != objprice.FormatUSD(want.MonthlyUSD) {
		return false
	}

	return got.BillableBytes == want.BillableBytes && got.UnpricedObjects == want.UnpricedObjects && got.UnpricedBytes == want.UnpricedBytes
}

// TestBrowseClassBandsOnlyForWhatWasCounted: a page whose time limit ends
// while its prefixes are counted keeps the class bands of its object rows
// and has none for a prefix, nor for the object row that keeps a prefix's
// totals.
func TestBrowseClassBandsOnlyForWhatWasCounted(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, classesFixture))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	request := explore.BucketChildrenRequest{ID: id, Limit: 200, Classes: &explore.ClassSplit{SizeBounds: []int64{131072}}}

	harness.source.openInventory = func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return stalledSubtrees{inventory}, err
	}
	request.MaxDuration = 200 * time.Millisecond
	page, err := harness.source.ListBucketChildren(context.Background(), bucket, request)
	if err != nil || page.Truncated {
		t.Fatalf("page = (%+v, %v)", page, err)
	}

	var paths []string
	for _, child := range page.Items {
		paths = append(paths, child.Path)
	}
	if want := []string{"ia/", "keep/", "mixed/", "tiny", "top.txt"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("rows = %v, want %v", paths, want)
	}
	// keep/ is the object row that stands for its prefix: uncounted, it has
	// neither the prefix's totals nor its own object's bands.
	keep := page.Items[1]
	if keep.Path != "keep/" || keep.Type != explore.EntryKindObject || !keep.Navigable || keep.ListingStats != nil || keep.Classes != nil {
		t.Fatalf("keep/ = %+v, want a navigable object row with no totals and no class bands", keep)
	}
	for _, child := range page.Items {
		counted := child.Classes != nil
		if wantCounted := !child.Navigable; counted != wantCounted {
			t.Fatalf("%s class bands = %+v, want counted %t", child.Path, child.Classes, wantCounted)
		}
	}
}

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

// TestInventoryCursorKeepsItsPriceLine: an inventory page's cursor continues
// only under the price line its rows were priced at.
func TestInventoryCursorKeepsItsPriceLine(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathFixture(t, classesFixture))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	priced := &explore.ClassSplit{SizeBounds: []int64{131072}, Pricing: "aws-s3 us-east-1"}

	first, err := harness.source.ListBucketChildren(context.Background(), bucket, explore.BucketChildrenRequest{ID: id, Limit: 2, Classes: priced})
	if err != nil || first.NextCursor == nil {
		t.Fatalf("first page = (%+v, %v)", first, err)
	}
	// The cursor pins the price line by a keyed digest and shows no region.
	plain, err := base64.RawURLEncoding.DecodeString(*first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeBucketChildrenCursor(first.NextCursor)
	if err != nil || decoded.Pricing == "" || strings.Contains(string(plain), "us-east-1") {
		t.Fatalf("cursor %s = (%+v, %v), want a price-line digest without the region", plain, decoded, err)
	}
	for name, split := range map[string]*explore.ClassSplit{
		"another price line": {SizeBounds: []int64{131072}, Pricing: "aws-s3 eu-west-1"},
		"no price line":      nil,
	} {
		_, err := harness.source.ListBucketChildren(context.Background(), bucket, explore.BucketChildrenRequest{ID: id, Limit: 2, Cursor: first.NextCursor, Classes: split})
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidCursor {
			t.Fatalf("%s continuation = %v, want INVALID_CURSOR", name, err)
		}
	}
	if _, err := harness.source.ListBucketChildren(context.Background(), bucket, explore.BucketChildrenRequest{ID: id, Limit: 2, Cursor: first.NextCursor, Classes: priced}); err != nil {
		t.Fatalf("continuation under the same price line = %v", err)
	}
}
