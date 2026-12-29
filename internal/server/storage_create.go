// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"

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
	if stated := request.Body.Filesystem; stated != nil {
		if stated.ExternalURI != nil {
			return ops.addRemoteFilesystem(ctx, *request.Body, storage.ExternalFilesystemProtocolName, *stated.ExternalURI)
		}
		filesystem, err := newFilesystem(*request.Body)
		if err != nil {
			return nil, err
		}
		machineParam := ""
		if stated.MachineID != nil {
			machineParam = *stated.MachineID
		}
		refresh := request.Body.Refresh
		return ops.createFilesystem(ctx, filesystem, refresh == nil || *refresh, machineParam)
	}
	if request.Body.URI != nil {
		if scheme, _, isURI := strings.Cut(*request.Body.URI, "://"); isURI {
			if protocol, ok := storage.TreeProtocolForScheme(scheme); ok {
				return ops.addRemoteFilesystem(ctx, *request.Body, protocol.Name, *request.Body.URI)
			}
		}
	}

	bucket, err := newBucket(*request.Body)
	if err != nil {
		return nil, err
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

// addRemoteFilesystem adds a remote or imported Filesystem (such as hdfs://
// or an import-only external filesystem via filesystem.external_uri).
func (ops *operations) addRemoteFilesystem(ctx context.Context, body apiv1.CreateStorageRequest, protocolName, uri string) (apiv1.AddStorageResponseObject, error) {
	switch {
	case body.Options != nil:
		return nil, invalidMember("options", "is not taken by a remote or imported Filesystem")
	case body.Refresh != nil:
		return nil, invalidMember("refresh", "is not taken by a remote or imported Filesystem")
	case body.LookupLocation != nil:
		return nil, invalidMember("lookup_location", "is not taken by a remote or imported Filesystem")
	case body.CloudAccountID != nil:
		return nil, invalidMember("cloud_account_id", "is not taken by a remote or imported Filesystem")
	case body.Anonymous != nil:
		return nil, invalidMember("anonymous", "is not taken by a remote or imported Filesystem")
	case body.PricingSettings != nil:
		return nil, invalidMember("pricing_settings", "is not taken by a remote or imported Filesystem")
	}

	req := storage.NewRemoteFilesystem{
		Protocol:           protocolName,
		URI:                uri,
		Slug:               body.Slug,
		Description:        body.Description,
		LiveListing:        body.LiveListing,
		InventoryRetention: (*storage.InventoryRetention)(body.InventoryRetention),
		Reader:             (*storage.BucketReader)(body.Reader),
	}
	if body.Tags != nil {
		req.Tags = *body.Tags
	}
	if body.Attributes != nil {
		req.Attributes = *body.Attributes
	}

	resource, created, err := ops.backend.Service.AddRemoteFilesystem(ctx, req)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, "")
	}
	stored, err := ops.backend.storageFromResource(resource)
	if err != nil {
		return nil, err
	}
	result := apiv1.CreateStorageResult{
		Storage: stored,
		Created: created,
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

	if body.URI == nil {
		return storage.NewBucket{}, invalidMember("uri", "is required for a Bucket")
	}
	bucket, err := parseBucketTarget(*body.URI, body.Options, body.CloudAccountID, body.Anonymous)
	if err != nil {
		return storage.NewBucket{}, err
	}
	bucket.Slug = body.Slug
	bucket.Description = body.Description
	bucket.LiveListing = body.LiveListing
	bucket.InventoryRetention = (*storage.InventoryRetention)(body.InventoryRetention)
	bucket.Reader = (*storage.BucketReader)(body.Reader)
	bucket.LookupLocation = body.LookupLocation != nil && *body.LookupLocation
	if stated := body.PricingSettings; stated != nil {
		bucket.Pricing = storage.BucketPricing{
			Location: stated.Location, LocationType: (*string)(stated.LocationType),
			Region: stated.Region, AccountKind: (*string)(stated.AccountKind), Redundancy: (*string)(stated.Redundancy),
		}
		if stated.DataLocations != nil {
			bucket.Pricing.DataLocations = *stated.DataLocations
		}
	}
	if body.Tags != nil {
		bucket.Tags = *body.Tags
	}
	if body.Attributes != nil {
		bucket.Attributes = *body.Attributes
	}

	return bucket, nil
}

// parseBucketTarget parses the URI, options, cloud account ID and anonymous
// flag shared by AddStorage and CheckNewStorage.
func parseBucketTarget(uri string, options *apiv1.OptionValues, cloudAccountID *string, anonymous *bool) (storage.NewBucket, error) {
	var optionText map[string]string
	if options != nil {
		if scheme, _, hasScheme := strings.Cut(uri, "://"); hasScheme {
			if protocol, _, known := storage.ProtocolOrAlias(scheme); known {
				if err := checkOptionTypes(protocol.Provider, *options); err != nil {
					return storage.NewBucket{}, err
				}
			}
		}
		optionText = storage.OptionValuesToText(*options)
	}

	bucket, err := storage.ParseBucketURIWithOptions(uri, optionText)
	if err != nil {
		return storage.NewBucket{}, err
	}

	bucket.Anonymous = anonymous
	if cloudAccountID != nil {
		account, err := extid.ParseAs(*cloudAccountID, extid.CloudAccount)
		if err != nil {
			return storage.NewBucket{}, invalidMember("cloud_account_id", "is not a cloud account ID")
		}
		bucket.CloudAccount = &account.Payload
	}
	return bucket, nil
}
