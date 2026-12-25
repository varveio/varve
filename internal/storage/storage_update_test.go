// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestCopyAzurePricingRefusesAContainerItCannotWrite gives the named
// container's pricing to sibling containers: one whose stored settings
// hold one this binary does not know is refused with INVALID_REQUEST, so
// that the update writes nothing rather than lose that setting, and any
// other takes the three pricing settings alone. It calls the unexported
// copyAzurePricing because only a newer binary writes settings this one
// cannot read, which no exported write of this package can make.
func TestCopyAzurePricingRefusesAContainerItCannotWrite(t *testing.T) {
	region, kind, redundancy := "centralus", "StorageV2", "ZRS"
	named := BucketRecord{Provider: BucketProviderAzure, Namespace: "mediastore", Name: "videos", Pricing: BucketPricing{Region: &region, AccountKind: &kind, Redundancy: &redundancy}}
	sibling := BucketRecord{Provider: BucketProviderAzure, Namespace: "mediastore", Name: "docs", LiveListing: true}

	unread := sibling
	unread.UnreadSettings = true
	var failure *apierr.Error
	if _, err := copyAzurePricing(named, unread); !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
		t.Fatalf("copy to a container with unread settings = %v, want INVALID_REQUEST", err)
	}

	copied, err := copyAzurePricing(named, sibling)
	if err != nil {
		t.Fatal(err)
	}
	want := sibling
	want.Pricing = BucketPricing{Region: &region, AccountKind: &kind, Redundancy: &redundancy}
	if !SameBucketSettings(copied, want) || copied.Name != "docs" || !copied.LiveListing {
		t.Fatalf("copy = %+v, want docs with the three pricing settings alone", copied)
	}
}
