// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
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
	id := swathtest.StorageIDOf(t, bucket)
	if err := opened.ImportInUse(ctx, bucket.ID, swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}
	client := opened.Client
	described, err := client.GetStorageWithResponse(ctx, id.String())
	if err != nil {
		t.Fatal(err)
	}
	inUse, _ := swathtest.At(swathtest.Decoded(t, described.Body), "inventory_id").(string)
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
