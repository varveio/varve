// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// AddStorage adds a Filesystem or a Bucket, or answers the one recorded
// at the same identity. A Bucket can opt into a location lookup. The answer
// reports when its provider could not perform the requested lookup.
func (ops *operations) AddStorage(ctx context.Context, request apiv1.AddStorageRequestObject) (apiv1.AddStorageResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	filesystem, bucket, _, err := storageRequestSettings(request.Body, nil)
	if err != nil {
		return nil, err
	}

	if filesystem != nil {
		refresh := request.Body.Refresh
		machineParam := ""
		if settings, err := request.Body.Settings.AsNewFilesystem(); err == nil && settings.MachineID != nil {
			machineParam = *settings.MachineID
		}
		return ops.createFilesystem(ctx, *filesystem, refresh == nil || *refresh, machineParam)
	}

	resource, created, skipped, err := ops.backend.Service.AddBucketWithReceipt(ctx, bucket)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, "")
	}
	stored, err := ops.backend.storageFromResource(resource)
	if err != nil {
		return nil, err
	}

	result := apiv1.CreateStorageResult{
		Storage:               stored,
		Created:               created,
		LocationLookupSkipped: skipped,
	}
	if created {
		return apiv1.AddStorage201JSONResponse(result), nil
	}
	return apiv1.AddStorage200JSONResponse(result), nil
}

// newBucket is a request for a Bucket as the domain adds it. It refuses
// what the request boundary owns: a member a Bucket does not take and a
// cloud account that is not given by its ID. The domain checks the tags.
func newBucket(body apiv1.CreateStorageRequest) (storage.NewBucket, error) {
	if body.Refresh != nil {
		return storage.NewBucket{}, invalidMember("refresh", "is not taken by a Bucket, which registers nothing when it is added")
	}

	bucket := storage.NewBucket{
		Slug:               body.Slug,
		Description:        body.Description,
		LiveListing:        body.LiveListing,
		InventoryRetention: (*storage.InventoryRetention)(body.InventoryRetention),
		Anonymous:          body.Anonymous,
		Reader:             (*storage.BucketReader)(body.Reader),
		LookupLocation:     body.LookupLocation != nil && *body.LookupLocation,
	}
	if body.Tags != nil {
		bucket.Tags = *body.Tags
	}
	if body.CloudAccountID != nil {
		account, err := extid.ParseAs(*body.CloudAccountID, extid.CloudAccount)
		if err != nil {
			return storage.NewBucket{}, invalidMember("cloud_account_id", "is not a cloud account ID")
		}
		bucket.CloudAccount = &account.Payload
	}

	return bucket, nil
}
