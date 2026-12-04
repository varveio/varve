// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestAnonymousBucketHasNoCredentialsToState records a Bucket as public,
// compares anonymous on a repeat, and refuses it beside a profile on an add
// and on the Bucket an update leaves.
func TestAnonymousBucketHasNoCredentialsToState(t *testing.T) {
	ctx := context.Background()
	service := testService(t)
	open := func(anonymous *bool, profile *string) storage.NewBucket {
		return storage.NewBucket{
			Provider:   storage.BucketProviderS3,
			Name:       "example-public",
			Slug:       stringPointer("open"),
			Region:     stringPointer("us-east-1"),
			Anonymous:  anonymous,
			AWSProfile: profile,
		}
	}

	_, _, err := service.AddBucket(ctx, open(boolPointer(true), stringPointer("lab")))
	assertField(t, err, apierr.CodeInvalidRequest, "anonymous")

	added, created, err := service.AddBucket(ctx, open(boolPointer(true), nil))
	if err != nil || !created || !added.Bucket.Anonymous {
		t.Fatalf("AddBucket(anonymous) = %+v, %v, %v; want a new anonymous Bucket", added.Bucket, created, err)
	}
	if _, created, err := service.AddBucket(ctx, open(nil, nil)); err != nil || created {
		t.Fatalf("repeat without anonymous = %v, %v; want the Bucket as it is", created, err)
	}
	_, _, err = service.AddBucket(ctx, open(boolPointer(false), nil))
	assertField(t, err, apierr.CodeStorageConflict, "anonymous")

	ref := storage.StorageRef{Slug: "open"}
	profile := &storage.S3Update{Profile: storage.Setting[string]{Set: true, Value: stringPointer("lab")}}
	_, err = service.UpdateStorage(ctx, ref, storage.StorageUpdate{S3: profile})
	assertField(t, err, apierr.CodeInvalidRequest, "anonymous")

	updated, err := service.UpdateStorage(ctx, ref, storage.StorageUpdate{Anonymous: boolPointer(false), S3: profile})
	if err != nil || updated.Bucket.Anonymous || updated.Bucket.AWSProfile == nil {
		t.Fatalf("UpdateStorage(private, profile) = %+v, %v; want a private Bucket with its profile", updated.Bucket, err)
	}
}

func assertField(t *testing.T, err error, code apierr.Code, field string) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code || failure.Details()["field"] != field {
		t.Fatalf("error = %v, want %s on %s", err, code, field)
	}
}
