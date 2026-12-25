// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// classesFixture is an S3 listing whose objects span storage classes with
// and without a per-object minimum (internal/swathtest/testdata/gen-classes.sh).
const classesFixture = "s3-classes"

// TestBrowseClassBandsOnlyForWhatWasCounted: a page whose time limit ends
// while its prefixes are counted keeps the class bands of its object rows
// and has none for a prefix, nor for the object row that keeps a prefix's
// totals.
func TestBrowseClassBandsOnlyForWhatWasCounted(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, classesFixture))
	bucket := storage.BucketRecord{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket"}
	request := explore.BucketChildrenRequest{ID: id, Limit: 200, Classes: &explore.ClassSplit{SizeBounds: []int64{131072}}}

	listingread.SetOpenInventoryForTest(harness.source, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return stalledSubtrees{inventory}, err
	})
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

// TestInventoryCursorKeepsItsPriceLine: an inventory page's cursor continues
// only under the price line its rows were priced at.
func TestInventoryCursorKeepsItsPriceLine(t *testing.T) {
	harness := newBrowseHarness(t)
	id := harness.bucket(t, "fixture-bucket")
	harness.importSwath(t, id, swathtest.Dataset(t, classesFixture))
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
	decoded, err := listingread.DecodeBucketChildrenCursorFieldsForTest(first.NextCursor)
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
