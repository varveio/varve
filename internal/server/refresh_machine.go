// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// RefreshMachine starts or joins a listing of every Filesystem of the
// record's machine and reports the result of each in slug order.
func (ops *operations) RefreshMachine(ctx context.Context, request apiv1.RefreshMachineRequestObject) (apiv1.RefreshMachineResponseObject, error) {
	if !ops.servesInventories() || ops.backend.Lister == nil {
		return nil, errNotImplemented
	}
	machine, err := ops.resolveMachine(ctx, request.Machine)
	if err != nil {
		return nil, err
	}
	if err := ops.requireOwnMachine(ctx, machine); err != nil {
		return nil, err
	}

	results, err := ops.backend.Lister.RefreshMachine(ctx, machine.ID)
	if err != nil {
		return nil, machineError(err, request.Machine)
	}
	report := apiv1.RefreshMachine202JSONResponse{
		MachineID: machineID(machine),
		Items:     make([]apiv1.MachineRefreshItem, 0, len(results)),
	}
	for _, result := range results {
		report.Items = append(report.Items, ops.machineRefreshItem(result))
	}
	return report, nil
}

func (ops *operations) machineRefreshItem(result storage.FilesystemRefresh) apiv1.MachineRefreshItem {
	item := apiv1.MachineRefreshItem{
		StorageID: result.StorageID.String(),
		Slug:      result.Slug,
	}
	if result.Err != nil {
		named := result.StorageID.String()
		if result.Slug != nil {
			named = *result.Slug
		}
		failure := errorBody(domainError(result.Err, named))
		item.Error = &failure
		return item
	}
	inventory, err := ops.backend.showInventory(ops.withProgress(result.Inventory))
	if err != nil {
		failure := errorBody(err)
		item.Error = &failure
		return item
	}
	item.Inventory = &inventory
	item.Created = result.Created
	return item
}
