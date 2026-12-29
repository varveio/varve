// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

func TestReportImportEndToEndThroughBackend(t *testing.T) {
	ctx := context.Background()
	home := Home(t.TempDir())
	backend, closeBackend, err := OpenBackend(ctx, home, "0.5.0-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeBackend() }()

	handler := server.NewHandler(backend)

	// 1. GET /api/v1/report-formats answers all 6 Swath formats.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/report-formats", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/report-formats = %d %s", rec.Code, rec.Body)
	}
	var formats apiv1.ReportFormatPage
	if err := json.Unmarshal(rec.Body.Bytes(), &formats); err != nil {
		t.Fatal(err)
	}
	if len(formats.Items) != 6 {
		t.Fatalf("report formats count = %d, want 6", len(formats.Items))
	}

	// 2. Add S3 bucket and run 1-step `varve inventory import archive <manifest> --format s3-inventory`.
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(handler)
		return client, func() error { return nil }, err
	}
	var addOut, addErr bytes.Buffer
	addCmd := cli.New(connect, connect, &addOut, &addErr, cli.BuildInfo{Version: "0.5.0-test"}, cli.Runners{})
	addCmd.SetArgs([]string{"storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1"})
	if err := addCmd.Execute(); err != nil {
		t.Fatalf("storage add failed: %v (stderr=%s)", err, addErr.String())
	}

	reportDir := t.TempDir()
	csvRel := "data/part1.csv.gz"
	if err := os.MkdirAll(filepath.Join(reportDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte("\"example-archive\",\"a/one.txt\",\"100\",\"2026-11-19T10:00:00.000Z\"\n\"example-archive\",\"b/two.txt\",\"250\",\"2026-11-19T11:00:00.000Z\"\n"))
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reportDir, csvRel), gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(reportDir, "manifest.json")
	sizeJSON, _ := json.Marshal(len(gzBuf.Bytes()))
	manifest := `{
		"sourceBucket": "example-archive",
		"destinationBucket": "arn:aws:s3:::inv-dest",
		"version": "2016-11-30",
		"creationTimestamp": "1795089600000",
		"fileFormat": "CSV",
		"fileSchema": "Bucket, Key, Size, LastModifiedDate",
		"files": [{"key": "` + csvRel + `", "size": ` + string(sizeJSON) + `}]
	}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	var impOut, impErr bytes.Buffer
	impCmd := cli.New(connect, connect, &impOut, &impErr, cli.BuildInfo{Version: "0.5.0-test"}, cli.Runners{})
	impCmd.SetArgs([]string{"inventory", "import", "archive", manifestPath, "--format", "s3-inventory", "-o", "json"})
	if err := impCmd.Execute(); err != nil {
		t.Fatalf("inventory import --format s3-inventory failed: %v (stderr=%s)", err, impErr.String())
	}

	var result apiv1.CreateInventoryResult
	if err := json.Unmarshal(impOut.Bytes(), &result); err != nil {
		t.Fatalf("unmarshal output %s: %v", impOut.String(), err)
	}
	inv := result.Inventory
	if !result.Created || inv.Status != apiv1.InventoryStatusCompleted || !inv.InUse {
		t.Fatalf("unexpected inventory = %+v", inv)
	}
	if inv.ImportedFrom != nil {
		t.Errorf("temp dir leaked into imported_from: %q", *inv.ImportedFrom)
	}
	if inv.Refreshable {
		t.Errorf("report inventory Refreshable = true, want false")
	}
	if inv.StorageMatch == nil || *inv.StorageMatch != apiv1.StorageMatchNameOnly {
		t.Errorf("StorageMatch = %v, want name_only", inv.StorageMatch)
	}
	if inv.Result == nil || inv.Result.Report == nil || inv.Result.Report.Format != "s3-inventory" {
		t.Fatalf("expected result.report format s3-inventory, got %+v", inv.Result)
	}
	if inv.Result.FileCount != 2 || inv.Result.SizeBytes == nil || *inv.Result.SizeBytes != 350 {
		t.Fatalf("unexpected figures: count=%d size=%v", inv.Result.FileCount, inv.Result.SizeBytes)
	}

	// 3. Server-side POST /api/v1/storage/archive/inventories with remote report outside --allow-import-from is refused.
	backend.Service.SetPlacement(storage.Placement{ClientsRead: true, ImportFrom: "s3://allowed-bucket"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/storage/archive/inventories", bytes.NewBufferString(`{"report":{"format":"s3-inventory","location":"s3://denied-bucket/manifest.json"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("disallowed location = %d %s, want 400", rec2.Code, rec2.Body)
	}
}
