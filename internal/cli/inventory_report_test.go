// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryImportReportFlagValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"option without format", []string{"inventory", "import", "archive", "/tmp/x", "--option", "s3_region=us-east-1"}, "--option needs --format"},
		{"no-wait without format", []string{"inventory", "import", "archive", "/tmp/x", "--no-wait"}, "--no-wait needs --format"},
		{"no-wait without endpoint", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--no-wait"}, "--no-wait needs a server"},
		{"expected-digest with format", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--expected-digest", "sha256:" + strings.Repeat("a", 64)}, "--expected-digest cannot be used with --format"},
		{"empty expected-digest with format", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--expected-digest="}, "--expected-digest needs DIGEST"},
		{"unknown format", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "bogus"}, `--format needs s3-inventory, s3-metadata, gcs-insights, gcs-inventory, hdfs-fsimage or listing, got "bogus"`},
		{"empty format", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", ""}, `--format needs s3-inventory, s3-metadata, gcs-insights, gcs-inventory, hdfs-fsimage or listing, got ""`},
		{"format without a value", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format"}, "--format needs s3-inventory, s3-metadata, gcs-insights, gcs-inventory, hdfs-fsimage or listing"},
		{"option missing equals", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--option", "s3_region"}, "KEY=VALUE"},
		{"option empty key", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--option", "=us-east-1"}, "KEY=VALUE"},
		{"duplicate option", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--option", "s3_region=us-east-1", "--option", "s3_region=us-west-2"}, "more than once"},
		{"unknown option", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--option", "nope=1"}, `unknown option "nope" for report format s3-inventory, which takes anonymous, duckdb, endpoint_url, mode, s3_dualstack, s3_fips, s3_path_style, s3_profile, s3_region, s3_requester_pays or seed_from`},
		{"all_versions option hidden", []string{"inventory", "import", "archive", "s3://inv/m.json", "--format", "s3-inventory", "--option", "all_versions=true"}, "unknown option"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
			cmd.SetArgs(tc.args)
			err := cmd.Execute()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) && !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("got err=%q stderr=%q, want %q", err.Error(), stderr.String(), tc.wantErr)
			}
		})
	}
}

// TestReportFailureHidesSecretsOfURIs takes the user information and the whole
// query out of every URI of a conversion's text, whatever is around it.
func TestReportFailureHidesSecretsOfURIs(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"one URI begins another", "GET https://acct.example/c?comp=list then https://acct.example/c?comp=list&sig=SECRET", "GET https://acct.example/c?[redacted] then https://acct.example/c?[redacted]"},
		{"the longer URI first", "https://h/c?a=1&sig=SECRET then https://h/c?a=1", "https://h/c?[redacted] then https://h/c?[redacted]"},
		{"one URI twice", "https://h/c?sig=SECRET https://h/c?sig=SECRET", "https://h/c?[redacted] https://h/c?[redacted]"},
		{"user information in a value", "endpoint=https://user:SECRET@h/x failed", "endpoint=https://[redacted]@h/x failed"},
		{"user information and a query in a value", "endpoint=https://user:SECRET@h/x?sig=SECRET, retrying", "endpoint=https://[redacted]@h/x?[redacted], retrying"},
		{"two URIs in one word", "from=https://h/x,to=https://user:SECRET@h/y?sig=SECRET", "from=https://h/x,to=https://[redacted]@h/y?[redacted]"},
		{"a user with an at sign", "https://user@example.com:SECRET@h/x", "https://[redacted]@h/x"},
		{"in quotes", `Get "https://h/c?sig=SECRET": connection refused`, `Get "https://h/c?[redacted]": connection refused`},
		{"a quote in the query", `https://h/c?a='1'&sig=SECRET.`, `https://h/c?[redacted].`},
		{"nothing to hide", "no object at s3://b/a@b.csv", "no object at s3://b/a@b.csv"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := newRedactingWriter(nil, nil).scrub(tc.text); got != tc.want {
				t.Errorf("scrub = %q, want %q", got, tc.want)
			}
		})
	}
}

// The help of inventory import names each report format and its options, those
// of the catalog that listReportFormats answers.
func TestInventoryImportHelpNamesTheReportFormats(t *testing.T) {
	_, options, found := strings.Cut(helpPages["inventory import"], "Give a format its options")
	if !found {
		t.Fatal("the help has no list of options")
	}
	options, _, _ = strings.Cut(options, "Varve takes")
	formats := storage.ReportFormats()
	fields := strings.Fields(strings.ReplaceAll(strings.SplitN(options, "\n\n", 2)[1], ",", ""))
	var want []string
	for _, format := range formats {
		want = append(want, format.Name)
		for _, option := range format.Options {
			want = append(want, option.Name)
		}
	}
	if !slices.Equal(fields, want) {
		t.Errorf("the help lists %q, want %q", fields, want)
	}
}

func TestInventoryImportReportServerRouting(t *testing.T) {
	const s3Bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-archive","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const gcsBucket = `{"id":"bk_d6jc2u0fctc5g3p2m7h0","slug":"lake","kind":"bucket","protocol":"gcs","uri":"gs://example-lake","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const pendingInv = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"server","files_kept":"in_record","refreshable":false,"status":"pending","in_use":false,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":1,"attempt_started_at":null,"finished_at":null,"cancel_requested_at":null,"resumable":false,"progress":null,"result":null,"error":null,"use_error":null,"imported_from":null}`
	const formatsAvail = `{"items":[{"name":"s3-inventory","label":"S3 Inventory","summary":"s3","target_protocol":"s3","schema":"v1","location":{"schemes":["s3"],"accepts_local_path":true,"local_only":false,"label":"loc","placeholder":"s3://","help":"h"},"options":[],"tool":{"name":"duckdb","requirement":"optional","note":null},"server_supported":true,"server_available":true},{"name":"gcs-insights","label":"GCS Insights","summary":"gcs","target_protocol":"gcs","schema":"v1","location":{"schemes":["bq"],"accepts_local_path":false,"local_only":false,"label":"loc","placeholder":"bq://","help":"h"},"options":[],"tool":{"name":null,"requirement":"none","note":null},"server_supported":true,"server_available":true}]}`

	var gotBody []byte
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/report-formats":
			_, _ = w.Write([]byte(formatsAvail))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/archive":
			_, _ = w.Write([]byte(s3Bucket))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/lake":
			_, _ = w.Write([]byte(gcsBucket))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/inventories"):
			gotPath = r.URL.Path
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			gotBody = buf.Bytes()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"created":true,"inventory":` + pendingInv + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found","details":{},"request_id":null}}`))
		}
	}))
	defer srv.Close()

	// 1. S3 inventory remote report with --endpoint --no-wait routes to POST /storage/archive/inventories.
	var stdout, stderr bytes.Buffer
	cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd.SetArgs([]string{
		"--endpoint", srv.URL,
		"inventory", "import", "archive", "s3://inv-bucket/2026/manifest.json",
		"--format", "s3-inventory",
		"--option", "s3_region=us-east-1",
		"--option", "anonymous=true",
		"--no-wait",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("server-side s3-inventory failed: %v (stderr=%s)", err, stderr.String())
	}
	if gotPath != "/api/v1/storage/archive/inventories" {
		t.Fatalf("POST path = %q, want /api/v1/storage/archive/inventories", gotPath)
	}
	var sent apiv1.CreateInventoryRequest
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal sent body %s: %v", gotBody, err)
	}
	if sent.Report == nil || sent.Report.Format != "s3-inventory" || sent.Report.Location != "s3://inv-bucket/2026/manifest.json" {
		t.Fatalf("sent report = %+v", sent.Report)
	}
	if sent.Report.Options == nil || (*sent.Report.Options)["s3_region"] != "us-east-1" || (*sent.Report.Options)["anonymous"] != true {
		t.Fatalf("sent options = %+v", sent.Report.Options)
	}

	// 2. GCS Insights auto-derives bucket=example-lake and refuses conflicting bucket.
	gotBody = nil
	stdout.Reset()
	stderr.Reset()
	cmd2 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd2.SetArgs([]string{
		"--endpoint", srv.URL,
		"inventory", "import", "lake", "bq://my-proj.insights_ds",
		"--format", "gcs-insights",
		"--no-wait",
	})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("server-side gcs-insights failed: %v (stderr=%s)", err, stderr.String())
	}
	var sentGCS apiv1.CreateInventoryRequest
	if err := json.Unmarshal(gotBody, &sentGCS); err != nil {
		t.Fatal(err)
	}
	if sentGCS.Report == nil || sentGCS.Report.Options == nil || (*sentGCS.Report.Options)["bucket"] != "example-lake" {
		t.Fatalf("gcs-insights implied bucket missing: %s", gotBody)
	}

	// 3. Client-only option (--option s3_profile=prod) falls back to client conversion and refuses --no-wait.
	stdout.Reset()
	stderr.Reset()
	cmd3 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd3.SetArgs([]string{
		"--endpoint", srv.URL,
		"inventory", "import", "archive", "s3://inv-bucket/2026/manifest.json",
		"--format", "s3-inventory",
		"--option", "s3_profile=prod",
		"--no-wait",
	})
	if err := cmd3.Execute(); err == nil || (!strings.Contains(err.Error(), "--no-wait") && !strings.Contains(stderr.String(), "--no-wait")) {
		t.Fatalf("expected --no-wait refusal on client-only option, got err=%v stderr=%s", err, stderr.String())
	}

	// 4. Conflicting storage-implied bucket option is rejected before sending any request.
	gotBody = nil
	stdout.Reset()
	stderr.Reset()
	cmd4 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd4.SetArgs([]string{
		"--endpoint", srv.URL,
		"inventory", "import", "lake", "bq://my-proj.insights_ds",
		"--format", "gcs-insights",
		"--option", "bucket=wrong-bucket",
		"--no-wait",
	})
	if err := cmd4.Execute(); err == nil {
		t.Fatal("expected conflicting bucket option to fail")
	}
	if len(gotBody) != 0 {
		t.Fatalf("conflicting bucket option sent request: %s", gotBody)
	}
}

func TestInventoryImportReportClientConversionUploadsWithoutLeakingTempDir(t *testing.T) {
	const s3Bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-archive","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const recordResp = `{"record_id":"rec_1","home_path":"/varve","own_machine":null,"default_machine_slug":null,"server":{"name":"varve","version":"0.5.0","commit":"dev","build_date":"2026-11-20","read_only":false,"features":["inventory.create"],"drop_offs":[{"kind":"upload","max_bytes":1073741824}]}}`
	const committedInv = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"imported","files_kept":"in_record","refreshable":false,"status":"completed","in_use":true,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":null,"attempt_started_at":null,"finished_at":"2026-11-26T09:14:02Z","cancel_requested_at":null,"resumable":false,"progress":null,"result":{"coverage":"full","file_count":2,"size_bytes":350,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0,"listing_started_at":null,"listing_finished_at":null,"report":{"format":"s3-inventory","reported_at":"2026-11-20T00:00:00Z"},"current_through":"2026-11-18T00:00:00Z","manifest_digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000"},"error":null,"use_error":null,"imported_from":null}`

	var commitBody map[string]any
	uploadedFiles := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/archive":
			_, _ = w.Write([]byte(s3Bucket))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/record":
			_, _ = w.Write([]byte(recordResp))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/drop-offs":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"handle":"h_test","kind":"upload","origin":"imported","max_bytes":1073741824,"expires_at":"2026-12-30T00:00:00Z"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/drop-offs/h_test/files":
			uploadedFiles++
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"` + r.URL.Query().Get("name") + `","bytes":` + jsonNumber(buf.Len()) + `}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/inventories/commit":
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			_ = json.Unmarshal(buf.Bytes(), &commitBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"created":true,"inventory":` + committedInv + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found","details":{},"request_id":null}}`))
		}
	}))
	defer srv.Close()

	// Create a valid local S3 Inventory report (gzip CSV + manifest.json).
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
	manifest := `{
		"sourceBucket": "example-archive",
		"destinationBucket": "arn:aws:s3:::inv-dest",
		"version": "2016-11-30",
		"creationTimestamp": "1795089600000",
		"fileFormat": "CSV",
		"fileSchema": "Bucket, Key, Size, LastModifiedDate",
		"files": [{"key": "` + csvRel + `", "size": ` + jsonNumber(len(gzBuf.Bytes())) + `}]
	}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	var usedTempOut string
	cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{
		ImportReport: func(ctx context.Context, opts swath.ImportOptions) (swath.ImportResult, error) {
			usedTempOut = opts.Output
			return swath.Import(ctx, opts)
		},
	})
	cmd.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "archive", manifestPath, "--format", "s3-inventory", "-o", "json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("client report import failed: %v (stderr=%s)", err, stderr.String())
	}
	if uploadedFiles < 2 {
		t.Fatalf("uploadedFiles = %d, want manifest + parquet part", uploadedFiles)
	}
	if _, leaked := commitBody["imported_from"]; leaked {
		t.Errorf("temp dir leaked into commit imported_from: %v", commitBody["imported_from"])
	}
	if usedTempOut == "" {
		t.Fatal("expected ImportReport to run")
	}
	if _, err := os.Stat(filepath.Dir(usedTempOut)); !os.IsNotExist(err) {
		t.Errorf("temporary conversion directory was not cleaned up: %s", filepath.Dir(usedTempOut))
	}
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestInventoryImportReportRedactsCredentialPaths(t *testing.T) {
	const gcsBucket = `{"id":"bk_d6jc2u0fctc5g3p2m7h0","slug":"lake","kind":"bucket","protocol":"gcs","uri":"gs://example-lake","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const recordResp = `{"record_id":"rec_1","home_path":"/varve","own_machine":null,"default_machine_slug":null,"server":{"name":"varve","version":"0.5.0","commit":"dev","build_date":"2026-11-20","read_only":false,"features":["inventory.create"],"drop_offs":[{"kind":"upload","max_bytes":1073741824}]}}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/lake":
			_, _ = w.Write([]byte(gcsBucket))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/record":
			_, _ = w.Write([]byte(recordResp))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found","details":{},"request_id":null}}`))
		}
	}))
	defer srv.Close()

	const credCanary = "/secret/canary/sa-key.json"
	const envCanary = "/secret/canary/env-adc.json"
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", envCanary)

	failingRunner := Runners{
		ImportReport: func(_ context.Context, opts swath.ImportOptions) (swath.ImportResult, error) {
			if opts.Stderr != nil {
				_, _ = fmt.Fprintf(opts.Stderr, "loading credentials from %s and fallback %s\n", credCanary, envCanary)
			}
			return swath.ImportResult{}, fmt.Errorf("%w: open %s: permission denied (env %s)", swath.ErrSourceDenied, credCanary, envCanary)
		},
	}

	for _, tc := range []struct {
		name      string
		extraArgs []string
	}{
		{"human error", nil},
		{"json error", []string{"-o", "json"}},
		{"verbose stderr", []string{"--verbose"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, failingRunner)
			args := append([]string{
				"--endpoint", srv.URL,
				"inventory", "import", "lake", "gs://inv-bucket/manifest.json",
				"--format", "gcs-inventory",
				"--option", "gcs_credentials_file=" + credCanary,
			}, tc.extraArgs...)
			cmd.SetArgs(args)
			err := cmd.Execute()
			if err == nil {
				t.Fatal("expected conversion failure")
			}
			combined := stdout.String() + "\n" + stderr.String() + "\n" + err.Error()
			for _, canary := range []string{credCanary, envCanary} {
				if strings.Contains(combined, canary) {
					t.Errorf("credential path canary %q leaked in output:\nstdout=%s\nstderr=%s\nerr=%v", canary, stdout.String(), stderr.String(), err)
				}
			}
			if tc.name == "verbose stderr" && !strings.Contains(stderr.String(), "[redacted]") {
				t.Errorf("expected [redacted] marker in --verbose stderr, got: %s", stderr.String())
			}
		})
	}

	// An error Varve has no words for gives the cause, redacted as the
	// verbose log is.
	t.Run("unmapped error gives its cause without its secrets", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{
			ImportReport: func(_ context.Context, _ swath.ImportOptions) (swath.ImportResult, error) {
				return swath.ImportResult{}, errors.New("no .parquet file at https://inv-bucket.example/data?X-Goog-Signature=canary with " + credCanary)
			},
		})
		cmd.SetArgs([]string{
			"--endpoint", srv.URL,
			"inventory", "import", "lake", "gs://inv-bucket/manifest.json",
			"--format", "gcs-inventory",
			"--option", "gcs_credentials_file=" + credCanary,
		})
		err := cmd.Execute()
		if err == nil {
			t.Fatal("expected failure")
		}
		const want = "error: failed to convert gcs-inventory report: no .parquet file at https://inv-bucket.example/data?[redacted] with [redacted]\n"
		if combined := stdout.String() + stderr.String(); combined != want {
			t.Errorf("the failure says %q, want %q", combined, want)
		}
	})

	// The converter prints the path that LOCATION was read as, and others near it.
	// Its log and its error show what is hidden of the word as an error of Varve's does.
	t.Run("a LOCATION that may hold a credential", func(t *testing.T) {
		t.Chdir(testtemp.ResolvedDir(t))
		const word = "KEY:PRIVATE@PRIVATE//PRIVATE/PRIVATE@bucket/manifest.json"
		runners := Runners{ImportReport: func(_ context.Context, opts swath.ImportOptions) (swath.ImportResult, error) {
			if !strings.HasSuffix(opts.Source, "/KEY:PRIVATE@PRIVATE/PRIVATE/PRIVATE@bucket/manifest.json") {
				t.Errorf("converts %q, want the path of %s", opts.Source, word)
			}
			beside := strings.TrimSuffix(opts.Source, "manifest.json")
			above := strings.TrimSuffix(beside, "PRIVATE@bucket/")
			top := strings.TrimSuffix(above, "PRIVATE/")
			fmt.Fprintf(opts.Stderr, "read %s\nlooked at %sdata/1.csv, %sdata/1.csv, %sdata/1.csv\ntyped %s\n", opts.Source, beside, above, top, word)
			return swath.ImportResult{}, fmt.Errorf("parse %s: no files", opts.Source)
		}}
		var stdout, stderr bytes.Buffer
		exit := Run(t.Context(), newRoot(posixHost(), nil, nil, &stdout, &stderr, BuildInfo{}, runners),
			[]string{"--endpoint", srv.URL, "inventory", "import", "lake", word, "--format", "gcs-inventory", "-v"})
		commandRun{stdout.String(), stderr.String(), exit}.check(t, commandRun{exit: 1, stderr: "verbose: GET /api/v1/storage/lake\n" +
			"verbose: GET /api/v1/record\n" +
			"read [redacted]@bucket/manifest.json\n" +
			"looked at [redacted]@bucket/data/1.csv, [redacted]/data/1.csv, [redacted]/data/1.csv\n" +
			"typed [redacted]@bucket/manifest.json\n" +
			"error: failed to convert gcs-inventory report: parse [redacted]@bucket/manifest.json: no files\n"})
	})

	// What is hidden of these words is in other text too, once it is cut or cleaned.
	t.Run("a LOCATION whose hidden part other text has", func(t *testing.T) {
		dir := testtemp.ResolvedDir(t)
		t.Chdir(dir)
		for _, word := range []string{":@bucket", ":/@bucket", "KEY:PRIVATE/../data/x@bucket", "KEY:PRIVATE/..@bucket"} {
			line := "read " + dir + "/data/1.csv of s3://inv: line 1"
			runners := Runners{ImportReport: func(_ context.Context, opts swath.ImportOptions) (swath.ImportResult, error) {
				fmt.Fprintln(opts.Stderr, line)
				return swath.ImportResult{}, errors.New(line)
			}}
			var stdout, stderr bytes.Buffer
			Run(t.Context(), newRoot(posixHost(), nil, nil, &stdout, &stderr, BuildInfo{}, runners),
				[]string{"--endpoint", srv.URL, "inventory", "import", "lake", word, "--format", "gcs-inventory", "-v"})
			if want := line + "\nerror: failed to convert gcs-inventory report: " + line + "\n"; !strings.HasSuffix(stderr.String(), "\n"+want) {
				t.Errorf("%s: %q, want it to end %q", word, stderr.String(), want)
			}
		}
	})

	// Swath words a usage error for its own command. Varve names the option, and
	// leaves an address Swath redacted as it is.
	t.Run("usage error names the option", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{
			ImportReport: func(_ context.Context, _ swath.ImportOptions) (swath.ImportResult, error) {
				return swath.ImportResult{}, fmt.Errorf("%w: --seed-from s3://b/p?[redacted]: want a local path", swath.ErrUsage)
			},
		})
		cmd.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "lake", "gs://inv-bucket/manifest.json", "--format", "gcs-inventory", "--option", "seed_from=/old/listing"})
		if err := cmd.Execute(); err == nil {
			t.Fatal("expected failure")
		}
		if got, want := stderr.String(), "option seed_from s3://b/p?[redacted]: want a local path\n"; !strings.HasSuffix(got, want) || strings.Contains(got, "--seed-from") {
			t.Errorf("the failure says %q, want it to end %q", got, want)
		}
	})
}

func TestInventoryImportReportServerWaitedOutput(t *testing.T) {
	const s3Bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-archive","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const gcsBucket = `{"id":"bk_d6jc2u0fctc5g3p2m7h0","slug":"lake","kind":"bucket","protocol":"gcs","uri":"gs://example-lake","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const pendingInv = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"server","files_kept":"in_record","refreshable":false,"status":"pending","in_use":false,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":1,"attempt_started_at":null,"finished_at":null,"cancel_requested_at":null,"resumable":false,"progress":null,"result":null,"error":null,"use_error":null,"imported_from":null}`
	const completedNotInUse = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"server","files_kept":"in_record","refreshable":false,"status":"completed","in_use":false,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":1,"attempt_started_at":"2026-11-26T09:14:02Z","finished_at":"2026-11-26T09:14:05Z","cancel_requested_at":null,"resumable":false,"progress":null,"result":{"coverage":"full","file_count":4,"size_bytes":1024,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0,"listing_started_at":null,"listing_finished_at":null,"report":{"format":"s3-inventory","reported_at":"2026-11-20T00:00:00Z"},"current_through":"2026-11-18T00:00:00Z","manifest_digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000"},"error":null,"use_error":null,"imported_from":null}`
	const failedInv = `{"id":"inv_d6jf8q0fctc5g3p2m7k1","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"server","files_kept":"in_record","refreshable":false,"status":"failed","in_use":false,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":1,"attempt_started_at":"2026-11-26T09:14:02Z","finished_at":"2026-11-26T09:14:05Z","cancel_requested_at":null,"resumable":false,"progress":null,"result":null,"error":{"code":"UNAVAILABLE","message":"report conversion failed"},"use_error":null,"imported_from":null}`
	const formatsAvail = `{"items":[{"name":"s3-inventory","label":"S3 Inventory","summary":"s3","target_protocol":"s3","schema":"v1","location":{"schemes":["s3"],"accepts_local_path":true,"local_only":false,"label":"loc","placeholder":"s3://","help":"h"},"options":[],"tool":{"name":"duckdb","requirement":"optional","note":null},"server_supported":true,"server_available":true},{"name":"gcs-insights","label":"GCS Insights","summary":"gcs","target_protocol":"gcs","schema":"v1","location":{"schemes":["bq"],"accepts_local_path":false,"local_only":false,"label":"loc","placeholder":"bq://","help":"h"},"options":[],"tool":{"name":null,"requirement":"none","note":null},"server_supported":true,"server_available":true}]}`

	mode := "complete"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/report-formats":
			_, _ = w.Write([]byte(formatsAvail))
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/storage/archive" || r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg"):
			_, _ = w.Write([]byte(s3Bucket))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/lake":
			_, _ = w.Write([]byte(gcsBucket))
		case r.Method == http.MethodPost && (r.URL.Path == "/api/v1/storage/archive/inventories" || r.URL.Path == "/api/v1/storage/lake/inventories"):
			switch mode {
			case "complete":
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"created":true,"inventory":` + pendingInv + `}`))
			case "fail":
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"created":true,"inventory":` + failedInv + `}`))
			case "refuse":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"INVALID_REQUEST","message":"not allowed","details":{"field":"report.location","reason":"location_not_allowed"},"request_id":null}}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0":
			_, _ = w.Write([]byte(completedNotInUse))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found","details":{},"request_id":null}}`))
		}
	}))
	defer srv.Close()

	// 1. Waited completed conversion renders recorded inventory details + freshness-protection note.
	var stdout, stderr bytes.Buffer
	cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "archive", "s3://inv-bucket/2026/manifest.json", "--format", "s3-inventory"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("waited server report import failed: %v (stderr=%s)", err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "s3-inventory") || !strings.Contains(stdout.String(), "4") {
		t.Errorf("expected recorded inventory details in stdout, got:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "was not put in use: archive has a newer listing in use") {
		t.Errorf("expected freshness-protection note in stderr, got:\n%s", stderr.String())
	}

	// 2. Waited failed conversion returns an error.
	mode = "fail"
	stdout.Reset()
	stderr.Reset()
	cmd2 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd2.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "archive", "s3://inv-bucket/2026/manifest.json", "--format", "s3-inventory"})
	if err := cmd2.Execute(); err == nil {
		t.Fatal("expected failed server report conversion to return an error")
	}

	// 3. Location refusal suggests whole-bucket --allow-import-from and local report conversion (not "download the listing").
	mode = "refuse"
	stdout.Reset()
	stderr.Reset()
	cmd3 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd3.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "archive", "s3://inv-bucket/2026/manifest.json", "--format", "s3-inventory"})
	err := cmd3.Execute()
	if err == nil {
		t.Fatal("expected location_not_allowed error")
	}
	msg := stderr.String() + "\n" + err.Error()
	if !strings.Contains(msg, "--allow-import-from s3://inv-bucket") {
		t.Errorf("expected whole-bucket --allow-import-from guidance, got:\n%s", msg)
	}
	if strings.Contains(strings.ToLower(msg), "download the listing") {
		t.Errorf("should not suggest 'download the listing' for --format reports, got:\n%s", msg)
	}
	if !strings.Contains(msg, "--format s3-inventory") {
		t.Errorf("expected local report conversion guidance, got:\n%s", msg)
	}

	// 4. Non-local-path format (gcs-insights) refusal does NOT suggest LOCAL_PATH.
	stdout.Reset()
	stderr.Reset()
	cmd4 := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{})
	cmd4.SetArgs([]string{"--endpoint", srv.URL, "inventory", "import", "lake", "bq://my-proj.insights_ds", "--format", "gcs-insights"})
	err = cmd4.Execute()
	if err == nil {
		t.Fatal("expected location_not_allowed error for gcs-insights")
	}
	msg = stderr.String() + "\n" + err.Error()
	if !strings.Contains(msg, "--allow-import-from bq://my-proj.insights_ds") {
		t.Errorf("expected bq:// --allow-import-from guidance, got:\n%s", msg)
	}
	if strings.Contains(msg, "LOCAL_PATH") || strings.Contains(strings.ToLower(msg), "download the report locally") {
		t.Errorf("gcs-insights refusal should not suggest LOCAL_PATH, got:\n%s", msg)
	}
	if !strings.Contains(msg, "varve swath import gcs-insights") {
		t.Errorf("expected varve swath import guidance for gcs-insights, got:\n%s", msg)
	}
}

func TestInventoryImportReportFallsBackWhenServerUnavailable(t *testing.T) {
	const s3Bucket = `{"id":"bk_d6jc2u0fctc5g3p2m7hg","slug":"archive","kind":"bucket","protocol":"s3","uri":"s3://example-archive","reader":"server","live_listing":true,"inventory_retention":"two","tags":{},"attributes":{},"created_at":"2026-11-20T00:00:00Z","updated_at":"2026-11-20T00:00:00Z"}`
	const recordResp = `{"record_id":"rec_1","home_path":"/varve","own_machine":null,"default_machine_slug":null,"server":{"name":"varve","version":"0.5.0","commit":"dev","build_date":"2026-11-20","read_only":false,"features":["inventory.create"],"drop_offs":[{"kind":"upload","max_bytes":1073741824}]}}`
	const formatsNoDuckDB = `{"items":[{"name":"s3-metadata","label":"S3 Metadata","summary":"s3m","target_protocol":"s3","schema":"v1","location":{"schemes":["s3"],"accepts_local_path":false,"local_only":false,"label":"loc","placeholder":"s3://","help":"h"},"options":[],"tool":{"name":"duckdb","requirement":"required","note":"Needs DuckDB"},"server_supported":true,"server_available":false}]}`
	const committedInv = `{"id":"inv_d6jf8q0fctc5g3p2m7k0","storage_id":"bk_d6jc2u0fctc5g3p2m7hg","origin":"imported","files_kept":"in_record","refreshable":false,"status":"completed","in_use":true,"location":"/varve/inv","anonymous":false,"created_at":"2026-11-26T09:14:02Z","attempt":null,"attempt_started_at":null,"finished_at":"2026-11-26T09:14:02Z","cancel_requested_at":null,"resumable":false,"progress":null,"result":{"coverage":"full","file_count":2,"size_bytes":350,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0,"listing_started_at":null,"listing_finished_at":null,"report":{"format":"s3-inventory","reported_at":"2026-11-20T00:00:00Z"},"current_through":"2026-11-18T00:00:00Z","manifest_digest":"sha256:0000000000000000000000000000000000000000000000000000000000000000"},"error":null,"use_error":null,"imported_from":null}`

	// Build a real local S3 Inventory report so the stubbed ImportReport can
	// emit a valid Swath listing into opts.Output without needing live S3/DuckDB.
	reportDir := t.TempDir()
	csvRel := "data/part1.csv.gz"
	if err := os.MkdirAll(filepath.Join(reportDir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write([]byte("\"example-archive\",\"a/one.txt\",\"100\",\"2026-11-19T10:00:00.000Z\"\n"))
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reportDir, csvRel), gzBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(reportDir, "manifest.json")
	manifest := `{"sourceBucket":"example-archive","destinationBucket":"arn:aws:s3:::inv-dest","version":"2016-11-30","creationTimestamp":"1795089600000","fileFormat":"CSV","fileSchema":"Bucket, Key, Size, LastModifiedDate","files":[{"key":"` + csvRel + `","size":` + jsonNumber(len(gzBuf.Bytes())) + `}]}`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	serverCreateCalled := false
	clientCommitCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/report-formats":
			_, _ = w.Write([]byte(formatsNoDuckDB))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/archive":
			_, _ = w.Write([]byte(s3Bucket))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/record":
			_, _ = w.Write([]byte(recordResp))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/archive/inventories":
			serverCreateCalled = true
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"UNAVAILABLE","message":"duckdb missing","details":{},"request_id":null}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/drop-offs":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"handle":"h_test","kind":"upload","origin":"imported","max_bytes":1073741824,"expires_at":"2026-12-30T00:00:00Z"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/drop-offs/h_test/files":
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"` + r.URL.Query().Get("name") + `","bytes":` + jsonNumber(buf.Len()) + `}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/inventories/commit":
			clientCommitCalled = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"created":true,"inventory":` + committedInv + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"not found","details":{},"request_id":null}}`))
		}
	}))
	defer srv.Close()

	clientImportCalled := false
	var stdout, stderr bytes.Buffer
	cmd := New(nil, nil, &stdout, &stderr, BuildInfo{Version: developmentVersion}, Runners{
		ImportReport: func(ctx context.Context, opts swath.ImportOptions) (swath.ImportResult, error) {
			clientImportCalled = true
			if opts.Format != "s3-metadata" || opts.Source != "s3://inv-bucket" {
				t.Errorf("unexpected client import opts: format=%q source=%q", opts.Format, opts.Source)
			}
			// Produce a valid listing in opts.Output using the local fixture.
			return swath.Import(ctx, swath.ImportOptions{
				Format: "s3-inventory",
				Source: manifestPath,
				Output: opts.Output,
				Policy: clientReportPolicy,
			})
		},
	})
	cmd.SetArgs([]string{
		"--endpoint", srv.URL,
		"inventory", "import", "archive", "s3://inv-bucket",
		"--format", "s3-metadata",
		"-o", "json",
	})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("fallback client import failed: %v (stderr=%s)", err, stderr.String())
	}
	if serverCreateCalled {
		t.Errorf("server POST /inventories was called despite server_available=false")
	}
	if !clientImportCalled || !clientCommitCalled {
		t.Errorf("expected client import (%v) and drop-off commit (%v)", clientImportCalled, clientCommitCalled)
	}
}
