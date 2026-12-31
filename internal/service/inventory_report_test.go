// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/report"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/compose"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingrun"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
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
	var formats apiv1.ReportFormatList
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

// listingParquet is a Parquet listing of five files, 1,500 bytes in all, as the
// report format listing reads it.
const listingParquet = "" +
	"UEFSMRUAFZgBFVosFQoVABUGFQYAAExMAgAAAAoBCgAAAGRpci9mMS50eHQVDgAyMg4AADMyDgAA" +
	"NDIOABA1LnR4dBUAFVwVTiwVChUAFQYVBgAALhwCAAAACgFkAAkBAMgJBwgALAEJCTyQAQAAAAAA" +
	"APQBAAAAAAAAFQQVEBUUTBUCFQAAAAgcAGDe7KlgBgAVABUSFRYsFQoVBBUGFQYAAAkgAgAAAAoB" +
	"AQoAFUAcHAAAHBwAABwcAAAAABAAAAAAAEAAIAAABAAAAAAAEAAAIAAAAAAgAAAAAAgVAhlMNQAY" +
	"DWR1Y2tkYl9zY2hlbWEVBgAVDCUCGANrZXklAAAVBCUCGARzaXplJSQAFQQlAhgNbGFzdF9tb2Rp" +
	"ZmllZCUUTIwSHCwAAAAAABYKGRwZPCYAHBUMGRUAGRgDa2V5FQIWCha8ARZ+Jgg8GApkaXIvZjUu" +
	"dHh0GApkaXIvZjEudHh0FgAoCmRpci9mNS50eHQYCmRpci9mMS50eHQREQAAACYAHBUEGRUAGRgE" +
	"c2l6ZRUCFgoWfhZwJoYBPBgI9AEAAAAAAAAYCGQAAAAAAAAAFgAoCPQBAAAAAAAAGAhkAAAAAAAA" +
	"ABERAAAAJgAcFQQZFQQZGA1sYXN0X21vZGlmaWVkFQIWChZeFmYmpAIm9gEcGAgAYN7sqWAGABgI" +
	"AGDe7KlgBgAWABYCGAgAYN7sqWAGABgIAGDe7KlgBgAREQAm3AIVXgAAFpgDFgomCBbUAgAoKER1" +
	"Y2tEQiB2ZXJzaW9uIHYxLjUuMiAoYnVpbGQgOGE1ODUxOTcxZikZPBwAABwAABwAAACPAQAAUEFS" +
	"MQ=="

// TestReportImportKeepsAPartialListing imports a listing whose author says that
// it lacks entries (the option partial). The conversion ends with an error beside
// a final dataset. The inventory is recorded with truncated coverage, is not put
// in use, and says why at both places that refuse the use.
func TestReportImportKeepsAPartialListing(t *testing.T) {
	backend, closeBackend, err := OpenBackend(t.Context(), Home(t.TempDir()), "0.5.0-test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeBackend() }()
	handler := server.NewHandler(backend)
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(handler)
		return client, func() error { return nil }, err
	}
	varve := func(args ...string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		exit := cli.Run(t.Context(), cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{Version: "0.5.0-test"}, cli.Runners{}), args)
		return stdout.String(), stderr.String(), exit
	}
	if _, stderr, exit := varve("storage", "add", "--import-only", "https://data.example/", "--slug", "opendata"); exit != 0 {
		t.Fatalf("storage add = %d %s", exit, stderr)
	}
	data, err := base64.StdEncoding.DecodeString(listingParquet)
	if err != nil {
		t.Fatal(err)
	}
	location := filepath.Join(t.TempDir(), "listing.parquet")
	if err := os.WriteFile(location, data, 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, exit := varve("inventory", "import", "opendata", location, "--format", "listing", "--option", "partial=true", "--option", "listed_at=2026-12-01", "-o", "json")
	var imported apiv1.CreateInventoryResult
	if err := json.Unmarshal([]byte(stdout), &imported); err != nil {
		t.Fatalf("inventory import = %d %s %s: %v", exit, stdout, stderr, err)
	}
	item := imported.Inventory
	if exit != 1 || item.Status != apiv1.InventoryStatusCompleted || item.InUse || item.Result == nil ||
		item.Result.Coverage != "truncated" || item.Result.FileCount != 5 || item.UseError == nil {
		t.Fatalf("inventory import = %d %s, want exit 1 with 5 files recorded, truncated and not in use", exit, stdout)
	}
	if got := item.UseError; got.Message != "the listing ended before it covered the storage" || got.Details["reason"] != "unreadable" || got.Details["cause"] != "incomplete" {
		t.Errorf("use_error = %+v, want unreadable with the cause incomplete", got)
	}

	_, stderr, exit = varve("inventory", "use", item.ID)
	if want := "error: " + item.ID + " cannot be put in use: its listing ended before it covered the storage\n"; exit != 1 || stderr != want {
		t.Errorf("inventory use = %d %q, want 1 %q", exit, stderr, want)
	}

	// A refresh that names it says the same.
	if _, stderr, exit := varve("register", "opendata:dir", "--no-refresh"); exit != 0 {
		t.Fatalf("register = %d %s", exit, stderr)
	}
	_, stderr, exit = varve("refresh", "opendata:dir", "--inventory", item.ID)
	if want := "error: " + item.ID + " cannot be read here: its listing ended before it covered the storage\n" +
		"  to see the listings of opendata: varve inventory list opendata\n"; exit != 1 || stderr != want {
		t.Errorf("refresh --inventory = %d %q, want 1 %q", exit, stderr, want)
	}
	_, stderr, _ = varve("refresh", "opendata:dir", "--inventory", item.ID, "-o", "json")
	var refused struct {
		Error struct{ Details map[string]any }
	}
	if err := json.Unmarshal([]byte(stderr), &refused); err != nil || refused.Error.Details["reason"] != "unreadable" || refused.Error.Details["cause"] != "incomplete" {
		t.Errorf("refresh --inventory -o json = %s (%v), want unreadable with the cause incomplete", stderr, err)
	}

	// With a newer listing in use, an older one is refused for what it is, not
	// passed over as older: it can never be put in use.
	if _, stderr, exit := varve("inventory", "import", "opendata", location, "--format", "listing", "--option", "listed_at=2026-12-02"); exit != 0 {
		t.Fatalf("import of a complete listing = %d %s", exit, stderr)
	}
	stdout, stderr, exit = varve("inventory", "import", "opendata", location, "--format", "listing", "--option", "partial=true", "--option", "listed_at=2026-01-01")
	older, _, _ := strings.Cut(stdout, " ")
	if want := "error: " + older + " was not put in use: the listing ended before it covered the storage\n"; exit != 1 || stderr != want {
		t.Errorf("import of an older partial listing = %d %q, want 1 %q", exit, stderr, want)
	}
	// A complete one that is older is only noted, and can be put in use.
	stdout, stderr, exit = varve("inventory", "import", "opendata", location, "--format", "listing", "--option", "listed_at=2026-01-02")
	older, _, _ = strings.Cut(stdout, " ")
	if want := "note: " + older + " was not put in use: opendata has a newer listing in use\n  to browse it: varve inventory use " + older + "\n"; exit != 0 || stderr != want {
		t.Errorf("import of an older listing = %d %q, want 0 %q", exit, stderr, want)
	}
}

// writeS3InventoryFixture creates a valid local S3 Inventory CSV + manifest.json
// for bucketName dated at creationTime.
func writeS3InventoryFixture(t *testing.T, bucketName string, creationTime time.Time) string {
	t.Helper()
	reportDir := t.TempDir()
	csvRel := "data/part1.csv.gz"
	if err := os.MkdirAll(filepath.Join(reportDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte(`"` + bucketName + `","a/one.txt","100","2026-01-10T10:00:00.000Z"` + "\n" +
		`"` + bucketName + `","b/two.txt","250","2026-01-10T11:00:00.000Z"` + "\n"))
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reportDir, csvRel), gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(reportDir, "manifest.json")
	sizeJSON, _ := json.Marshal(len(gzBuf.Bytes()))
	tsMillis := strconv.FormatInt(creationTime.UTC().UnixMilli(), 10)
	manifest := `{
		"sourceBucket": "` + bucketName + `",
		"destinationBucket": "arn:aws:s3:::inv-dest",
		"version": "2016-11-30",
		"creationTimestamp": "` + tsMillis + `",
		"fileFormat": "CSV",
		"fileSchema": "Bucket, Key, Size, LastModifiedDate",
		"files": [{"key": "` + csvRel + `", "size": ` + string(sizeJSON) + `}]
	}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return manifestPath
}

type managedReportRunner struct {
	listingrun.Runner
	listingHome string
	onRun       func(ctx context.Context, location string, target storage.ListingTarget, attempt int64) error
}

func (r managedReportRunner) Hold(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	proc, err := r.Runner.Hold(storageID, id)
	if err != nil {
		return nil, err
	}
	return &managedReportProcess{
		ListingProcess: proc,
		location:       storage.InventoryFolder(r.listingHome, storageID, id),
		onRun:          r.onRun,
	}, nil
}

func (r managedReportRunner) Reopen(storageID extid.StorageID, id extid.Payload) (storage.ListingProcess, error) {
	proc, err := r.Runner.Reopen(storageID, id)
	if err != nil {
		return nil, err
	}
	return &managedReportProcess{
		ListingProcess: proc,
		location:       storage.InventoryFolder(r.listingHome, storageID, id),
		onRun:          r.onRun,
	}, nil
}

type managedReportProcess struct {
	storage.ListingProcess
	location string
	onRun    func(ctx context.Context, location string, target storage.ListingTarget, attempt int64) error

	mu          sync.Mutex
	lastAttempt int64
	lastOutcome *storage.ListingOutcome
}

func (p *managedReportProcess) Run(ctx context.Context, target storage.ListingTarget, attempt int64) error {
	err := p.onRun(ctx, p.location, target, attempt)
	p.mu.Lock()
	p.lastAttempt = attempt
	if err == nil {
		p.lastOutcome = &storage.ListingOutcome{}
	} else {
		p.lastOutcome = nil
	}
	p.mu.Unlock()
	return err
}

func (p *managedReportProcess) Outcome(attempt int64) *storage.ListingOutcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastAttempt == attempt {
		return p.lastOutcome
	}
	return p.ListingProcess.Outcome(attempt)
}

func managedReportPath(location string, attempt int64) string {
	dir := filepath.Dir(location)
	base := filepath.Base(location)
	return filepath.Join(dir, base+"."+strconv.FormatInt(attempt, 10)+".report.json")
}

func openManagedReportHarness(
	t *testing.T,
	now func() time.Time,
	placement storage.Placement,
	onRun func(ctx context.Context, location string, target storage.ListingTarget, attempt int64) error,
) (http.Handler, *storage.Service, *sqlite.Store) {
	t.Helper()
	ctx := t.Context()
	home := Home(t.TempDir())
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	root := listingRoot(home)
	store.SetListingHome(string(root))
	built, err := compose.Build(compose.Config{
		Store:          store,
		Machine:        testMachine(),
		Locations:      storage.NoLocationLookup,
		Placement:      &placement,
		RecordHome:     string(home),
		ListingHome:    string(root),
		InventoriesDir: inventoriesDirectoryName,
		Version:        "0.5.0-test",
		CursorSecret:   newCursorSecret(),
		Now:            now,
		Runner: &listingrun.Options{
			StopAllowance: 2 * time.Second,
		},
		WrapRunner: func(r listingrun.Runner) storage.ListingRunner {
			return managedReportRunner{Runner: r, listingHome: string(root), onRun: onRun}
		},
		DropOffOffers: dropOffOffers,
		ToolAvailable: func(string) bool { return true },
	})
	if err != nil {
		_ = store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = built.Lister.Close(context.Background())
		_ = built.Close()
		_ = store.Close()
	})
	return server.NewHandler(built.Backend()), built.Service, store
}

func doJSON(t *testing.T, handler http.Handler, method, path, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func waitInventorySettled(t *testing.T, handler http.Handler, id string) apiv1.Inventory {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		code, body := doJSON(t, handler, http.MethodGet, "/api/v1/inventories/"+id, "")
		if code != http.StatusOK {
			t.Fatalf("GET /api/v1/inventories/%s = %d %s", id, code, body)
		}
		var inv apiv1.Inventory
		if err := json.Unmarshal(body, &inv); err != nil {
			t.Fatal(err)
		}
		switch inv.Status {
		case apiv1.InventoryStatusCompleted, apiv1.InventoryStatusFailed, apiv1.InventoryStatusInterrupted, apiv1.InventoryStatusCanceled:
			return inv
		}
		<-ticker.C
	}
	t.Fatalf("inventory %s did not settle in time", id)
	return apiv1.Inventory{}
}

func TestManagedServerReportConversionEndToEnd(t *testing.T) {
	fixedNow := time.Now().UTC().Truncate(time.Second)
	reportedAt := fixedNow.Add(-24 * time.Hour)
	olderReportedAt := fixedNow.Add(-72 * time.Hour)
	futureReportedAt := fixedNow.Add(2 * time.Hour)

	fixtures := map[string]string{
		"s3://inv-bucket/ok/manifest.json":     writeS3InventoryFixture(t, "example-archive", reportedAt),
		"s3://inv-bucket/older/manifest.json":  writeS3InventoryFixture(t, "example-archive", olderReportedAt),
		"s3://inv-bucket/future/manifest.json": writeS3InventoryFixture(t, "example-archive", futureReportedAt),
	}

	var mu sync.Mutex
	interruptNext := false
	handler, svc, _ := openManagedReportHarness(
		t,
		func() time.Time { return fixedNow },
		storage.Placement{ClientsRead: true, ImportFrom: "s3://inv-bucket"},
		func(ctx context.Context, location string, target storage.ListingTarget, attempt int64) error {
			mu.Lock()
			interrupt := interruptNext
			interruptNext = false
			mu.Unlock()
			if interrupt {
				// Exit with no report and no completed dataset to settle as interrupted.
				return errors.New("simulated worker crash")
			}
			if target.Report == nil {
				return errors.New("unexpected live target")
			}
			localManifest, ok := fixtures[target.Report.Source]
			if !ok {
				return errors.New("unknown fixture " + target.Report.Source)
			}
			_, err := swath.Import(ctx, swath.ImportOptions{
				Format:  target.Report.Format,
				Source:  localManifest,
				Output:  location,
				Report:  managedReportPath(location, attempt),
				Options: target.Report.Options,
				Policy:  report.ValidationPolicy{AllowLocal: true},
			})
			return err
		},
	)

	// Add target S3 bucket.
	code, body := doJSON(t, handler, http.MethodPost, "/api/v1/storage", `{"slug":"archive","uri":"s3://example-archive","options":{"region":"us-east-1"}}`)
	if code != http.StatusCreated {
		t.Fatalf("add bucket = %d %s", code, body)
	}

	// 1. Sub-bucket --allow-import-from refuses s3-inventory manifest (shards can live anywhere in report bucket).
	svc.SetPlacement(storage.Placement{ClientsRead: true, ImportFrom: "s3://inv-bucket/ok"})
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/archive/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/ok/manifest.json"}}`)
	if code != http.StatusBadRequest {
		t.Fatalf("sub-bucket allow-import-from = %d %s, want 400", code, body)
	}
	if !bytes.Contains(body, []byte(`"location_not_allowed"`)) {
		t.Fatalf("expected location_not_allowed in %s", body)
	}

	// 2. Whole-bucket --allow-import-from succeeds and settles with origin=server, refreshable=false,
	// storage_match=name_only, result.report, and 48h current_through lag.
	svc.SetPlacement(storage.Placement{ClientsRead: true, ImportFrom: "s3://inv-bucket"})
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/archive/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/ok/manifest.json"}}`)
	if code != http.StatusCreated {
		t.Fatalf("POST managed report = %d %s", code, body)
	}
	var created apiv1.CreateInventoryResult
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	settled := waitInventorySettled(t, handler, string(created.Inventory.ID))
	if settled.Status != apiv1.InventoryStatusCompleted {
		t.Fatalf("settled status = %s (err=%+v), want completed", settled.Status, settled.Error)
	}
	if settled.Origin != apiv1.InventoryOriginServer {
		t.Errorf("Origin = %s, want server", settled.Origin)
	}
	if settled.Refreshable {
		t.Errorf("Refreshable = true, want false")
	}
	if !settled.InUse {
		t.Errorf("InUse = false, want true (use_error=%+v)", settled.UseError)
	}
	if settled.StorageMatch == nil || *settled.StorageMatch != apiv1.StorageMatchNameOnly {
		t.Errorf("StorageMatch = %v, want name_only", settled.StorageMatch)
	}
	if settled.Result == nil || settled.Result.Report == nil {
		t.Fatalf("expected result.report, got %+v", settled.Result)
	}
	if settled.Result.Report.Format != "s3-inventory" {
		t.Errorf("report format = %q, want s3-inventory", settled.Result.Report.Format)
	}
	if !settled.Result.Report.ReportedAt.Equal(reportedAt) {
		t.Errorf("reported_at = %v, want %v", settled.Result.Report.ReportedAt, reportedAt)
	}
	wantCurrentThrough := reportedAt.Add(-48 * time.Hour)
	if !settled.Result.CurrentThrough.Equal(wantCurrentThrough) {
		t.Errorf("current_through = %v, want %v (48h lag)", settled.Result.CurrentThrough, wantCurrentThrough)
	}
	if settled.Result.FileCount != 2 || settled.Result.SizeBytes == nil || *settled.Result.SizeBytes != 350 {
		t.Errorf("figures = count:%d size:%v, want 2 / 350", settled.Result.FileCount, settled.Result.SizeBytes)
	}

	// 3. An older managed report completes cleanly but does NOT displace the fresher inventory in use.
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/archive/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/older/manifest.json"}}`)
	if code != http.StatusCreated {
		t.Fatalf("POST older managed report = %d %s", code, body)
	}
	var olderCreated apiv1.CreateInventoryResult
	if err := json.Unmarshal(body, &olderCreated); err != nil {
		t.Fatal(err)
	}
	olderSettled := waitInventorySettled(t, handler, string(olderCreated.Inventory.ID))
	if olderSettled.Status != apiv1.InventoryStatusCompleted {
		t.Fatalf("older settled status = %s, want completed", olderSettled.Status)
	}
	if olderSettled.InUse {
		t.Errorf("older report displaced fresher inventory in use")
	}
	if olderSettled.UseError != nil {
		t.Errorf("older report UseError = %+v, want nil", olderSettled.UseError)
	}

	// 4. A future-dated report (>5m ahead of server clock) fails settlement cleanly.
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/archive/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/future/manifest.json"}}`)
	if code != http.StatusCreated {
		t.Fatalf("POST future managed report = %d %s", code, body)
	}
	var futureCreated apiv1.CreateInventoryResult
	if err := json.Unmarshal(body, &futureCreated); err != nil {
		t.Fatal(err)
	}
	futureSettled := waitInventorySettled(t, handler, string(futureCreated.Inventory.ID))
	if futureSettled.Status != apiv1.InventoryStatusFailed {
		t.Fatalf("future report settled status = %s, want failed", futureSettled.Status)
	}
	if futureSettled.InUse {
		t.Errorf("future report was put in use")
	}

	// 5. Interrupted managed report has resumable=false, resume_reason=null, and POST /resume returns 409 report_conversion.
	mu.Lock()
	interruptNext = true
	mu.Unlock()
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/archive/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/ok/manifest.json"}}`)
	if code != http.StatusCreated {
		t.Fatalf("POST interrupted managed report = %d %s", code, body)
	}
	var intCreated apiv1.CreateInventoryResult
	if err := json.Unmarshal(body, &intCreated); err != nil {
		t.Fatal(err)
	}
	intSettled := waitInventorySettled(t, handler, string(intCreated.Inventory.ID))
	if intSettled.Status != apiv1.InventoryStatusInterrupted {
		t.Fatalf("interrupted settled status = %s, want interrupted", intSettled.Status)
	}
	if intSettled.Resumable {
		t.Errorf("interrupted report Resumable = true, want false")
	}
	if intSettled.ResumeReason != nil {
		t.Errorf("interrupted report ResumeReason = %v, want nil", *intSettled.ResumeReason)
	}
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/inventories/"+string(intSettled.ID)+"/resume", "")
	if code != http.StatusConflict {
		t.Fatalf("POST /resume on report = %d %s, want 409", code, body)
	}
	if !bytes.Contains(body, []byte(`"INVENTORY_NOT_RESUMABLE"`)) || !bytes.Contains(body, []byte(`"report_conversion"`)) {
		t.Errorf("POST /resume body = %s, want INVENTORY_NOT_RESUMABLE with report_conversion", body)
	}
}

func TestManagedServerReportConcurrencyEndToEnd(t *testing.T) {
	started := make(chan struct{}, 16)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unlock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unlock)

	handler, _, _ := openManagedReportHarness(
		t,
		func() time.Time { return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC) },
		storage.Placement{ClientsRead: true, ImportFrom: "s3://inv-bucket"},
		func(ctx context.Context, _ string, _ storage.ListingTarget, _ int64) error {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return errors.New("stopped")
		},
	)

	// Add three S3 buckets so each active-job category can run cleanly without interference.
	for _, slug := range []string{"live-b", "pinned-b", "unpinned-b"} {
		code, body := doJSON(t, handler, http.MethodPost, "/api/v1/storage", `{"slug":"`+slug+`","uri":"s3://example-`+slug+`","options":{"region":"us-east-1"}}`)
		if code != http.StatusCreated {
			t.Fatalf("add %s = %d %s", slug, code, body)
		}
	}

	// Start active live listing on live-b.
	code, body := doJSON(t, handler, http.MethodPost, "/api/v1/storage/live-b/inventories", `{}`)
	if code != http.StatusCreated {
		t.Fatalf("start live = %d %s", code, body)
	}
	<-started

	// live + live -> 200 join
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/live-b/inventories", `{}`)
	if code != http.StatusOK {
		t.Fatalf("live + live = %d %s, want 200", code, body)
	}
	// live + report -> 409 INVENTORY_IN_PROGRESS
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/live-b/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/a/manifest.json"}}`)
	if code != http.StatusConflict || !bytes.Contains(body, []byte(`"INVENTORY_IN_PROGRESS"`)) {
		t.Fatalf("live + report = %d %s, want 409 INVENTORY_IN_PROGRESS", code, body)
	}

	// Start active pinned report on pinned-b.
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/pinned-b/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/a/manifest.json"}}`)
	if code != http.StatusCreated {
		t.Fatalf("start pinned report = %d %s", code, body)
	}
	<-started

	// report + live -> 409 INVENTORY_IN_PROGRESS
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/pinned-b/inventories", `{}`)
	if code != http.StatusConflict || !bytes.Contains(body, []byte(`"INVENTORY_IN_PROGRESS"`)) {
		t.Fatalf("report + live = %d %s, want 409 INVENTORY_IN_PROGRESS", code, body)
	}
	// pinned + identical pinned -> 200 join
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/pinned-b/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/a/manifest.json"}}`)
	if code != http.StatusOK {
		t.Fatalf("pinned + same pinned = %d %s, want 200", code, body)
	}
	// pinned + different pinned -> 409 INVENTORY_IN_PROGRESS
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/pinned-b/inventories", `{"report":{"format":"s3-inventory","location":"s3://inv-bucket/b/manifest.json"}}`)
	if code != http.StatusConflict || !bytes.Contains(body, []byte(`"INVENTORY_IN_PROGRESS"`)) {
		t.Fatalf("pinned + different pinned = %d %s, want 409 INVENTORY_IN_PROGRESS", code, body)
	}

	// Start active unpinned report (s3-metadata without snapshot) on unpinned-b.
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/unpinned-b/inventories", `{"report":{"format":"s3-metadata","location":"s3://inv-bucket"}}`)
	if code != http.StatusCreated {
		t.Fatalf("start unpinned report = %d %s", code, body)
	}
	<-started

	// unpinned + unpinned -> 409 INVENTORY_IN_PROGRESS
	code, body = doJSON(t, handler, http.MethodPost, "/api/v1/storage/unpinned-b/inventories", `{"report":{"format":"s3-metadata","location":"s3://inv-bucket"}}`)
	if code != http.StatusConflict || !bytes.Contains(body, []byte(`"INVENTORY_IN_PROGRESS"`)) {
		t.Fatalf("unpinned + unpinned = %d %s, want 409 INVENTORY_IN_PROGRESS", code, body)
	}

	unlock()
}
