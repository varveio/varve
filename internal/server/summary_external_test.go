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
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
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
		added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "fixture-gcs", Slug: &slug, Pricing: storage.BucketPricing{Location: &region, LocationType: new("region")}})
		if err != nil {
			t.Fatal(err)
		}
		location, err := filepath.Abs("../swathtest/testdata/gcs-objects")
		if err != nil {
			t.Fatal(err)
		}
		imported, err := (&swathtest.Record{Client: client}).ImportListing(ctx, added.ID().String(), swathtest.Import{Location: location})
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.GetPathPatternsWithResponse(ctx, slug, &apiv1.GetPathPatternsParams{Path: new("bulk/")})
		if err != nil {
			t.Fatalf("bucket report: %v", err)
		}
		report := response.JSON200
		if report == nil || report.InventoryID == nil || *report.InventoryID != imported.Inventory.ID || report.Subtree.FileCount == nil || *report.Subtree.FileCount != 1100 || report.Subtree.SizeBytes == nil || *report.Subtree.SizeBytes != 605550 || len(report.Rows) == 0 {
			t.Fatalf("bucket report = %s", response.Body)
		}

		t.Run("timestamp endpoints", func(t *testing.T) {
			// A second service over the same record reads the timestamp
			// inventory in place of the attached one, beside a Service
			// given its cursor secret.
			timestamped := backend
			timestamped.Service = teststorage.New(recordStore(t, backend), storage.Machine{}, storage.Readers{}, nil, nil)
			timestamped.Explore = teststorage.NewExplore(recordStore(t, backend), explore.Readers{Usages: timestampInventory{}}, nil)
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
	explore.StorageUsageSource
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

// repeatedFolders is an inventory of two run folders that repeat 129 logs
// each, every log spelling its run's name, under an empty component, and
// two day=… folders that repeat 16 reports.
type repeatedFolders struct {
	explore.StorageUsageSource
}

func (repeatedFolders) BucketPatterns(ctx context.Context, _ storage.BucketRecord, _ extid.StorageID, _ storage.InventoryHandleRecord, _ string, _ int64) (pathshape.Summary, error) {
	word := func(n int) string {
		b := []byte{'a', 'a', 'a', 'a'}
		for i := len(b) - 1; i >= 0; i-- {
			b[i] = byte('a' + n%26)
			n /= 26
		}
		return string(b)
	}
	return pathshape.Compute(ctx, func(visit func(string, int64) error) error {
		for _, day := range []string{"day=2026-11-24", "day=2026-11-25"} {
			for i := range 16 {
				if err := visit("days/"+day+"/"+word(i)+"_report."+word(100+i), 10); err != nil {
					return err
				}
			}
		}
		for _, run := range []string{"run-alpha", "run-beta"} {
			for i := range 129 {
				if err := visit("runs/"+run+"/qc//"+run+"."+word(i)+".log", 10); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// A row of repeated folders reaches the HTTP answer with its last field of
// type relative_path, its literal tails counted to the cap, and a key=value
// member's field named by its key; the response check holds the answer to
// the contract.
func TestPathPatternsRepeatedFolders(t *testing.T) {
	ctx := t.Context()
	backend := openTestBackend(t)
	slug, region := "archive", "us-central1"
	added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderGCS, Name: "fixture-gcs", Slug: &slug, Pricing: storage.BucketPricing{Location: &region, LocationType: new("region")}})
	if err != nil {
		t.Fatal(err)
	}
	location, err := filepath.Abs("../swathtest/testdata/gcs-objects")
	if err != nil {
		t.Fatal(err)
	}
	importer, err := apiclient.Local(responsecheck.Handler(t, service.NewAPIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	if err := (&swathtest.Record{Client: importer}).ImportInUse(ctx, added.ID().String(), location); err != nil {
		t.Fatal(err)
	}
	// The Service is given the cursor secret of the Explore beside it.
	backend.Service = teststorage.New(recordStore(t, backend), storage.Machine{}, storage.Readers{}, nil, nil)
	backend.Explore = teststorage.NewExplore(recordStore(t, backend), explore.Readers{Usages: repeatedFolders{}}, nil)
	client, err := apiclient.Local(responsecheck.Handler(t, service.NewAPIHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}

	response, err := client.GetPathPatternsWithResponse(ctx, slug, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.JSON200 == nil {
		t.Fatalf("answer = %s", response.Body)
	}
	rows := map[string]apiv1.PathPatternRow{}
	for _, row := range response.JSON200.Rows {
		rows[row.Pattern] = row
	}

	runs, ok := rows["runs/{1}/qc/{2}"]
	if !ok || len(runs.Fields) != 2 || runs.Matched.FileCount == nil || *runs.Matched.FileCount != 258 {
		t.Fatalf("runs row in %s", response.Body)
	}
	if f := runs.Fields[1]; f.Type != apiv1.PathPatternFieldTypeRelativePath || f.Distinct != nil || f.DistinctMoreThan == nil || *f.DistinctMoreThan != 256 {
		t.Fatalf("runs relative path field = %+v", f)
	}

	days, ok := rows["days/day={1}/{2}"]
	if !ok || len(days.Fields) != 2 {
		t.Fatalf("days row in %s", response.Body)
	}
	if f := days.Fields[0]; f.Name == nil || *f.Name != "day" || f.Type != apiv1.PathPatternFieldTypeDateIso {
		t.Fatalf("days key field = %+v", f)
	}
	if f := days.Fields[1]; f.Type != apiv1.PathPatternFieldTypeRelativePath || f.Distinct == nil || *f.Distinct != 16 || len(f.TopValues) == 0 {
		t.Fatalf("days relative path field = %+v", f)
	}
}
