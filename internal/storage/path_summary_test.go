// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/pathsummary"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// recordedInventoryInUse is a record in which every storage has in use an
// inventory whose record can be read.
type recordedInventoryInUse struct {
	*storesqlite.Store
}

func (recordedInventoryInUse) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	id := extid.Payload{1}

	return storage.InventoryHandleRecord{InventoryID: &id}, true, nil
}

func (recordedInventoryInUse) GetInventoryRecord(_ context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	return storage.InventoryRecord{ID: id}, nil
}

// failingLayouts is a usage report source whose Bucket layouts fail with err.
type failingLayouts struct {
	overflowingUsage
	err error
}

func (source failingLayouts) BucketLayouts(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string, int64) (pathsummary.Summary, error) {
	return pathsummary.Summary{}, source.err
}

// TestPathLayoutsKeepsTheIdentityOfASourceFailure: only a listing that
// cannot be read is INVENTORY_NOT_USABLE; another failure of the layout
// source reaches the caller as it was.
func TestPathLayoutsKeepsTheIdentityOfASourceFailure(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := storage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	failure := apierr.New(apierr.CodeNotImplemented, "the inventory does not record the lengths needed for this usage report", nil)
	service := storage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingLayouts{err: failure}}, nil, nil)

	_, _, err := service.PathLayouts(ctx, bucket, "")
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeNotImplemented || reported.HTTPStatus() != http.StatusNotImplemented {
		t.Fatalf("PathLayouts() error = %v, want NOT_IMPLEMENTED", err)
	}
}

// TestPathLayoutsAnswersARefusedListingAsUnreadable: a listing the layout
// source refuses, such as one whose manifest changed since it was attached,
// is INVENTORY_NOT_USABLE with the reason unreadable, as getFilePatterns
// requires.
func TestPathLayoutsAnswersARefusedListingAsUnreadable(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	adder := storage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	bucket := addTestBucket(t, adder, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1")})

	refusal := apierr.New(apierr.CodeInvalidRequest, "attached Swath inventory is refused: not the attached dataset; re-attach a Swath dataset", nil)
	service := storage.New(recordedInventoryInUse{store}, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{Usages: failingLayouts{err: refusal}}, nil, nil)

	_, _, err := service.PathLayouts(ctx, bucket, "")
	var reported *apierr.Error
	if !errors.As(err, &reported) || reported.Code() != apierr.CodeInventoryNotUsable || reported.HTTPStatus() != http.StatusConflict {
		t.Fatalf("PathLayouts() error = %v, want INVENTORY_NOT_USABLE", err)
	}
	if reason := reported.Details()["reason"]; reason != "unreadable" {
		t.Fatalf("PathLayouts() reason = %v, want unreadable", reason)
	}
}
