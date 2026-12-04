// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathrun"
)

// TestMachineReadsAgreeOnAFreshRecord reads the record's own machine by
// ID, by slug and in the list, and finds the same values in each: its
// name, description, tags, Filesystem count and times.
func TestMachineReadsAgreeOnAFreshRecord(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	createdAt := inventoryTestTime
	taggedAt := createdAt.Add(time.Hour)

	record, err := store.UpdateRecordMachine(ctx, testOwnMachine, storage.MachineUpdate{}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	owner := extid.NewMachineID(record.ID).Owner()
	if _, err := store.SetDescription(ctx, owner, "", "Test machine", createdAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchTags(ctx, owner, "", map[string]string{"owner": "team"}, taggedAt); err != nil {
		t.Fatal(err)
	}
	testFilesystem(t, store)

	description := "Test machine"
	want := storage.MachineRecord{
		ID:              testOwnMachine.ID,
		Name:            testOwnMachine.Name,
		Description:     &description,
		Tags:            map[string]string{"owner": "team"},
		FilesystemCount: 1,
		CreatedAt:       createdAt,
		UpdatedAt:       taggedAt,
	}

	byID, err := store.GetMachineByID(ctx, testOwnMachine.ID)
	if err != nil || !reflect.DeepEqual(byID, want) {
		t.Fatalf("GetMachineByID = (%+v, %v), want %+v", byID, err, want)
	}
	bySlug, err := store.GetMachineBySlug(ctx, testOwnMachine.Name)
	if err != nil || !reflect.DeepEqual(bySlug, want) {
		t.Fatalf("GetMachineBySlug = (%+v, %v), want %+v", bySlug, err, want)
	}
	listed, err := store.ListMachines(ctx)
	if err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0], want) {
		t.Fatalf("ListMachines = (%+v, %v), want [%+v]", listed, err, want)
	}
}

// TestInventoryReadsAgreeOnAFreshRecord settles one failed listing and
// reads it through each reader, by ID and in a list, finding its status,
// attempt, times and listing error.
func TestInventoryReadsAgreeOnAFreshRecord(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	bucket := testInventoryBucket(t, store, 1)
	id := insertTestInventory(t, store, bucket, 1)
	startedAt := inventoryTestTime.Add(time.Minute)
	finishedAt := inventoryTestTime.Add(time.Hour)

	if started, err := store.StartInventoryAttempt(ctx, id, 1, startedAt); err != nil || !started {
		t.Fatalf("start = (%t, %v)", started, err)
	}
	settleTestListing(t, store, storage.ListingSettlement{
		ID:           id,
		StorageID:    bucket,
		Attempt:      1,
		Status:       storage.InventoryFailed,
		FinishedAt:   finishedAt,
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}},
	})

	record, err := store.GetInventoryRecord(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != storage.InventoryFailed || record.Attempt == nil || *record.Attempt != 1 ||
		!record.CreatedAt.Equal(inventoryTestTime) || record.AttemptStartedAt == nil || !record.AttemptStartedAt.Equal(startedAt) ||
		record.FinishedAt == nil || !record.FinishedAt.Equal(finishedAt) ||
		record.ListingError == nil || record.ListingError.Code != "LISTING_FAILED" || record.ListingError.Details["reason"] != "network" {
		t.Fatalf("GetInventoryRecord = %+v", record)
	}
	records, total, err := store.ListInventoryRecords(ctx, storage.InventoryFilter{}, nil, 10)
	if err != nil || total != 1 || len(records) != 1 || !reflect.DeepEqual(records[0], record) {
		t.Fatalf("ListInventoryRecords = (%+v, %d, %v), want [%+v]", records, total, err, record)
	}

	owned, err := store.GetInventory(ctx, swathrun.Ref{StorageID: bucket, ID: id})
	if err != nil {
		t.Fatal(err)
	}
	if owned.Status != swathrun.Failed || owned.Attempt != 1 ||
		owned.RequestedAt == nil || !owned.RequestedAt.Equal(inventoryTestTime) ||
		owned.SettledAt == nil || !owned.SettledAt.Equal(finishedAt) {
		t.Fatalf("GetInventory = %+v", owned)
	}
	all, total, err := store.ListAllInventories(ctx, swathrun.AllListQuery{Statuses: []swathrun.Status{swathrun.Failed}, Limit: 10})
	if err != nil || total != 1 || len(all) != 1 || !reflect.DeepEqual(all[0], owned) {
		t.Fatalf("ListAllInventories = (%+v, %d, %v), want [%+v]", all, total, err, owned)
	}
}
