// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// repeatedFolders is an inventory of two run folders that repeat 129 logs
// each, every log spelling its run's name, under an empty component, and
// two day=… folders that repeat 16 reports.
type repeatedFolders struct {
	storage.StorageUsageSource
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
	added, _, err := backend.Service.AddBucket(ctx, storage.NewBucket{Provider: storage.BucketProviderGCS, LocationType: new("region"), Name: "fixture-gcs", Slug: &slug, Region: &region})
	if err != nil {
		t.Fatal(err)
	}
	location, err := filepath.Abs("../service/testdata/gcs-objects")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := backend.Inventories.Import(ctx, added.ID(), storage.InventoryImportRequest{Location: location, Use: true}); err != nil {
		t.Fatal(err)
	}
	backend.Service = teststorage.New(recordStore(t, backend), storage.Machine{}, storage.Readers{Usages: repeatedFolders{}}, nil, nil)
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
