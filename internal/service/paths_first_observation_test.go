// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// TestFirstObservationFromTheInventoryInUse registers paths of a Bucket
// with an inventory in use and live listing off, by createPath and by
// updatePath, through the backend the command line composes. A path the
// inventory lists gets its first observation from it, naming the
// inventory the storage has in use; a path it does not list gets none and
// is skipped, since the Bucket may not be read live.
func TestFirstObservationFromTheInventoryInUse(t *testing.T) {
	ctx := context.Background()
	opened := openV1Record(t)
	bucket := opened.gcsTestBucket(t, false)
	id := storageIDOf(t, bucket)
	if err := opened.importInUse(ctx, bucket.ID, copySwathTestDataset(t, swathFixture(t, gcsFixture))); err != nil {
		t.Fatal(err)
	}
	client := opened.client
	described, err := client.GetStorageWithResponse(ctx, id.String())
	if err != nil {
		t.Fatal(err)
	}
	inUse, _ := at(decoded(t, described.Body), "inventory_id").(string)
	if inUse == "" {
		t.Fatalf("storage = %s, want an inventory in use", described.Body)
	}

	created, err := client.RegisterPathWithResponse(ctx, id.String(), apiv1.CreatePathRequest{Path: "a/"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	patched, err := client.UpdatePathWithBodyWithResponse(ctx, id.String(), &apiv1.UpdatePathParams{Path: "a/c/"}, "application/merge-patch+json", strings.NewReader(`{"tags": {"stage": "raw"}}`))
	if err != nil || patched.JSON200 == nil || !patched.JSON200.Created {
		t.Fatalf("updatePath = %v %s", err, patched.Body)
	}
	for _, result := range []*apiv1.PathWriteResult{created.JSON201, patched.JSON200} {
		refresh, observation := result.Refresh, result.Registration.Observation
		if refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceInventory {
			t.Fatalf("%s refresh = %+v", result.Registration.Path, refresh)
		}
		if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || *observation.InventoryID != inUse {
			t.Fatalf("%s observation = %+v, want one from %s", result.Registration.Path, observation, inUse)
		}
	}

	missing, err := client.RegisterPathWithResponse(ctx, id.String(), apiv1.CreatePathRequest{Path: "not-listed/"})
	if err != nil || missing.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, missing.Body)
	}
	if refresh := missing.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || refresh.Error != nil || missing.JSON201.Registration.Observation != nil {
		t.Fatalf("not-listed/ = %s", missing.Body)
	}
}

// TestFirstObservationOfADeniedBucket registers a path of a Bucket whose
// provider denies the live listing, through the composed backend: its
// first observation failed with STORAGE_UNREACHABLE naming the Bucket and
// access_denied, as refreshPath of the path answers.
func TestFirstObservationOfADeniedBucket(t *testing.T) {
	ctx := context.Background()
	opened := openV1Record(t)
	home := opened.home
	id := storageIDOf(t, opened.swathTestBucket(t, "denied-bucket"))
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := compose(store, home, "test", newCursorSecret(), nil)
	record.resolver.openLive = func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return &walkLister{walkErr: fmt.Errorf("secret provider message: %w", listing.ErrAuth)}, nil
	}
	client, err := apiclient.Local(NewAPIHandler(record.backend()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"storage_id": id.String(), "reason": "access_denied"}

	created, err := client.RegisterPathWithResponse(ctx, id.String(), apiv1.CreatePathRequest{Path: "runs/"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	refresh := created.JSON201.Refresh
	if refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != apiv1.ErrorCodeSTORAGEUNREACHABLE || fmt.Sprint(refresh.Error.Details) != fmt.Sprint(want) {
		t.Fatalf("createPath refresh = %+v", refresh.Error)
	}
	if strings.Contains(string(created.Body), "secret") {
		t.Fatalf("createPath = %s, with the provider's message", created.Body)
	}

	_, err = client.RefreshPathWithBodyWithResponse(ctx, id.String(), &apiv1.RefreshPathParams{Path: "runs/"}, "application/json", strings.NewReader(`{}`))
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageUnreachable || fmt.Sprint(failure.Details()) != fmt.Sprint(want) {
		t.Fatalf("refreshPath = %v", err)
	}
}
