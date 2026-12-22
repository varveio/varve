// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// ImportInventory records a listing made elsewhere as an external
// inventory of the storage. The checks are the contract's, in its order:
// the body here, then the storage, the location and the listing in the
// import. Putting the inventory in use is not built: a request that asks
// for it is NOT_IMPLEMENTED once every check has passed, and records
// nothing.
func (ops *operations) ImportInventory(ctx context.Context, request apiv1.ImportInventoryRequestObject) (apiv1.ImportInventoryResponseObject, error) {
	if !ops.servesInventories() || ops.backend.Inventories == nil {
		return nil, errNotImplemented
	}
	body := request.Body
	if body == nil {
		return nil, invalidMember("location", "is required")
	}
	if body.Location == "" {
		return nil, invalidMember("location", "is empty")
	}
	importRequest := storage.InventoryImportRequest{Location: body.Location, Use: body.Use == nil || *body.Use}
	if body.ExpectedManifestDigest != nil {
		sha256, valid := storage.ManifestSHA256(*body.ExpectedManifestDigest)
		if !valid {
			return nil, invalidMember("expected_manifest_digest", "is not sha256: and 64 lowercase hexadecimal digits")
		}
		importRequest.ExpectedManifestSHA256 = sha256
	}

	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	record, created, err := ops.backend.Inventories.Import(ctx, id, importRequest)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}
	inventory, err := inventoryWire(ops.withInventoryDetails(ctx, record), ops.backend.managedHome(), !ops.backend.ReadOnly)
	if err != nil {
		return nil, err
	}

	result := apiv1.CreateInventoryResult{Inventory: inventory, Created: created}
	if created {
		return apiv1.ImportInventory201JSONResponse(result), nil
	}
	return apiv1.ImportInventory200JSONResponse(result), nil
}

// ListInventories answers one page of inventories, newest first, of one
// storage or of all. Every listing of that scope no process carries any
// more is settled first, so the status filter and the page see it ended.
func (ops *operations) ListInventories(ctx context.Context, request apiv1.ListInventoriesRequestObject) (apiv1.ListInventoriesResponseObject, error) {
	if !ops.servesInventories() {
		return nil, errNotImplemented
	}
	params := request.Params
	var filter storage.InventoryFilter
	if params.Status != nil {
		statuses := make([]string, 0, len(*params.Status))
		for _, status := range *params.Status {
			if !status.Valid() {
				return nil, invalidMember("status", "is not an inventory status")
			}
			statuses = append(statuses, string(status))
		}
		slices.Sort(statuses)
		filter.Status = storage.InventoryStatusSelection(strings.Join(slices.Compact(statuses), ","))
	}
	limit, err := storagePageLimit(params.Limit)
	if err != nil {
		return nil, err
	}

	storageParam := ""
	if params.Storage != nil {
		storageParam = *params.Storage
		id, err := ops.resolveStorage(ctx, storageParam)
		if err != nil {
			return nil, err
		}
		filter.Storage = &id
	}

	list := inventoryList(filter, limit)
	var from *storage.InventoryKey
	_, err = list.afterKey(params.Cursor, func(after string) bool {
		key, valid := parseInventoryKey(after)
		if valid {
			from = &key
		}
		return valid
	})
	if err != nil {
		return nil, err
	}
	if err := ops.settleStopped(ctx, filter.Storage); err != nil {
		return nil, err
	}
	var total int64
	records, err := ops.readSettled(ctx, storage.SettledByList, func() (records []storage.InventoryRecord, err error) {
		records, total, err = ops.backend.Store.ListInventoryRecords(ctx, filter, from, limit+1)
		return records, err
	})
	if err != nil {
		return nil, domainError(err, storageParam)
	}
	for index := range records {
		records[index] = ops.withInventoryDetails(ctx, records[index])
	}
	return inventoryPage(list, records, total, limit, ops.backend.managedHome(), !ops.backend.ReadOnly)
}

// GetInventory answers one inventory, settled first when no process
// carries its listing any more.
func (ops *operations) GetInventory(ctx context.Context, request apiv1.GetInventoryRequestObject) (apiv1.GetInventoryResponseObject, error) {
	if !ops.servesInventories() {
		return nil, errNotImplemented
	}
	id, err := extid.ParseInventoryID(request.Inventory)
	if err != nil {
		return nil, inventoryNotFound(request.Inventory)
	}

	var record storage.InventoryRecord
	_, err = ops.readSettled(ctx, storage.SettledByShow, func() ([]storage.InventoryRecord, error) {
		var err error
		record, err = ops.backend.Store.GetInventoryRecord(ctx, id.Payload)
		return []storage.InventoryRecord{record}, err
	})
	if errors.Is(err, storage.ErrInventoryNotFound) {
		return nil, inventoryNotFound(request.Inventory)
	}
	if err != nil {
		return nil, domainError(err, "")
	}
	inventory, err := inventoryWire(ops.withInventoryDetails(ctx, record), ops.backend.managedHome(), !ops.backend.ReadOnly)
	if err != nil {
		return nil, err
	}
	return apiv1.GetInventory200JSONResponse(inventory), nil
}

// servesInventories reports whether the handler has the record the
// inventory reads need.
func (ops *operations) servesInventories() bool {
	return ops.backend.Store != nil
}

// settleStopped settles every active inventory of the storage id, of all
// when nil, whose listing no process carries any more, before a list
// meets it as active.
func (ops *operations) settleStopped(ctx context.Context, id *extid.StorageID) error {
	if ops.backend.Lister == nil {
		return nil
	}
	return domainError(ops.backend.Lister.SettleStopped(ctx, id), "")
}

// readSettled reads records with read, settling and reading them again
// while one is active with no process carrying its listing, when this
// server's lister carries managed listings (storage.InventoryLister.ReadSettledBy).
func (ops *operations) readSettled(ctx context.Context, by storage.SettledBy, read func() ([]storage.InventoryRecord, error)) ([]storage.InventoryRecord, error) {
	if ops.backend.Lister == nil {
		return read()
	}
	return ops.backend.Lister.ReadSettledBy(ctx, by, read)
}

// withInventoryDetails adds workspace facts to the captured record.
func (ops *operations) withInventoryDetails(ctx context.Context, record storage.InventoryRecord) storage.InventoryRecord {
	if ops.backend.Lister != nil {
		record = ops.backend.Lister.WithDetails(ctx, record)
	}
	return record
}

// withProgress adds the latest listing sample to a root refresh receipt.
func (ops *operations) withProgress(record storage.InventoryRecord) storage.InventoryRecord {
	if ops.backend.Lister == nil {
		return record
	}
	return ops.backend.Lister.WithProgress(record)
}

// inventoryList is what a cursor of listInventories binds: the operation,
// the storage and status it is filtered to, and the limit.
func inventoryList(filter storage.InventoryFilter, limit int) listRequest {
	storageID := ""
	if filter.Storage != nil {
		storageID = filter.Storage.String()
	}
	return listRequest{Operation: "listInventories", Filter: storageID + " " + string(filter.Status), Limit: limit}
}

// inventoryPage is the page of records, which holds one more than limit
// when another page follows.
func inventoryPage(list listRequest, records []storage.InventoryRecord, total int64, limit int, home string, probe bool) (apiv1.ListInventories200JSONResponse, error) {
	page := apiv1.ListInventories200JSONResponse{Items: []apiv1.Inventory{}, Total: total}
	for index, record := range records {
		if index == limit {
			page.NextCursor = list.next(inventoryKey(page.Items[limit-1]))
			break
		}
		inventory, err := inventoryWire(record, home, probe)
		if err != nil {
			return apiv1.ListInventories200JSONResponse{}, err
		}
		page.Items = append(page.Items, inventory)
	}

	return page, nil
}

func inventoryNotFound(param string) error {
	return apierr.New(apierr.CodeInventoryNotFound, fmt.Sprintf(`no inventory is called "%s"`, param), map[string]any{"inventory": param})
}
