// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

// Record is a record served through a v1 handler in this process, read and
// written with the v1 client over it. A test composes the record's backend
// and builds the client over the handler that serves it.
type Record struct {
	Client *apiv1.ClientWithResponses
}

// AddFilesystem adds a Filesystem at directory.
func (record *Record) AddFilesystem(t *testing.T, directory string) apiv1.Storage {
	t.Helper()
	created, err := record.AddStorage(context.Background(), apiv1.CreateStorageRequest{Filesystem: &apiv1.NewFilesystem{Path: directory}})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

// AddStorage asks addStorage; an answer that is not a success is an error.
func (record *Record) AddStorage(ctx context.Context, request apiv1.CreateStorageRequest) (apiv1.CreateStorageResult, error) {
	response, err := record.Client.AddStorageWithResponse(ctx, request)
	if err != nil {
		return apiv1.CreateStorageResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

// AssertImportRefused imports the listing at location as an inventory of
// storage and fails unless the import is refused as INVALID_INVENTORY with
// reason and no inventory of the storage is recorded.
func (record *Record) AssertImportRefused(t *testing.T, storage extid.StorageID, location, reason string) {
	t.Helper()
	ctx := t.Context()
	err := record.ImportInUse(ctx, storage.String(), location)
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidInventory || portable.Details()["reason"] != reason {
		t.Fatalf("import = %v, want INVALID_INVENTORY with reason %s", err, reason)
	}

	page, err := record.Client.ListInventoriesWithResponse(ctx, &apiv1.ListInventoriesParams{Storage: new(storage.String()), Status: new(apiv1.InventoryStatusParam{apiv1.InventoryStatusCompleted})})
	if err != nil || page.JSON200 == nil || page.JSON200.Total != 0 {
		t.Fatalf("completed inventories after the refused import = (%s, %v)", page.Body, err)
	}
}

// CreateInventory asks createInventory of storage; an answer that is not
// a success is an error.
func (record *Record) CreateInventory(ctx context.Context, storage string, request apiv1.CreateInventoryRequest) (apiv1.CreateInventoryResult, error) {
	response, err := record.Client.CreateInventoryWithResponse(ctx, storage, request)
	if err != nil {
		return apiv1.CreateInventoryResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

// Entries asks listEntries of storage; an answer that is not a success is
// an error.
func (record *Record) Entries(ctx context.Context, storage string, params apiv1.ListEntriesParams) (apiv1.EntryPage, error) {
	response, err := record.Client.ListEntriesWithResponse(ctx, storage, &params)
	if err != nil {
		return apiv1.EntryPage{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// GetStorage asks getStorage; an answer that is not a success is an error.
func (record *Record) GetStorage(ctx context.Context, storage string) (apiv1.Storage, error) {
	response, err := record.Client.GetStorageWithResponse(ctx, storage)
	if err != nil {
		return apiv1.Storage{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// ImportInUse imports the dataset at location as an inventory of storage
// and fails unless its result was put in use.
func (record *Record) ImportInUse(ctx context.Context, storage, location string) error {
	imported, err := record.ImportListing(ctx, storage, Import{Location: location})
	if err != nil {
		return err
	}
	if item := imported.Inventory; !item.InUse {
		return fmt.Errorf("imported inventory %s is not in use: %+v", item.ID, item.UseError)
	}
	return nil
}

// Inventory asks getInventory of id; an answer that is not a success is
// an error.
func (record *Record) Inventory(ctx context.Context, id string) (apiv1.Inventory, error) {
	response, err := record.Client.GetInventoryWithResponse(ctx, id, nil)
	if err != nil {
		return apiv1.Inventory{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// InventoryFilesystem adds a new empty directory as a Filesystem and
// returns it with its root, the path the Filesystem records.
func (record *Record) InventoryFilesystem(t *testing.T) (apiv1.Storage, string) {
	t.Helper()
	created := record.AddFilesystem(t, t.TempDir())
	return created, FilesystemSettings(t, created).Path
}

// InventoryFilesystemID is inventoryFilesystem with the Filesystem's typed
// ID.
func (record *Record) InventoryFilesystemID(t *testing.T) (extid.StorageID, string) {
	t.Helper()
	created, root := record.InventoryFilesystem(t)
	return StorageIDOf(t, created), root
}

// ListInventory starts listing storage as a new inventory and waits until
// the listing has ended: it is a swath process the test does not hold.
func (record *Record) ListInventory(t *testing.T, storage string) apiv1.Inventory {
	t.Helper()
	created, err := record.CreateInventory(t.Context(), storage, apiv1.CreateInventoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return record.WaitInventory(t, created.Inventory.ID)
}

// Path asks getPath of storage; an answer that is not a success is an
// error.
func (record *Record) Path(ctx context.Context, storage, path string) (apiv1.Path, error) {
	response, err := record.Client.GetPathWithResponse(ctx, storage, &apiv1.GetPathParams{Path: path})
	if err != nil {
		return apiv1.Path{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// Query asks queryPaths; an answer that is not a success is an error.
func (record *Record) Query(ctx context.Context, query apiv1.PathQuery) (apiv1.PathQueryResult, error) {
	response, err := record.Client.QueryPathsWithResponse(ctx, query)
	if err != nil {
		return apiv1.PathQueryResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// Refresh refreshes path and answers the refresh published; a refresh
// that starts a listing instead (202) is an error here.
func (record *Record) Refresh(ctx context.Context, storage, path string, request apiv1.RefreshRequest) (apiv1.RefreshResult, error) {
	response, err := record.Client.RefreshPathWithResponse(ctx, storage, &apiv1.RefreshPathParams{Path: path}, request)
	if err != nil {
		return apiv1.RefreshResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// Register asks registerPath of storage; an answer that is not a success
// is an error.
func (record *Record) Register(ctx context.Context, storage string, request apiv1.CreatePathRequest) (apiv1.PathWriteResult, error) {
	response, err := record.Client.RegisterPathWithResponse(ctx, storage, request)
	if err != nil {
		return apiv1.PathWriteResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON201, response.JSON200)
}

// SwathTestBucket adds the S3 Bucket name in us-east-1 with live listing
// on.
func (record *Record) SwathTestBucket(t *testing.T, name string) apiv1.Storage {
	t.Helper()
	created, err := record.AddStorage(context.Background(), apiv1.CreateStorageRequest{
		URI: new("s3://" + name), Options: &apiv1.OptionValues{"region": "us-east-1"},
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	return created.Storage
}

// UpdatePath asks updatePath of storage; an answer that is not a success
// is an error.
func (record *Record) UpdatePath(ctx context.Context, storage, path string, patch apiv1.PathPatch) (apiv1.PathWriteResult, error) {
	response, err := record.Client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, storage, &apiv1.UpdatePathParams{Path: path}, patch)
	if err != nil {
		return apiv1.PathWriteResult{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// UpdateStorage asks updateStorage of storage; an answer that is not a
// success is an error.
func (record *Record) UpdateStorage(ctx context.Context, storage string, patch apiv1.StoragePatch) (apiv1.Storage, error) {
	response, err := record.Client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, storage, nil, patch)
	if err != nil {
		return apiv1.Storage{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// Usage asks getUsage of storage; an answer that is not a success is an
// error.
func (record *Record) Usage(ctx context.Context, storage string, params apiv1.GetUsageParams) (apiv1.PathUsage, error) {
	response, err := record.Client.GetUsageWithResponse(ctx, storage, &params)
	if err != nil {
		return apiv1.PathUsage{}, err
	}
	return FirstBody(response.StatusCode(), response.Body, response.JSON200)
}

// WaitInventory reads the inventory id until it has ended, for at most a
// minute, and returns it.
func (record *Record) WaitInventory(t *testing.T, id string) apiv1.Inventory {
	t.Helper()
	var listed apiv1.Inventory
	Poll(t, "inventory "+id, func() bool {
		var err error
		if listed, err = record.Inventory(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		switch listed.Status {
		case apiv1.InventoryStatusCompleted, apiv1.InventoryStatusFailed, apiv1.InventoryStatusCanceled, apiv1.InventoryStatusInterrupted:
			return true
		}
		return false
	})
	return listed
}

// Poll calls ended until it reports true, as a client polls work that a request
// started, for at most a minute. what names the work in the failure.
func Poll(t *testing.T, what string, ended func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !ended(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s has not ended", what)
		}
	}
}

// WaitEnded reads with serve the inventory id until its listing or its commit has
// ended, and returns it.
func WaitEnded(t *testing.T, serve func(method, target, body string) (int, map[string]any), id string) map[string]any {
	t.Helper()
	var inventory map[string]any
	Poll(t, "inventory "+id, func() bool {
		var status int
		if status, inventory = serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
			t.Fatalf("getInventory = %d %v", status, inventory)
		}
		switch inventory["status"] {
		case "pending", "running", "canceling":
			return false
		}
		return true
	})
	return inventory
}
