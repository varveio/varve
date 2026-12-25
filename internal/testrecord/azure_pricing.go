// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testrecord

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// testAzurePricing updates an Azure container with its pricing given to
// the other containers of its storage account
// (storage.BucketRepository.UpdateStorage with
// storage.UpdateStorageOptions.CopyAzurePricing): copyPricing
// is shown the named container as changed and each other container of
// its account, none of another account, in no stated order, and each is
// stored as it answers. A refusal of the second container shown, after
// the first was answered, writes nothing at all.
func testAzurePricing(t *testing.T, s *suite) {
	for _, refuse := range []bool{false, true} {
		name := "Copied"
		if refuse {
			name = "SecondRefused"
		}
		t.Run(name, func(t *testing.T) {
			r := newRecord(t, s)
			container := func(account, name string) extid.StorageID {
				bucket := r.gcsBucket(name, name)
				bucket.Provider, bucket.Namespace = storage.BucketProviderAzure, account
				bucket.Pricing = storage.BucketPricing{Region: new("eastus"), AccountKind: new("StorageV2"), Redundancy: new("LRS")}
				return r.addBucket(bucket)
			}
			videos := container("mediastore", "videos")
			siblings := []extid.StorageID{container("mediastore", "docs"), container("mediastore", "logs")}
			other := container("otherstore", "other")
			before := map[extid.StorageID]storage.Resource{}
			for _, id := range append([]extid.StorageID{videos, other}, siblings...) {
				resource, err := r.store.GetResource(r.ctx(), id)
				if err != nil {
					t.Fatalf("GetResource = %v", err)
				}
				before[id] = resource
			}

			held := r.everything()

			var shown []string
			_, err := r.store.UpdateStorage(r.ctx(), storage.StorageRef{ID: &videos}, at(1), func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
				current.Bucket.Pricing.Redundancy = new("ZRS")
				return current, nil
			}, storage.UpdateStorageOptions{CopyAzurePricing: func(named, sibling storage.BucketRecord) (storage.BucketRecord, error) {
				shown = append(shown, sibling.Name)
				if named.Name != "videos" || named.Pricing.Redundancy == nil || *named.Pricing.Redundancy != "ZRS" {
					t.Errorf("copyPricing shown the named container %s, want videos as changed", format(named))
				}
				if refuse && len(shown) == 2 {
					return storage.BucketRecord{}, errRefused
				}
				sibling.Pricing.Redundancy = named.Pricing.Redundancy
				return sibling, nil
			}})
			wantSameSet(t, "containers shown", shown, []string{"docs", "logs"}, func(name string) string { return name })

			if refuse {
				if !errors.Is(err, errRefused) {
					t.Fatalf("UpdateStorage = %v, want the refusal", err)
				}
				wantHeld(t, "after the refusal", r.everything(), held)
				for id, resource := range before {
					after, err := r.store.GetResource(r.ctx(), id)
					if err != nil {
						t.Fatalf("GetResource = %v", err)
					}
					wantSame(t, "after a refusal, "+resource.Bucket.Name, after, resource)
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateStorage = %v", err)
			}
			for _, id := range append([]extid.StorageID{videos}, siblings...) {
				after, err := r.store.GetResource(r.ctx(), id)
				if err != nil || after.Bucket.Pricing.Redundancy == nil || *after.Bucket.Pricing.Redundancy != "ZRS" {
					t.Errorf("%s after the update = (%s, %v), want redundancy ZRS", before[id].Bucket.Name, format(after.Bucket), err)
				}
			}
			after, err := r.store.GetResource(r.ctx(), other)
			if err != nil {
				t.Fatalf("GetResource = %v", err)
			}
			wantSame(t, "a container of another storage account", after, before[other])
		})
	}
}
