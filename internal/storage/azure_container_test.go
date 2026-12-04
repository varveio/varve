// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

func azureContainer(name, storageAccount string) storage.NewBucket {
	return storage.NewBucket{Provider: storage.BucketProviderAzure, Name: name, StorageAccount: storageAccount}
}

func TestAzureContainerIsNamedWithinItsStorageAccount(t *testing.T) {
	service := testService(t)

	created, added := addBucket(t, service, azureContainer("raw", "acmedata"))
	if !added || created.Namespace != "acmedata" || !created.LiveListing || created.Region != nil {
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
		"no storage account":      func(bucket *storage.NewBucket) { bucket.StorageAccount = "" },
		"storage account in caps": func(bucket *storage.NewBucket) { bucket.StorageAccount = "AcmeData" },
		"storage account too long": func(bucket *storage.NewBucket) {
			bucket.StorageAccount = "a123456789012345678901234"
		},
		"container in caps":       func(bucket *storage.NewBucket) { bucket.Name = "Raw" },
		"container too short":     func(bucket *storage.NewBucket) { bucket.Name = "ab" },
		"container double hyphen": func(bucket *storage.NewBucket) { bucket.Name = "raw--data" },
		"a region":                func(bucket *storage.NewBucket) { bucket.Region = stringPointer("eastus") },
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
		bucket.Region, bucket.AccountKind, bucket.Redundancy = &region, &accountKind, &redundancy
		return bucket
	}

	raw, _ := addBucket(t, service, priced("raw", "acmedata", "EastUS", "StorageV2", "LRS"))
	if raw.Region == nil || raw.AccountKind == nil || raw.Redundancy == nil || *raw.Region != "eastus" || *raw.AccountKind != "StorageV2" || *raw.Redundancy != "LRS" {
		t.Fatalf("AddBucket(raw) = %+v", raw)
	}
	// An omitted setting stays unset on the new container.
	if curated, _ := addBucket(t, service, azureContainer("curated", "acmedata")); curated.Region != nil || curated.AccountKind != nil || curated.Redundancy != nil {
		t.Fatalf("AddBucket(curated) = %+v", curated)
	}
	addBucket(t, service, priced("exports", "acmedata", "eastus", "StorageV2", "LRS"))
	if archive, _ := addBucket(t, service, priced("archive", "acmedata", "eastus", "StorageV2", "GRS")); archive.Redundancy == nil || *archive.Redundancy != "GRS" {
		t.Fatalf("AddBucket(archive) = %+v", archive)
	}
	// Adding a recorded container again without them keeps them.
	if again, added := addBucket(t, service, azureContainer("raw", "acmedata")); added || again.Redundancy == nil || *again.Redundancy != "LRS" {
		t.Fatalf("AddBucket(raw again) = (%+v, %v)", again, added)
	}

	// The three are given together, in Azure's own words.
	partial := azureContainer("partial", "otherdata")
	partial.Region = stringPointer("eastus")
	refusedBucket(t, service, partial, apierr.CodeInvalidRequest)
	refusedBucket(t, service, priced("unknown", "otherdata", "eastus", "Premium", "LRS"), apierr.CodeInvalidRequest)
}
