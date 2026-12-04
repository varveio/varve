// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// addTestCloudAccount stores account as it is through the store's add,
// which reports a conflict as storage.ErrCloudAccountConflict.
func addTestCloudAccount(ctx context.Context, store *Store, account storage.CloudAccountRecord) error {
	_, _, err := store.AddCloudAccount(ctx, func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		return account, true, nil
	})

	return err
}

func TestCloudAccountMetadataAndBucketCount(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Now().UTC()
	account := storage.CloudAccountRecord{
		ID: extid.Payload{1}, Slug: "prod", Name: "Production", Provider: storage.CloudProviderAzure,
		Description: new("billing"), Tags: map[string]string{"team": "ops"}, CreatedAt: now, UpdatedAt: now,
	}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	bucket := storage.BucketRecord{
		ID: extid.Payload{2}, Slug: "logs", Name: "logs", Namespace: "fixtureacct", Provider: storage.BucketProviderAzure,
		CloudAccount: &account.ID, CreatedAt: now, UpdatedAt: now,
	}
	addTestBucket(t, store, bucket)

	read, err := store.GetCloudAccountByID(ctx, account.ID)
	if err != nil || read.Description == nil || *read.Description != *account.Description || !maps.Equal(read.Tags, account.Tags) || read.BucketCount != 1 {
		t.Fatalf("stored account = (%+v, %v)", read, err)
	}
	later := now.Add(time.Second)
	_, err = store.EditCloudAccount(ctx, storage.CloudAccountRef{ID: account.ID}, later, func(record storage.CloudAccountRecord, _ []storage.CloudAccountRecord) (storage.CloudAccountRecord, error) {
		record.Description = nil
		record.Tags["team"] = "finance"
		return record, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := store.ListCloudAccounts(ctx)
	if err != nil || len(accounts) != 1 {
		t.Fatalf("listed accounts = (%+v, %v)", accounts, err)
	}
	got := accounts[0]
	if got.Description != nil || got.Tags["team"] != "finance" || got.BucketCount != 1 || !got.UpdatedAt.Equal(later) {
		t.Fatalf("updated account = %+v", got)
	}
}

// errCloudAccountInUse is refuseCloudAccountInUse's refusal.
var errCloudAccountInUse = errors.New("cloud account in use")

// refuseCloudAccountInUse is a removal check that refuses a cloud account a
// Bucket belongs to, as the service's does.
func refuseCloudAccountInUse(account storage.CloudAccountRecord) error {
	if account.BucketCount > 0 {
		return errCloudAccountInUse
	}

	return nil
}
