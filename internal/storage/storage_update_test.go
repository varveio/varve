// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"reflect"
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

func TestStorageContainerAttributesUpdateAndRepeat(t *testing.T) {
	slug := "lake"
	current := Resource{
		Filesystem: &FilesystemRecord{
			Slug:        &slug,
			LiveListing: true,
			Attributes: map[string]AttributeValue{
				"storage_kind": "lake",
				"formats":      []string{"bam", "vcf"},
				"varve.owner":  "sys",
			},
		},
		Tags: map[string]string{"env": "prod"},
		Attributes: map[string]AttributeValue{
			"storage_kind": "lake",
			"formats":      []string{"bam", "vcf"},
			"varve.owner":  "sys",
		},
	}

	// Mutate container attributes via set, add, and removeValues; root tags untouched.
	update, err := checkStorageUpdate(StorageUpdate{
		Attributes: map[string]AttributeValue{
			"publisher": "nf-core",
			"count":     json.Number("1.50"),
		},
		AddAttributes: map[string][]string{
			"storage_kind": {"archive"}, // promotes scalar -> set
		},
		RemoveAttributeValues: map[string][]string{
			"formats": {"vcf"}, // leaves singleton ["bam"]
		},
	})
	if err != nil {
		t.Fatalf("checkStorageUpdate: %v", err)
	}
	changed, err := update.apply(current, nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	wantAttrs := map[string]AttributeValue{
		"storage_kind": []string{"archive", "lake"},
		"formats":      []string{"bam"},
		"publisher":    "nf-core",
		"count":        json.Number("1.5"),
		"varve.owner":  "sys",
	}
	if !reflect.DeepEqual(changed.Attributes, wantAttrs) || !reflect.DeepEqual(changed.Filesystem.Attributes, wantAttrs) {
		t.Fatalf("changed attrs = %#v / fs %#v, want %#v", changed.Attributes, changed.Filesystem.Attributes, wantAttrs)
	}
	if !reflect.DeepEqual(changed.Tags, map[string]string{"env": "prod"}) {
		t.Fatalf("root tags modified unexpectedly: %#v", changed.Tags)
	}

	// Clearing all container attributes preserves varve.* and leaves non-nil map.
	clearUpdate, err := checkStorageUpdate(StorageUpdate{RemoveAttributes: true})
	if err != nil {
		t.Fatalf("checkStorageUpdate(clear): %v", err)
	}
	cleared, err := clearUpdate.apply(changed, nil)
	if err != nil {
		t.Fatalf("apply(clear): %v", err)
	}
	if !reflect.DeepEqual(cleared.Attributes, map[string]AttributeValue{"varve.owner": "sys"}) {
		t.Fatalf("cleared.Attributes = %#v, want only varve.owner", cleared.Attributes)
	}

	// Repeat conflict detects differing container attribute.
	req := NewFilesystem{Attributes: map[string]AttributeValue{"storage_kind": "scratch"}}
	err = req.repeatConflict(*current.Filesystem, nil, nil, req.Attributes, current)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageConflict {
		t.Fatalf("repeatConflict = %v, want STORAGE_CONFLICT", err)
	}
	if field, _ := failure.Details()["field"].(string); field != "attributes.storage_kind" {
		t.Errorf("field = %q, want attributes.storage_kind", field)
	}
}
