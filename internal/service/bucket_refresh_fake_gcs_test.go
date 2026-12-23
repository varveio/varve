// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	cloudstorage "cloud.google.com/go/storage"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/fakegcsserver"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testdocker"
)

const fakeGCSServerImage = "fsouza/fake-gcs-server:1.55.1"

func TestBucketRefreshAgainstFakeGCSServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	testdocker.RequireLinux(ctx, t, os.Getenv("VARVE_REQUIRE_FAKE_GCS") == "1")

	container, err := fakegcsserver.Run(ctx, fakeGCSServerImage)
	testcontainers.CleanupContainer(t, container)
	if err != nil {
		t.Fatalf("start fake GCS server: %v", err)
	}

	emulatorHost, err := container.StorageURL(ctx)
	if err != nil {
		t.Fatalf("resolve fake GCS server URL: %v", err)
	}
	t.Setenv("STORAGE_EMULATOR_HOST", emulatorHost)

	provider, err := cloudstorage.NewClient(ctx)
	if err != nil {
		t.Fatalf("configure fixture GCS client: %v", err)
	}
	t.Cleanup(func() {
		if err := provider.Close(); err != nil {
			t.Errorf("close fixture GCS client: %v", err)
		}
	})

	bucketName := "varve-fake-gcs-refresh"
	if err := provider.Bucket(bucketName).Create(ctx, "", nil); err != nil {
		t.Fatalf("create fixture Bucket: %v", err)
	}

	exactKey := "parent/exact +%2F.txt"
	writeGCSObject(t, ctx, provider, bucketName, "parent/item", []byte{'x'})
	writeGCSObject(t, ctx, provider, bucketName, exactKey, []byte("exact!"))
	writeGCSObject(t, ctx, provider, bucketName, "outside.txt", []byte("out"))

	record := openV1Record(t)
	created, err := record.AddStorage(ctx, apiv1.CreateStorageRequest{Kind: apiv1.StorageKindBucket, Protocol: new(apiv1.StorageProtocolGcs), Settings: swathtest.NewStorageSettings(apiv1.NewGCSBucket{Bucket: bucketName}), LiveListing: new(true)})
	if err != nil {
		t.Fatalf("create configured Bucket: %v", err)
	}
	storageID := swathtest.StorageIDOf(t, created.Storage)
	for _, path := range []string{"parent/", exactKey, "parent/missing +%2F.txt"} {
		if _, err := record.Register(ctx, created.Storage.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(false)}); err != nil {
			t.Fatalf("register %q: %v", path, err)
		}
	}

	// fake-gcs-server lists every child of a level whatever the page size
	// asks, which swath refuses; real Cloud Storage keeps to it.
	contents := liveContents(t, ctx, record.backend.Explore, storageID, "parent/", 100)
	if want := []string{"object " + exactKey, "object parent/item"}; !reflect.DeepEqual(contents, want) {
		t.Fatalf("live contents of parent/ = %q, want %q", contents, want)
	}

	parentObservation := refreshedBucketPath(t, ctx, record, storageID, "parent/", storage.PathRefreshRequest{})
	assertStats(t, "parent/", parentObservation, 2, 7)

	exact := refreshedBucketPath(t, ctx, record, storageID, exactKey, storage.PathRefreshRequest{})
	if exact == nil || exact.Kind != observation.KindObject || exact.Exact == nil || exact.Exact.Bytes != 6 || exact.Exact.ModifiedAt == nil || exact.Stats != nil {
		t.Fatalf("exact object = %#v", exact)
	}

	missing := refreshedBucketPath(t, ctx, record, storageID, "parent/missing +%2F.txt", storage.PathRefreshRequest{})
	if missing == nil || missing.Kind != observation.KindAbsent || missing.Coverage != observation.CoverageFull || missing.Stats != nil || missing.Exact != nil {
		t.Fatalf("missing object = %#v, want a full absent observation", missing)
	}
}

func writeGCSObject(t *testing.T, ctx context.Context, provider *cloudstorage.Client, bucket, key string, body []byte) {
	t.Helper()

	writer := provider.Bucket(bucket).Object(key).NewWriter(ctx)
	if _, err := writer.Write(body); err != nil {
		t.Fatalf("write fixture object %q: %v", key, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close fixture object %q: %v", key, err)
	}
}
