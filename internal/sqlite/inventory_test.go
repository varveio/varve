// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

func TestInventoryHandleAttachmentLeavesRefreshGenerationAlone(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	record := storage.BucketRecord{ID: extid.Payload{1}, Slug: "fixture", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "fixture", CreatedAt: now, UpdatedAt: now}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	publishObservation(t, store, id, "", storage.ObservationRecord{
		Source:     storage.ObservationSourceLive,
		Kind:       observation.KindPrefix,
		Coverage:   observation.CoverageFull,
		Stats:      &storage.StatsRecord{SizeBytes: new(int64(0))},
		ObservedAt: now,
	})
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || before.RefreshGeneration <= 0 {
		t.Fatalf("root generation before attachment = %d, %v; want positive", before.RefreshGeneration, err)
	}

	binding, err := store.InventoryAttachmentBinding(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if bucket, ok := binding.Bucket(); !ok || bucket.Name != "fixture" {
		t.Fatalf("binding = %+v", binding)
	}
	handle := storage.InventoryHandleRecord{Location: "s3://fixtures/run/", PublishedAt: now, AttachedAt: now, ManifestSHA256: strings.Repeat("0", 64), Snapshot: []byte(`{"sealed":"pins"}`)}
	if _, err := store.AttachInventoryHandle(ctx, id, handle, nil); err != nil {
		t.Fatal(err)
	}

	root, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: ""})
	if err != nil || root.RefreshGeneration != before.RefreshGeneration {
		t.Fatalf("root generation after attachment = %d, %v; want %d", root.RefreshGeneration, err, before.RefreshGeneration)
	}
	stored, found, err := store.GetInventoryHandle(ctx, id)
	if err != nil || !found || stored.Location != handle.Location || string(stored.Snapshot) != string(handle.Snapshot) || !stored.AttachedAt.Equal(now) {
		t.Fatalf("handle round trip = (%+v, %t, %v)", stored, found, err)
	}

	missing := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	if _, err := store.InventoryAttachmentBinding(ctx, missing); !errors.Is(err, storage.ErrStorageNotFound) {
		t.Fatalf("missing Bucket binding = %v", err)
	}
}

func TestBucketListingBindingReadsThroughItsOwnElseItsAccountsProfile(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	account := storage.CloudAccountRecord{ID: extid.Payload{1}, Slug: "prod", Name: "Production", Provider: storage.CloudProviderAWS, AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, account); err != nil {
		t.Fatal(err)
	}
	// The adapter stores a profile on any cloud account handed to it; the
	// service refuses one on a GCP account.
	project := storage.CloudAccountRecord{ID: extid.Payload{4}, Slug: "research", Name: "Research", Provider: storage.CloudProviderGCP, AWSProfile: stringPointer("prod-read"), CreatedAt: now, UpdatedAt: now}
	if err := addTestCloudAccount(ctx, store, project); err != nil {
		t.Fatal(err)
	}
	s3 := storage.BucketRecord{ID: extid.Payload{2}, Slug: "logs", Provider: storage.BucketProviderS3, Namespace: "aws", Name: "logs", Region: stringPointer("us-east-1"), UsePathStyle: boolPointer(false), CreatedAt: now, UpdatedAt: now}
	gcs := storage.BucketRecord{ID: extid.Payload{3}, Slug: "research", Provider: storage.BucketProviderGCS, Namespace: "gcs", Name: "research", CloudAccount: &project.ID, CreatedAt: now, UpdatedAt: now}
	for _, record := range []storage.BucketRecord{s3, gcs} {
		addTestBucket(t, store, record)
	}

	profileOf := func(id extid.Payload) *string {
		t.Helper()
		binding, err := store.InventoryListingBinding(ctx, extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: id}})
		if err != nil {
			t.Fatal(err)
		}
		bucket, ok := binding.Bucket()
		if !ok {
			t.Fatal("not a Bucket binding")
		}
		return bucket.AWSProfile
	}
	change := func(edit func(*storage.BucketRecord)) {
		t.Helper()
		id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: s3.ID}}
		_, err := store.UpdateStorage(ctx, storage.StorageRef{ID: &id}, now, func(current storage.Resource, _ storage.RecordLookup) (storage.Resource, error) {
			changed := *current.Bucket
			edit(&changed)
			current.Bucket = &changed
			return current, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Without a profile of its own or an account, the ambient chain reads it.
	if got := profileOf(s3.ID); got != nil {
		t.Fatalf("profile without one = %q, want none", *got)
	}
	change(func(record *storage.BucketRecord) { record.CloudAccount = &account.ID })
	if got := profileOf(s3.ID); got == nil || *got != "prod-read" {
		t.Fatalf("profile through the account = %v, want prod-read", got)
	}
	change(func(record *storage.BucketRecord) { record.AWSProfile = stringPointer("audit") })
	if got := profileOf(s3.ID); got == nil || *got != "audit" {
		t.Fatalf("profile of its own = %v, want audit", got)
	}

	// A GCS Bucket is never read with an AWS profile, whatever its account has.
	if got := profileOf(gcs.ID); got != nil {
		t.Fatalf("GCS profile = %q, want none", *got)
	}
}
