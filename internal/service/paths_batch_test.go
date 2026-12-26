// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
)

// TestABatchObservesFromTheInventoryInUse registers two paths of a Bucket
// by a batch through the backend the command line composes, with an
// inventory in use and live listing off: the path the inventory lists gets
// its first observation from it, and the one it does not list gets none.
func TestABatchObservesFromTheInventoryInUse(t *testing.T) {
	ctx := context.Background()
	record := openV1Record(t)
	id := record.gcsTestBucket(t, false).ID
	if err := record.ImportInUse(ctx, id, swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	response, err := record.Client.ApplyPathBatchWithBodyWithResponse(ctx, id, "application/json", strings.NewReader(`{"items":[{"path":"a/"},{"path":"not-listed/"}]}`))
	if err != nil || response.JSON200 == nil {
		t.Fatalf("applyPathBatch = %v %s", err, response.Body)
	}
	listed, missing := response.JSON200.Items[0], response.JSON200.Items[1]
	if listed.Status != apiv1.PathBatchItemResultStatusCreated || missing.Status != apiv1.PathBatchItemResultStatusCreated {
		t.Fatalf("statuses = %s", response.Body)
	}

	refresh, observation := listed.Result.Refresh, listed.Result.Registration.Observation
	if refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceInventory {
		t.Fatalf("a/ refresh = %s", response.Body)
	}
	if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || observation.Subtree == nil {
		t.Fatalf("a/ observation = %s", response.Body)
	}
	if missing.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || missing.Result.Registration.Observation != nil {
		t.Fatalf("not-listed/ = %s", response.Body)
	}
}

// TestADryRunReadsARecordOpenedReadOnly previews a batch through the
// backend the command line opens for a dry run, which opens the record
// read-only: the preview answers what the write would do and the record
// is unchanged. A home with no record is answered and left without one.
func TestADryRunReadsARecordOpenedReadOnly(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	writer := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(ctx, home, "test")
	})
	created, err := writer.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug": "results", "uri": "gs://example-results"}`))
	if err != nil || created.StatusCode() != http.StatusCreated {
		t.Fatalf("createStorage = %v %s", err, created.Body)
	}
	if _, err := writer.RegisterPathWithResponse(ctx, "results", apiv1.CreatePathRequest{Path: "runs/"}); err != nil {
		t.Fatal(err)
	}
	before, err := writer.ListPathsWithResponse(ctx, "results", nil)
	if err != nil {
		t.Fatal(err)
	}

	reader := openWired(t, func() (server.Backend, func() error, error) {
		return OpenReadBackend(ctx, home, "test")
	})
	body := `{"dry_run":true,"items":[{"path":"runs/","tags":{"stage":"raw"}},{"path":"runs/","description":"twice"}]}`
	_, err = reader.ApplyPathBatchWithBodyWithResponse(ctx, "results", "application/json", strings.NewReader(body))
	wantCode(t, err, apierr.CodeInvalidRequest)

	body = `{"dry_run":true,"atomic":true,"items":[{"path":"runs/","tags":{"stage":"raw"}},{"path":"new/"}]}`
	previewed, err := reader.ApplyPathBatchWithBodyWithResponse(ctx, "results", "application/json", strings.NewReader(body))
	if err != nil || previewed.JSON200 == nil {
		t.Fatalf("dry run = %v %s", err, previewed.Body)
	}
	items := previewed.JSON200.Items
	if items[0].Status != apiv1.PathBatchItemResultStatusUpdated || items[1].Status != apiv1.PathBatchItemResultStatusCreated || items[0].Result != nil || items[1].Result != nil {
		t.Fatalf("dry run = %s", previewed.Body)
	}
	after, err := writer.ListPathsWithResponse(ctx, "results", nil)
	if err != nil || string(after.Body) != string(before.Body) {
		t.Fatalf("the dry run changed the record:\nbefore %s\nafter  %s", before.Body, after.Body)
	}

	empty := Home(filepath.Join(t.TempDir(), "empty"))
	nothing := openWired(t, func() (server.Backend, func() error, error) {
		return OpenReadBackend(ctx, empty, "test")
	})
	_, err = nothing.ApplyPathBatchWithBodyWithResponse(ctx, "results", "application/json", strings.NewReader(body))
	wantCode(t, err, apierr.CodeStorageNotFound)
	if _, err := os.Stat(string(empty)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the dry run created the home: %v", err)
	}
}

func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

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

// TestListPathsThroughTheComposedBackend lists a Bucket's registered paths
// through the backend the command line composes, and a read of a home with
// no record creates nothing in it.
func TestListPathsThroughTheComposedBackend(t *testing.T) {
	home := Home(filepath.Join(t.TempDir(), "home"))
	client := openWired(t, func() (server.Backend, func() error, error) {
		return OpenBackend(t.Context(), home, "test")
	})
	ctx := t.Context()

	created, err := client.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug": "results", "uri": "gs://example-results"}`))
	if err != nil || created.StatusCode() != http.StatusCreated {
		t.Fatalf("createStorage = %v %s", err, created.Body)
	}
	for _, key := range []string{"runs/", "runs/42", "run"} {
		registered, err := client.RegisterPathWithResponse(ctx, "results", apiv1.CreatePathRequest{Path: key})
		if err != nil || registered.StatusCode() != http.StatusCreated {
			t.Fatalf("createPath %q = %v %s", key, err, registered.Body)
		}
	}

	ancestor, nearest := "runs", true
	page, err := client.ListPathsWithResponse(ctx, "results", &apiv1.ListPathsParams{UnderPath: &ancestor, NearestDescendants: &nearest})
	if err != nil || page.JSON200 == nil {
		t.Fatalf("listPaths = %v %s", err, page.Body)
	}
	if len(page.JSON200.Items) != 1 || page.JSON200.Items[0].Path != "runs/" || page.JSON200.Total != 1 || page.JSON200.NextCursor != nil {
		t.Fatalf("listPaths = %s", page.Body)
	}

	empty := Home(filepath.Join(t.TempDir(), "empty"))
	reader := openWired(t, func() (server.Backend, func() error, error) {
		return OpenReadBackend(t.Context(), empty, "test")
	})
	_, err = reader.ListPathsWithResponse(ctx, "results", nil)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotFound || failure.HTTPStatus() != http.StatusNotFound {
		t.Fatalf("listPaths of an empty home = %v", err)
	}
	if _, err := os.Stat(string(empty)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the read created the home: %v", err)
	}
}
