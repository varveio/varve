// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"slices"
	"testing"
)

func TestBucketLocationPairIsTwoRegionsInEitherOrder(t *testing.T) {
	us, dual := "US", "dual-region"
	if _, err := normalizeBucketLocation(BucketLocation{Region: &us, LocationType: &dual, DualRegions: []string{}}); err == nil {
		t.Fatal("an empty dual-region pair was accepted")
	}

	forward, err := normalizeBucketLocation(BucketLocation{Region: &us, LocationType: &dual, DualRegions: []string{"us-central1", "US-EAST1"}})
	if err != nil {
		t.Fatal(err)
	}
	reversed, err := normalizeBucketLocation(BucketLocation{Region: &us, LocationType: &dual, DualRegions: []string{"us-east1", "us-central1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(forward.DualRegions, reversed.DualRegions) || !slices.Equal(forward.DualRegions, []string{"us-central1", "us-east1"}) {
		t.Fatalf("pairs = %v and %v, want both us-central1,us-east1", forward.DualRegions, reversed.DualRegions)
	}
}

func TestOnlyAConfigurableDualRegionNamesAPair(t *testing.T) {
	nam4, dual := "nam4", "dual-region"
	if _, err := normalizeBucketLocation(BucketLocation{Region: &nam4, LocationType: &dual, DualRegions: []string{"us-central1", "us-east4"}}); err == nil {
		t.Fatal("a predefined dual-region with a pair was accepted")
	}
	if _, err := normalizeBucketLocation(BucketLocation{Region: &nam4, LocationType: &dual}); err != nil {
		t.Fatalf("a predefined dual-region without a pair = %v", err)
	}
	au := "au"
	if _, err := normalizeBucketLocation(BucketLocation{Region: &au, LocationType: &dual, DualRegions: []string{"australia-southeast1", "australia-southeast2"}}); err != nil {
		t.Fatalf("the au configurable dual-region = %v", err)
	}
}
