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
	created, err := writer.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug": "results", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-results"}}`))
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
