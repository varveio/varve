// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// CreateInventory starts a listing of a whole Filesystem or Bucket as a
// new managed inventory and answers it pending, 201; or the listing of the
// whole storage already on its way, 200. The checks are the contract's, in
// its order: the body here, then the storage, then the lister's.
func (ops *operations) CreateInventory(ctx context.Context, request apiv1.CreateInventoryRequestObject) (apiv1.CreateInventoryResponseObject, error) {
	if !ops.servesInventories() || ops.backend.Lister == nil {
		return nil, errNotImplemented
	}
	var create storage.InventoryCreateRequest
	if body := request.Body; body != nil {
		if body.Anonymous != nil {
			create.AnonymousGiven = true
			create.Anonymous = *body.Anonymous
		}
		if body.Report != nil {
			var options map[string]string
			if body.Report.Options != nil {
				if format, ok := storage.LookupReportFormat(body.Report.Format); ok {
					var err error
					options, err = storage.ReportOptionValuesToText(format, *body.Report.Options, "report.")
					if err != nil {
						return nil, err
					}
				}
			}
			create.Report = &storage.ReportCreateRequest{
				Format:   body.Report.Format,
				Location: body.Report.Location,
				Options:  options,
			}
		}
	}

	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	record, created, err := ops.backend.Lister.Create(ctx, id, create)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	inventory, err := ops.backend.showInventory(ops.withInventoryDetails(ctx, record))
	if err != nil {
		return nil, err
	}

	result := apiv1.CreateInventoryResult{Inventory: inventory, Created: created}
	if created {
		return apiv1.CreateInventory201JSONResponse(result), nil
	}
	return apiv1.CreateInventory200JSONResponse(result), nil
}
