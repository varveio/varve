// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestListReportFormatsAnswersTheCommittedList checks GET /api/v1/report-formats
// against api/v1/report-formats.json (read-write and read-only) and verifies
// runtime ToolAvailable flips server_available for required tools (s3-metadata).
func TestListReportFormatsAnswersTheCommittedList(t *testing.T) {
	committed, err := os.ReadFile(filepath.Join("..", "..", "api", "v1", "report-formats.json"))
	if err != nil {
		t.Fatal(err)
	}
	backend := newTestRecord(t).backend
	backend.ToolAvailable = nil
	for _, readOnly := range []bool{false, true} {
		backend.ReadOnly = readOnly
		status, answer := serveJSON(t, NewHandler(backend), http.MethodGet, "/api/v1/report-formats", "")
		if status != http.StatusOK {
			t.Fatalf("read-only %t: %d %v", readOnly, status, answer)
		}
		wantJSON(t, answer, string(committed))
	}

	// With duckdb available on the server, s3-metadata becomes server_available.
	backend.ReadOnly = false
	backend.ToolAvailable = func(name string) bool { return name == "duckdb" }
	status, answer := serveJSON(t, NewHandler(backend), http.MethodGet, "/api/v1/report-formats", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d %v", status, answer)
	}
	raw, _ := json.Marshal(answer)
	var page apiv1.ReportFormatList
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range page.Items {
		if item.Name == "s3-metadata" {
			found = true
			if !item.ServerSupported || !item.ServerAvailable {
				t.Errorf("s3-metadata with duckdb = (supported=%t, available=%t), want both true", item.ServerSupported, item.ServerAvailable)
			}
		}
		if item.Name == "hdfs-fsimage" && (item.ServerSupported || item.ServerAvailable) {
			t.Errorf("hdfs-fsimage = (supported=%t, available=%t), want both false", item.ServerSupported, item.ServerAvailable)
		}
	}
	if !found {
		t.Fatal("s3-metadata not found in report formats response")
	}
}

func TestManagedReportWireShape(t *testing.T) {
	home := t.TempDir()
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	invID := extid.Payload{2}
	attempt := int64(1)
	reportedAt := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	files := int64(12)
	bytes := int64(1024)

	completed := storage.InventoryRecord{
		ID:           invID,
		StorageID:    bucketID,
		Ownership:    storage.InventoryManaged,
		Origin:       storage.OriginServer,
		Status:       storage.InventoryCompleted,
		StorageMatch: storage.InventoryMatchedByName,
		ReportFormat: "s3-inventory",
		CreatedAt:    reportedAt,
		Attempt:      &attempt,
		FinishedAt:   &reportedAt,
		Result: &storage.InventoryResult{
			Coverage:          storage.InventoryCoverageFull,
			FileCount:         &files,
			SizeBytes:         &bytes,
			ListingStartedAt:  &reportedAt,
			ListingFinishedAt: reportedAt,
			ReportFormat:      "s3-inventory",
			ManifestSHA256:    strings.Repeat("a", 64),
		},
	}
	shown, err := inventoryWire(completed, home, true)
	if err != nil {
		t.Fatalf("inventoryWire completed managed report: %v", err)
	}
	if shown.Refreshable {
		t.Errorf("managed report Refreshable = true, want false")
	}
	if shown.StorageMatch == nil || *shown.StorageMatch != apiv1.StorageMatchNameOnly {
		t.Errorf("StorageMatch = %v, want name_only", shown.StorageMatch)
	}
	if shown.Result == nil || shown.Result.Report == nil || shown.Result.Report.Format != "s3-inventory" {
		t.Fatalf("Result.Report = %+v", shown.Result)
	}
	if shown.Result.ListingStartedAt != nil || shown.Result.ListingFinishedAt != nil {
		t.Errorf("report result should leave listing_started_at/listing_finished_at nil")
	}
	if wantCurrent := reportedAt.Add(-48 * time.Hour); !shown.Result.CurrentThrough.Time.Equal(wantCurrent) {
		t.Errorf("CurrentThrough = %v, want %v", shown.Result.CurrentThrough.Time, wantCurrent)
	}

	// Interrupted managed report is never resumable even if its folder exists.
	folder := storage.InventoryFolder(home, bucketID, invID)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	interrupted := storage.InventoryRecord{
		ID:                 invID,
		StorageID:          bucketID,
		Ownership:          storage.InventoryManaged,
		Origin:             storage.OriginServer,
		Status:             storage.InventoryInterrupted,
		InterruptionReason: storage.InterruptionStopped,
		ResumeReason:       storage.InventoryResumeAnew,
		ReportFormat:       "s3-inventory",
		CreatedAt:          reportedAt,
		Attempt:            &attempt,
		FinishedAt:         &reportedAt,
	}
	shownInt, err := inventoryWire(interrupted, home, true)
	if err != nil {
		t.Fatalf("inventoryWire interrupted managed report: %v", err)
	}
	if shownInt.Resumable || shownInt.ResumeReason != nil {
		t.Errorf("interrupted managed report = (Resumable=%t, ResumeReason=%v), want false and nil", shownInt.Resumable, shownInt.ResumeReason)
	}
}

func TestCreateInventoryRequestStrictReportValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"valid report with options", `{"report":{"format":"s3-inventory","location":"s3://inv/m.json","options":{"s3_region":"us-east-1","anonymous":true}}}`, false},
		{"anonymous and report mutually exclusive", `{"anonymous":true,"report":{"format":"s3-inventory","location":"s3://inv/m.json"}}`, true},
		{"missing report location", `{"report":{"format":"s3-inventory"}}`, true},
		{"missing report format", `{"report":{"location":"s3://inv/m.json"}}`, true},
		{"unknown report member", `{"report":{"format":"s3-inventory","location":"s3://inv/m.json","extra":1}}`, true},
		{"non-string/bool report option", `{"report":{"format":"s3-inventory","location":"s3://inv/m.json","options":{"s3_region":123}}}`, true},
		{"null report option", `{"report":{"format":"s3-inventory","location":"s3://inv/m.json","options":{"s3_region":null}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req apiv1.CreateInventoryRequest
			err := json.Unmarshal([]byte(tc.body), &req)
			if (err != nil) != tc.wantErr {
				t.Errorf("Unmarshal(%s) err = %v, wantErr = %t", tc.body, err, tc.wantErr)
			}
		})
	}
}
