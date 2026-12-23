// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func (ops *operations) refreshRoot(ctx context.Context, request apiv1.RefreshPathRequestObject) (apiv1.RefreshPathResponseObject, error) {
	if ops.backend.Lister == nil {
		return nil, errNotImplemented
	}
	if _, err := refreshRequest(request.Body); err != nil {
		return nil, err
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if err := ops.storageExists(ctx, request.Storage, id); err != nil {
		return nil, err
	}
	if err := ops.pathRegistered(ctx, request.Storage, id, ""); err != nil {
		return nil, err
	}

	create, err := rootListingRequest(request.Body)
	if err != nil {
		return nil, err
	}
	record, created, err := ops.backend.Lister.Create(ctx, id, create)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	inventory, err := inventoryWire(ops.withProgress(record), ops.backend.managedHome(), !ops.backend.ReadOnly)
	if err != nil {
		return nil, err
	}

	return apiv1.RefreshPath202JSONResponse{Inventory: inventory, Created: created}, nil
}

// rootListingRequest checks the source before the members refused on a
// root, with inventory_id taking precedence over the other members.
func rootListingRequest(body *apiv1.RefreshRequest) (storage.InventoryCreateRequest, error) {
	if body == nil {
		return storage.InventoryCreateRequest{}, nil
	}
	if body.Source != nil && *body.Source == apiv1.SourceInventory {
		return storage.InventoryCreateRequest{}, invalidMember("source", "must be live for the root")
	}
	var field string
	switch {
	case body.InventoryID != nil:
		field = "inventory_id"
	case body.RequireFull != nil:
		field = "require_full"
	case body.MaxDurationSeconds != nil:
		field = "max_duration_seconds"
	case body.MaxEntryCount != nil:
		field = "max_entry_count"
	case body.ExpectedInventoryID != nil:
		field = "expected_inventory_id"
	}
	if field != "" {
		return storage.InventoryCreateRequest{}, invalidMember(field, "is not taken for the root")
	}
	return storage.InventoryCreateRequest{AnonymousGiven: body.Anonymous != nil, Anonymous: body.Anonymous != nil && *body.Anonymous}, nil
}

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
	inventory, err := inventoryWire(ops.withProgress(result.Inventory), ops.backend.managedHome(), !ops.backend.ReadOnly)
	if err != nil {
		failure := errorBody(err)
		item.Error = &failure
		return item
	}
	item.Inventory = &inventory
	item.Created = result.Created
	return item
}
