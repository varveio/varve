// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

func TestInventoryPathPatterns(t *testing.T) {
	ctx := t.Context()
	backend := openTestBackend(t)
	client, err := apiclient.Local(responsecheck.Handler(t, service.NewAPIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("filesystem", func(t *testing.T) {
		slug := "work"
		created, err := backend.Service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir(), Slug: &slug})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.GetPathPatternsWithResponse(ctx, "work", nil)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.HTTPStatus() != http.StatusConflict || failure.Code() != apierr.CodeInventoryRequired || failure.Details()["reason"] != "no_inventory" || failure.Details()["storage_id"] != created.Resource.ID().String() {
			t.Fatalf("filesystem refusal = %v", err)
		}
		_, err = client.GetPathPatternsWithResponse(ctx, "work", &apiv1.GetPathPatternsParams{ReadLarge: new(true)})
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != "read_large" {
			t.Fatalf("read_large of a Filesystem = %v, want INVALID_REQUEST", err)
		}
	})

	t.Run("bucket", func(t *testing.T) {
		slug, region := "archive", "us-central1"
		added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderGCS, LocationType: new("region"), Name: "fixture-gcs", Slug: &slug, Region: &region})
		if err != nil {
			t.Fatal(err)
		}
		location, err := filepath.Abs("../service/testdata/gcs-objects")
		if err != nil {
			t.Fatal(err)
		}
		inventory, _, err := backend.Inventories.Import(ctx, added.ID(), storage.InventoryImportRequest{Location: location, Use: true})
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.GetPathPatternsWithResponse(ctx, slug, &apiv1.GetPathPatternsParams{Path: new("bulk/")})
		if err != nil {
			t.Fatalf("bucket report: %v", err)
		}
		report := response.JSON200
		if report == nil || report.InventoryID == nil || *report.InventoryID != extid.NewInventoryID(inventory.ID).String() || report.Subtree.FileCount == nil || *report.Subtree.FileCount != 1100 || report.Subtree.SizeBytes == nil || *report.Subtree.SizeBytes != 605550 || len(report.Rows) == 0 {
			t.Fatalf("bucket report = %s", response.Body)
		}

		t.Run("timestamp endpoints", func(t *testing.T) {
			// A second service over the same record reads the timestamp
			// inventory in place of the attached one.
			timestamped := backend
			timestamped.Service = teststorage.New(recordStore(t, backend), storage.Machine{}, storage.Readers{Usages: timestampInventory{}}, nil, nil)
			timestampClient, err := apiclient.Local(responsecheck.Handler(t, service.NewAPIHandler(timestamped)))
			if err != nil {
				t.Fatal(err)
			}

			response, err := timestampClient.GetPathPatternsWithResponse(ctx, slug, nil)
			if err != nil {
				t.Fatal(err)
			}
			if response.JSON200 == nil || len(response.JSON200.Rows) != 1 {
				t.Fatalf("timestamp report = %s", response.Body)
			}
			if len(response.JSON200.UncoveredBranches) != 1 {
				t.Fatalf("guidance missing from response: %s", response.Body)
			}
			branch := response.JSON200.UncoveredBranches[0]
			if branch.Name != "notes" || branch.Subtree.FileCount == nil || *branch.Subtree.FileCount != 1 || branch.Subtree.SizeBytes == nil || *branch.Subtree.SizeBytes != 1 || branch.Covered.SizeBytes == nil || *branch.Covered.SizeBytes != 0 || branch.UnexplainedBytes != 1 {
				t.Fatalf("guidance = %+v", branch)
			}

			row := response.JSON200.Rows[0]
			if row.Pattern != "ts/{1}.json" || row.Group != 1 || len(row.Fields) != 1 {
				t.Fatalf("timestamp row = %+v", row)
			}
			field := row.Fields[0]
			if field.Type != "iso_timestamp" || field.Min == nil || *field.Min != "2026-01-01T00:00:00Z" || field.Max == nil || *field.Max != "2026-01-03T00:00:00Z" {
				t.Fatalf("timestamp endpoints = %+v", field)
			}
		})
	})
}

type timestampInventory struct {
	storage.StorageUsageSource
}

func (timestampInventory) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	return pathshape.Compute(ctx, func(visit func(string, int64) error) error {
		for _, day := range []string{"01", "02", "03"} {
			if err := visit("ts/2026-01-"+day+"T00:00:00Z.json", 1); err != nil {
				return err
			}
		}
		return visit("notes/readme", 1)
	})
}
