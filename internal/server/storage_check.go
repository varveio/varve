// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// CheckNewStorage reads a Bucket by the address and options given, and
// records nothing.
func (ops *operations) CheckNewStorage(ctx context.Context, request apiv1.CheckNewStorageRequestObject) (apiv1.CheckNewStorageResponseObject, error) {
	if !ops.servesStorage() || !ops.servesExplore() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	if scheme, _, isURI := strings.Cut(request.Body.URI, "://"); isURI {
		if proto, ok := storage.RemoteFilesystemProtocolOfScheme(scheme); ok && !proto.Capabilities.Live {
			return nil, apierr.New(apierr.CodeStorageNotListable, fmt.Sprintf("%s storage is not live-listable", proto.Label), map[string]any{"protocol": proto.Name, "uri": request.Body.URI})
		}
	}
	bucket, err := parseBucketTarget(request.Body.URI, request.Body.Options, request.Body.CloudAccountID, request.Body.Anonymous)
	if err != nil {
		return nil, err
	}
	record, assumed, err := ops.backend.Service.BucketToCheck(ctx, bucket)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, "")
	}
	check, err := ops.backend.Explore.CheckBucket(ctx, record)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, "")
	}
	if check.Reason == "" {
		check.Suggested = assumed
	}
	return apiv1.CheckNewStorage200JSONResponse(storageCheckToWire(record, check)), nil
}

// CheckStorage reads a recorded Bucket by its own settings.
func (ops *operations) CheckStorage(ctx context.Context, request apiv1.CheckStorageRequestObject) (apiv1.CheckStorageResponseObject, error) {
	if !ops.servesExplore() {
		return nil, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if id.Type != extid.Bucket {
		if record, fsErr := ops.backend.Store.GetFilesystemByID(ctx, id.Payload); fsErr == nil && record.IsRemote() {
			return nil, storage.RemoteFilesystemNotLiveListable(id, *record.Remote)
		}
		return nil, invalidParameter("storage", "a Filesystem is checked with its machine (checkMachineFilesystemMarkers)")
	}
	bucket, check, err := ops.backend.Explore.CheckRecordedBucket(ctx, id)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, id.String())
	}
	return apiv1.CheckStorage200JSONResponse(storageCheckToWire(bucket, check)), nil
}

// storageCheckToWire is check of bucket on the wire.
func storageCheckToWire(bucket storage.BucketRecord, check storage.BucketCheck) apiv1.StorageCheck {
	protocol, _ := storage.ProtocolOf(bucket.Provider)
	answer := apiv1.StorageCheck{Reachable: check.Reason == "", SuggestedOptions: optionsToWire(protocol, check.Suggested)}
	if check.Reason != "" {
		answer.Reason = &check.Reason
	}
	return answer
}
