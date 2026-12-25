// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func azureContainer(name, storageAccount string) storage.NewBucket {
	return storage.NewBucket{Provider: storage.BucketProviderAzure, Name: name, Namespace: storageAccount}
}

func TestAzureContainerIsNamedWithinItsStorageAccount(t *testing.T) {
	service := testService(t)

	created, added := addBucket(t, service, azureContainer("raw", "acmedata"))
	if !added || created.Namespace != "acmedata" || !created.LiveListing || created.Options != nil || !created.Pricing.IsZero() {
		t.Fatalf("AddBucket() = (%+v, %v)", created, added)
	}
	// The same container again is the recorded one.
	again, added := addBucket(t, service, azureContainer("raw", "acmedata"))
	if added || again.ID != created.ID {
		t.Fatalf("AddBucket(again) = (%+v, %v)", again, added)
	}
	// The same name in another storage account is another container.
	other := azureContainer("raw", "otherdata")
	other.Slug = stringPointer("other-raw")
	elsewhere, added := addBucket(t, service, other)
	if !added || elsewhere.ID == created.ID {
		t.Fatalf("AddBucket(other storage account) = (%+v, %v)", elsewhere, added)
	}
}

func TestAzureContainerValidation(t *testing.T) {
	service := testService(t)
	on := true

	refused := map[string]func(*storage.NewBucket){
		"no storage account":      func(bucket *storage.NewBucket) { bucket.Namespace = "" },
		"storage account in caps": func(bucket *storage.NewBucket) { bucket.Namespace = "AcmeData" },
		"storage account too long": func(bucket *storage.NewBucket) {
			bucket.Namespace = "a123456789012345678901234"
		},
		"container in caps":       func(bucket *storage.NewBucket) { bucket.Name = "Raw" },
		"container too short":     func(bucket *storage.NewBucket) { bucket.Name = "ab" },
		"container double hyphen": func(bucket *storage.NewBucket) { bucket.Name = "raw--data" },
		"a region":                func(bucket *storage.NewBucket) { bucket.Pricing.Region = stringPointer("eastus") },
	}
	for name, change := range refused {
		bucket := azureContainer("raw", "acmedata")
		change(&bucket)
		if _, _, err := service.AddBucket(context.Background(), bucket); err == nil {
			t.Errorf("%s was accepted", name)
		} else {
			assertCode(t, err, apierr.CodeInvalidRequest)
		}
	}

	// A container takes live listing as any Bucket does.
	live := azureContainer("live", "acmedata")
	live.LiveListing = &on
	if listed, _ := addBucket(t, service, live); !listed.LiveListing {
		t.Fatalf("AddBucket(live) = %+v; want live listing on", listed)
	}

	// A service container is no slug as written, so it needs one.
	website := azureContainer("$web", "acmedata")
	refusedBucket(t, service, website, apierr.CodeSlugRequired)
	website.Slug = stringPointer("website")
	addBucket(t, service, website)

	// az is no slug.
	az := s3Bucket("logs", "us-east-1")
	az.Slug = stringPointer("az")
	refusedBucket(t, service, az, apierr.CodeInvalidRequest)
}

func TestAzureContainersHaveIndependentCloudAccounts(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	subscription := addCloudAccount(t, service, "prod", storage.CloudProviderAzure)
	other := addCloudAccount(t, service, "lab", storage.CloudProviderAzure)
	aws := addCloudAccount(t, service, "aws", storage.CloudProviderAWS)

	first := azureContainer("raw", "acmedata")
	first.CloudAccount = &subscription.ID
	if raw, _ := addBucket(t, service, first); raw.CloudAccount == nil || *raw.CloudAccount != subscription.ID {
		t.Fatalf("AddBucket(raw) = %+v", raw)
	}
	// An omitted setting stays unset on the new container.
	if curated, _ := addBucket(t, service, azureContainer("curated", "acmedata")); curated.CloudAccount != nil {
		t.Fatalf("AddBucket(curated) = %+v", curated)
	}
	third := azureContainer("exports", "acmedata")
	third.CloudAccount = &other.ID
	if exports, _ := addBucket(t, service, third); exports.CloudAccount == nil || *exports.CloudAccount != other.ID {
		t.Fatalf("AddBucket(exports) = %+v", exports)
	}
	// An Azure container is in a subscription, not an AWS account.
	wrong := azureContainer("backups", "acmedata")
	wrong.CloudAccount = &aws.ID
	refusedBucket(t, service, wrong, apierr.CodeInvalidRequest)

	for _, account := range []storage.CloudAccountRecord{other, subscription} {
		_, err := service.RemoveCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID})
		assertCode(t, err, apierr.CodeCloudAccountInUse)
	}
}

func TestAzureContainersHaveIndependentPricing(t *testing.T) {
	service := testService(t)
	priced := func(name, storageAccount, region, accountKind, redundancy string) storage.NewBucket {
		bucket := azureContainer(name, storageAccount)
		bucket.Pricing = storage.BucketPricing{Region: &region, AccountKind: &accountKind, Redundancy: &redundancy}
		return bucket
	}

	raw, _ := addBucket(t, service, priced("raw", "acmedata", "EastUS", "StorageV2", "LRS"))
	if want := (storage.BucketPricing{Region: new("eastus"), AccountKind: new("StorageV2"), Redundancy: new("LRS")}); !reflect.DeepEqual(raw.Pricing, want) {
		t.Fatalf("AddBucket(raw) = %+v", raw)
	}
	// An omitted setting stays unset on the new container.
	if curated, _ := addBucket(t, service, azureContainer("curated", "acmedata")); !curated.Pricing.IsZero() {
		t.Fatalf("AddBucket(curated) = %+v", curated)
	}
	addBucket(t, service, priced("exports", "acmedata", "eastus", "StorageV2", "LRS"))
	if archive, _ := addBucket(t, service, priced("archive", "acmedata", "eastus", "StorageV2", "GRS")); archive.Pricing.Redundancy == nil || *archive.Pricing.Redundancy != "GRS" {
		t.Fatalf("AddBucket(archive) = %+v", archive)
	}
	// Adding a recorded container again without them keeps them.
	if again, added := addBucket(t, service, azureContainer("raw", "acmedata")); added || again.Pricing.Redundancy == nil || *again.Pricing.Redundancy != "LRS" {
		t.Fatalf("AddBucket(raw again) = (%+v, %v)", again, added)
	}

	// The three are given together, in Azure's own words.
	partial := azureContainer("partial", "otherdata")
	partial.Pricing.Region = stringPointer("eastus")
	refusedBucket(t, service, partial, apierr.CodeInvalidRequest)
	refusedBucket(t, service, priced("unknown", "otherdata", "eastus", "Premium", "LRS"), apierr.CodeInvalidRequest)
}

// TestUpdateStorageWithAllContainers updates the Azure container videos
// of the storage account mediastore, whose sibling docs is priced
// otherwise and carries its own slug, cloud account, description, tags,
// live listing and inventory retention, beside a container of another
// account. Only with AllContainers does the
// sibling take the named container's pricing as the update leaves it; no
// other member of the update reaches it (updateStorage), and the other
// account's container never changes. AllContainers is refused on a
// storage that is no Azure container.
func TestUpdateStorageWithAllContainers(t *testing.T) {
	type pricing struct{ region, kind, redundancy string }
	set := func(value string) storage.Setting[string] { return storage.Setting[string]{Set: true, Value: &value} }
	null := storage.Setting[string]{Set: true}
	for _, test := range []struct {
		name   string
		update storage.StorageUpdate
		// members also sets the named container's slug, cloud account,
		// description, tags, live listing and inventory retention in the
		// update.
		members bool
		named   pricing
		docs    pricing
	}{
		{
			name:   "WithoutAllContainers",
			update: storage.StorageUpdate{Pricing: &storage.PricingUpdate{Region: set("centralus")}},
			named:  pricing{"centralus", "StorageV2", "LRS"},
			docs:   pricing{"westus", "BlobStorage", "GRS"},
		},
		{
			name:   "CopiesWhatTheUpdateLeaves",
			update: storage.StorageUpdate{AllContainers: true, Pricing: &storage.PricingUpdate{Redundancy: set("ZRS")}},
			named:  pricing{"eastus", "StorageV2", "ZRS"},
			docs:   pricing{"eastus", "StorageV2", "ZRS"},
		},
		{
			name:    "CopiesOnlyPricing",
			update:  storage.StorageUpdate{AllContainers: true, Pricing: &storage.PricingUpdate{Redundancy: set("ZRS")}},
			members: true,
			named:   pricing{"eastus", "StorageV2", "ZRS"},
			docs:    pricing{"eastus", "StorageV2", "ZRS"},
		},
		{
			name:   "CopiesWhatItHas",
			update: storage.StorageUpdate{AllContainers: true},
			named:  pricing{"eastus", "StorageV2", "LRS"},
			docs:   pricing{"eastus", "StorageV2", "LRS"},
		},
		{
			name:   "CopiesNone",
			update: storage.StorageUpdate{AllContainers: true, Pricing: &storage.PricingUpdate{Region: null, AccountKind: null, Redundancy: null}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			service := testService(t)
			priced := func(name, account, region, kind, redundancy string) storage.NewBucket {
				bucket := azureContainer(name, account)
				bucket.Pricing = storage.BucketPricing{Region: &region, AccountKind: &kind, Redundancy: &redundancy}
				return bucket
			}
			prod := addCloudAccount(t, service, "prod", storage.CloudProviderAzure)
			lab := addCloudAccount(t, service, "lab", storage.CloudProviderAzure)
			videos, _ := addBucket(t, service, priced("videos", "mediastore", "eastus", "StorageV2", "LRS"))
			docsBucket := priced("docs", "mediastore", "westus", "BlobStorage", "GRS")
			docsBucket.CloudAccount = &lab.ID
			docsBucket.Description = stringPointer("sibling")
			docsBucket.Tags = map[string]string{"owner": "docs"}
			off, latest := false, storage.RetentionLatest
			docsBucket.LiveListing, docsBucket.InventoryRetention = &off, &latest
			docs, _ := addBucket(t, service, docsBucket)
			other, _ := addBucket(t, service, priced("other", "otherstore", "westus", "BlobStorage", "LRS"))
			resource := func(id extid.Payload) storage.Resource {
				t.Helper()
				read, err := storeOf(t, service).GetResource(ctx, extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: id}})
				if err != nil {
					t.Fatal(err)
				}
				return read
			}
			otherBefore := resource(other.ID)

			update := test.update
			if test.members {
				on, all := true, storage.RetentionAll
				update.Slug = stringPointer("photos")
				update.CloudAccount = storage.Setting[extid.Payload]{Set: true, Value: &prod.ID}
				update.Description = set("videos")
				update.Tags = map[string]*string{"owner": stringPointer("videos")}
				update.LiveListing = &on
				update.InventoryRetention = &all
			}
			updated, err := service.UpdateStorage(ctx, storage.StorageRef{Slug: videos.Slug}, update)
			if err != nil {
				t.Fatal(err)
			}
			pricingOf := func(bucket *storage.BucketRecord) pricing {
				value := func(setting *string) string {
					if setting == nil {
						return ""
					}
					return *setting
				}
				return pricing{value(bucket.Pricing.Region), value(bucket.Pricing.AccountKind), value(bucket.Pricing.Redundancy)}
			}
			if got := pricingOf(updated.Bucket); got != test.named {
				t.Errorf("videos pricing = %+v, want %+v", got, test.named)
			}
			if test.members && (updated.Bucket.Slug != "photos" || updated.Bucket.CloudAccount == nil || *updated.Bucket.CloudAccount != prod.ID || updated.Description == nil || *updated.Description != "videos" || !reflect.DeepEqual(updated.Tags, map[string]string{"owner": "videos"}) || !updated.Bucket.LiveListing || updated.Bucket.InventoryRetention != storage.RetentionAll) {
				t.Errorf("videos = %+v, want the update's slug, cloud account, description, tags, live listing and retention", updated)
			}
			sibling := resource(docs.ID)
			if got := pricingOf(sibling.Bucket); got != test.docs {
				t.Errorf("docs pricing = %+v, want %+v", got, test.docs)
			}
			if sibling.Bucket.CloudAccount == nil || *sibling.Bucket.CloudAccount != lab.ID {
				t.Errorf("docs cloud account = %v, want its own %v", sibling.Bucket.CloudAccount, lab.ID)
			}
			if sibling.Bucket.Slug != docs.Slug || sibling.Bucket.LiveListing || sibling.Bucket.InventoryRetention != storage.RetentionLatest || sibling.Description == nil || *sibling.Description != "sibling" || !reflect.DeepEqual(sibling.Tags, map[string]string{"owner": "docs"}) || sibling.Bucket.Name != "docs" || sibling.Bucket.Namespace != "mediastore" {
				t.Errorf("docs = %+v, want its other members kept", *sibling.Bucket)
			}
			if after := resource(other.ID); !reflect.DeepEqual(after, otherBefore) {
				t.Errorf("the container of another account = %+v, want %+v", after, otherBefore)
			}
		})
	}

	service := testService(t)
	s3, _ := addBucket(t, service, s3Bucket("logs", "us-east-1"))
	_, err := service.UpdateStorage(context.Background(), storage.StorageRef{Slug: s3.Slug}, storage.StorageUpdate{AllContainers: true})
	assertField(t, err, apierr.CodeInvalidRequest, "all_containers")
	var failure *apierr.Error
	if errors.As(err, &failure) && failure.Message() != `"all_containers" is taken only by an Azure container` {
		t.Errorf("refusal = %q, want the Azure-only refusal", failure.Message())
	}
}
