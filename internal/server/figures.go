// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// BuildFigures counts the inventory in use of the Bucket the route names
// into stored figures and answers what it counted
// (api/v1/spec/api/buildFigures.md).
func (ops *operations) BuildFigures(ctx context.Context, request apiv1.BuildFiguresRequestObject) (apiv1.BuildFiguresResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	build, err := ops.backend.Service.BuildFigures(ctx, id)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}
	return apiv1.BuildFigures200JSONResponse{
		StorageID:       id.String(),
		InventoryID:     extid.NewInventoryID(build.InventoryID).String(),
		ManifestDigest:  apiv1.ManifestDigest(storage.ManifestDigest(build.ManifestSHA256)),
		PathCount:       int64(build.Paths),
		ObjectCount:     build.Objects,
		TotalBytes:      build.Bytes,
		UnsizedFiles:    build.UnsizedObjects,
		Coverage:        apiv1.Coverage(build.Coverage),
		CappedPathCount: int64(build.CappedProfiles),
		ElapsedSeconds:  build.Elapsed.Seconds(),
	}, nil
}
