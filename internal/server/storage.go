// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
)

// ListStorage answers the Filesystems and Buckets of the record, both kinds
// in one list in slug order, read from the record alone in one snapshot.
func (ops *operations) ListStorage(ctx context.Context, request apiv1.ListStorageRequestObject) (apiv1.ListStorageResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	var kind apiv1.StorageKind
	if request.Params.Kind != nil {
		kind = *request.Params.Kind
		if !kind.Valid() {
			return nil, invalidMember("kind", "is neither filesystem nor bucket")
		}
	}
	limit, err := storagePageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	after, err := storageList(kind, limit).afterKey(request.Params.Cursor, issuedStorageKey)
	if err != nil {
		return nil, err
	}

	resources, err := ops.backend.Store.ListResources(ctx)
	if err != nil {
		return nil, domainError(err, "")
	}
	matching := make([]apiv1.Storage, 0, len(resources))
	for _, resource := range resources {
		item, err := ops.backend.storageFromResource(resource)
		if err != nil {
			return nil, err
		}
		if kind == "" || item.Kind == kind {
			matching = append(matching, item)
		}
	}
	slices.SortFunc(matching, func(left, right apiv1.Storage) int {
		return strings.Compare(storageKey(left), storageKey(right))
	})

	return apiv1.ListStorage200JSONResponse(storagePage(matching, kind, after, limit)), nil
}

// GetStorage answers one Filesystem or Bucket, read from the record alone.
func (ops *operations) GetStorage(ctx context.Context, request apiv1.GetStorageRequestObject) (apiv1.GetStorageResponseObject, error) {
	if !ops.servesStorage() {
		return nil, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	resource, err := ops.backend.Store.GetResource(ctx, id)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	result, err := ops.backend.storageFromResource(resource)
	if err != nil {
		return nil, err
	}

	return apiv1.GetStorage200JSONResponse(result), nil
}

// servesStorage reports whether the handler has the domain and record the
// storage operations need.
func (ops *operations) servesStorage() bool {
	return ops.backend.Service != nil && ops.backend.Store != nil
}
