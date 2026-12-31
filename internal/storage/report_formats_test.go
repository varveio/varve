// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/swath/report"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

func TestReportFormatsCatalogExcludesVersionsAndFlagsPolicy(t *testing.T) {
	formats := ReportFormats()
	if len(formats) == 0 {
		t.Fatal("ReportFormats returned empty list")
	}

	byName := make(map[string]ReportFormat, len(formats))
	for _, f := range formats {
		byName[f.Name] = f
		for _, opt := range f.Options {
			if opt.Name == "all_versions" {
				t.Errorf("%s exposed all_versions option", f.Name)
			}
		}
	}

	for _, tc := range []struct {
		name            string
		targetProtocol  string
		serverSupported bool
		availNoTool     bool
		availWithDuckDB bool
		settable        []string
		clientOnly      []string
	}{
		{
			name: "s3-inventory", targetProtocol: "s3", serverSupported: true,
			availNoTool: true, availWithDuckDB: true,
			settable:   []string{"anonymous", "mode", "s3_dualstack", "s3_fips", "s3_path_style", "s3_region", "s3_requester_pays"},
			clientOnly: []string{"ca_bundle", "duckdb", "endpoint_url", "no_verify_ssl", "s3_credentials_file", "s3_profile", "seed_from"},
		},
		{
			name: "s3-metadata", targetProtocol: "s3", serverSupported: true,
			availNoTool: false, availWithDuckDB: true,
			settable:   []string{"s3_region", "snapshot"},
			clientOnly: []string{"duckdb", "s3_credentials_file", "s3_profile", "seed_from"},
		},
		{
			name: "gcs-insights", targetProtocol: "gcs", serverSupported: true,
			availNoTool: true, availWithDuckDB: true,
			settable:   []string{"bigquery_billing_project", "bucket", "location", "max_bytes_billed"},
			clientOnly: []string{"bigquery_endpoint_url", "ca_bundle", "duckdb", "gcs_credentials_file", "no_verify_ssl", "staging"},
		},
		{
			name: "gcs-inventory", targetProtocol: "gcs", serverSupported: true,
			availNoTool: true, availWithDuckDB: true,
			settable:   []string{"anonymous", "gcs_billing_project", "mode"},
			clientOnly: []string{"ca_bundle", "duckdb", "endpoint_url", "gcs_credentials_file", "no_verify_ssl", "seed_from"},
		},
		{
			name: "hdfs-fsimage", targetProtocol: "hdfs", serverSupported: false,
			availNoTool: false, availWithDuckDB: false,
			clientOnly: []string{"hdfs_nameservice", "hdfs_version_file"},
		},
		{
			name: "listing", targetProtocol: "", serverSupported: false,
			availNoTool: false, availWithDuckDB: false,
			clientOnly: []string{"duckdb", "listed_at", "mode", "partial", "source_uri"},
		},
	} {
		f, ok := byName[tc.name]
		if !ok {
			t.Fatalf("missing format %q", tc.name)
		}
		if f.TargetProtocol != tc.targetProtocol {
			t.Errorf("%s: TargetProtocol = %q, want %q", tc.name, f.TargetProtocol, tc.targetProtocol)
		}
		if f.ServerSupported != tc.serverSupported {
			t.Errorf("%s: ServerSupported = %t, want %t", tc.name, f.ServerSupported, tc.serverSupported)
		}
		if got := f.ServerAvailable(nil); got != tc.availNoTool {
			t.Errorf("%s: ServerAvailable(nil) = %t, want %t", tc.name, got, tc.availNoTool)
		}
		withDuckDB := func(name string) bool { return name == "duckdb" }
		if got := f.ServerAvailable(withDuckDB); got != tc.availWithDuckDB {
			t.Errorf("%s: ServerAvailable(duckdb) = %t, want %t", tc.name, got, tc.availWithDuckDB)
		}
		for _, optName := range tc.settable {
			opt, ok := f.Option(optName)
			if !ok || !opt.ServerSettable {
				t.Errorf("%s: option %s found=%t ServerSettable=%t, want true", tc.name, optName, ok, opt.ServerSettable)
			}
		}
		for _, optName := range tc.clientOnly {
			opt, ok := f.Option(optName)
			if !ok || opt.ServerSettable {
				t.Errorf("%s: option %s found=%t ServerSettable=%t, want false", tc.name, optName, ok, opt.ServerSettable)
			}
		}
	}

	wantDerived := map[string]bool{
		"gcs-insights.bucket":           true,
		"hdfs-fsimage.hdfs_nameservice": true,
		"listing.source_uri":            true,
	}
	for _, f := range formats {
		for _, opt := range f.Options {
			key := f.Name + "." + opt.Name
			if opt.DerivedFromStorage != wantDerived[key] {
				t.Errorf("%s: DerivedFromStorage = %t, want %t", key, opt.DerivedFromStorage, wantDerived[key])
			}
		}
	}
}

// TestReportFormatServerSettableMatchesSwathPolicy checks every option of
// every catalog format against Swath's zero-value fail-closed ValidationPolicy
// so ServerSettable metadata never drifts from Swath enforcement.
func TestReportFormatServerSettableMatchesSwathPolicy(t *testing.T) {
	sampleSources := map[string]string{
		"s3-inventory":  "s3://inv-bucket/2026/manifest.json",
		"s3-metadata":   "s3://archive-bucket",
		"gcs-insights":  "bq://my-project.insights_ds",
		"gcs-inventory": "gs://inv-bucket/2026/report_manifest.json",
		"hdfs-fsimage":  "/tmp/fsimage_00001",
		"listing":       "/tmp/listing.parquet",
	}
	sampleValues := map[string]string{
		"anonymous":                "true",
		"bigquery_billing_project": "billing-proj",
		"bigquery_endpoint_url":    "https://endpoint.example.com/bigquery/v2/",
		"bucket":                   "target-bucket",
		"ca_bundle":                "/tmp/ca.pem",
		"duckdb":                   "/usr/bin/duckdb",
		"endpoint_url":             "https://endpoint.example.com/",
		"gcs_billing_project":      "billing-proj",
		"gcs_credentials_file":     "/tmp/creds.json",
		"hdfs_nameservice":         "prod-ns",
		"hdfs_version_file":        "/tmp/VERSION",
		"listed_at":                "2026-11-20T00:00:00Z",
		"location":                 "US",
		"max_bytes_billed":         "10GiB",
		"mode":                     "stream",
		"partial":                  "true",
		"s3_credentials_file":      "/tmp/credentials",
		"s3_profile":               "prod",
		"s3_region":                "us-east-1",
		"seed_from":                "/tmp/seed",
		"snapshot":                 "123456789",
		"source_uri":               "https://example.org/pub/",
		"staging":                  "gs://stage-bucket/prefix",
	}

	for _, f := range ReportFormats() {
		src, ok := sampleSources[f.Name]
		if !ok {
			t.Fatalf("add sample source for new report format %q", f.Name)
		}
		// Build minimal required options for this format.
		baseOpts := map[string]string{}
		for _, opt := range f.Options {
			if opt.Required {
				val, ok := sampleValues[opt.Name]
				if !ok {
					t.Fatalf("add sample value for required option %s.%s", f.Name, opt.Name)
				}
				baseOpts[opt.Name] = val
			}
		}

		for _, opt := range f.Options {
			val, ok := sampleValues[opt.Name]
			if !ok {
				if opt.Type == source.OptionBool {
					val = "true"
				} else if opt.Type == source.OptionEnum && len(opt.Values) > 0 {
					val = opt.Values[0]
				} else {
					t.Fatalf("add sample value for option %s.%s", f.Name, opt.Name)
				}
			}
			opts := map[string]string{}
			for k, v := range baseOpts {
				opts[k] = v
			}
			opts[opt.Name] = val

			// For local-only formats, test policy against options with a synthetic
			// probe: if local-only, AllowLocal would also allow ClassLocal options,
			// so skip local-only source check by asserting ServerSettable only for
			// remote-capable formats against zero-value ValidationPolicy{}.
			if !f.ServerSupported {
				continue
			}
			_, err := report.Validate(f.Name, src, opts, report.ValidationPolicy{})
			accepted := err == nil
			if accepted != opt.ServerSettable {
				t.Errorf("%s.%s: report.Validate accepted=%t (err=%v), ServerSettable=%t", f.Name, opt.Name, accepted, err, opt.ServerSettable)
			}
		}
	}
}

// TestReportOptionsReadInTheOneGrammar checks that an option that is a size or
// a time is read as a flag's SIZE or TIME is, and passed on as whole bytes or an
// RFC 3339 time.
func TestReportOptionsReadInTheOneGrammar(t *testing.T) {
	for _, tc := range []struct{ option, value, want, refused string }{
		{option: "max_bytes_billed", value: "20GiB", want: "21474836480"},
		{option: "max_bytes_billed", value: "1.2 TiB", want: "1319413953331"},
		{option: "max_bytes_billed", value: "1P", want: "1125899906842624"},
		{option: "max_bytes_billed", value: "1eb", want: "1000000000000000000"},
		{option: "max_bytes_billed", value: "1.1K", want: "1126"},
		{option: "max_bytes_billed", value: "10737418240", want: "10737418240"},
		{option: "max_bytes_billed", value: ".5G", refused: "option max_bytes_billed: want a number and a unit, as 10GiB, 500M or 1.5TB"},
		{option: "max_bytes_billed", value: " 10GiB", refused: "option max_bytes_billed: want a number and a unit, as 10GiB, 500M or 1.5TB"},
		{option: "max_bytes_billed", value: "10  GiB", refused: "option max_bytes_billed: want a number and a unit, as 10GiB, 500M or 1.5TB"},
		{option: "max_bytes_billed", value: "8EiB", refused: "option max_bytes_billed: too large; a size is at most 9223372036854775807 bytes, just under 8 EiB"},
		{option: "max_bytes_billed", value: "0.5", refused: "option max_bytes_billed: want a positive byte size, such as 20GiB"},
		{option: "max_bytes_billed", value: "", refused: "option max_bytes_billed: empty: leave the option out for its default"},
		{option: "listed_at", value: "2026-12-01", want: "2026-12-01T00:00:00Z"},
		{option: "listed_at", value: "2026-12-01t09:30:00.5+02:00", want: "2026-12-01T07:30:00.5Z"},
		{option: "listed_at", value: "2026-12-01 09:30 UTC", want: "2026-12-01T09:30:00Z"},
		{option: "listed_at", value: "2026-02-29", refused: "option listed_at: no such day"},
		{option: "listed_at", value: "2026-12-01T09:30:00,5Z", refused: "option listed_at: want a day in UTC as 2026-01-31, a minute as \"2026-01-31 09:00 UTC\", an RFC 3339 time as 2026-01-31T09:00:00Z, now or now-90d"},
		{option: "listed_at", value: "7d", refused: "option listed_at: want a day in UTC as 2026-01-31, a minute as \"2026-01-31 09:00 UTC\", an RFC 3339 time as 2026-01-31T09:00:00Z, now or now-90d"},
	} {
		format, location, options := "gcs-insights", "bq://proj.dataset", map[string]string{"bucket": "lake"}
		if tc.option == "listed_at" {
			format, location, options = "listing", "/tmp/listing.parquet", map[string]string{"source_uri": "https://example.org/pub/"}
		}
		options[tc.option] = tc.value
		validated, err := ValidateReportRequest(format, location, options, report.ValidationPolicy{AllowLocal: true}, "report.")
		if tc.refused != "" {
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.Error() != tc.refused || refused.Details()["field"] != "report.options."+tc.option {
				t.Errorf("%s=%q: %v, want %s", tc.option, tc.value, err, tc.refused)
			}
			continue
		}
		if err != nil || validated.Options[tc.option] != tc.want {
			t.Errorf("%s=%q is passed on as %q, %v; want %q", tc.option, tc.value, validated.Options[tc.option], err, tc.want)
		}
		if options[tc.option] != tc.value {
			t.Errorf("%s=%q was changed in the caller's options", tc.option, tc.value)
		}
	}

	options := map[string]string{"source_uri": "https://example.org/pub/", "listed_at": "now-1w"}
	validated, err := ValidateReportRequest("listing", "/tmp/listing.parquet", options, report.ValidationPolicy{AllowLocal: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	if at, err := time.Parse(time.RFC3339, validated.Options["listed_at"]); err != nil || time.Since(at).Round(time.Hour) != 7*24*time.Hour {
		t.Errorf("listed_at=now-1w is passed on as %q, %v", validated.Options["listed_at"], err)
	}
}

// TestEveryQuantityOptionIsRead fails when a report format gains an option that
// by its description is a size, a duration or a time and that Varve would pass
// on in another tool's spelling.
func TestEveryQuantityOptionIsRead(t *testing.T) {
	quantity := regexp.MustCompile(`(?i)\b(bytes|size|sizes|duration|seconds|minutes|hours|days|when|time|times|date|rfc)\b`)
	seen := 0
	for _, format := range ReportFormats() {
		for _, option := range format.Options {
			if !quantity.MatchString(option.Name+" "+option.Label+" "+option.Help) && !quantity.MatchString(strings.ReplaceAll(option.Name, "_", " ")) {
				continue
			}
			if _, read := quantityOptions[option.Name]; read {
				seen++
			} else if option.Type != source.OptionEnum && option.Type != source.OptionBool {
				t.Errorf("%s.%s (%s) is in no grammar of Varve's", format.Name, option.Name, option.Help)
			}
		}
	}
	if seen != len(quantityOptions) {
		t.Errorf("%d options are read as quantities, want %d", seen, len(quantityOptions))
	}
}

func TestReportTargetCompatibilityAndImpliedOptions(t *testing.T) {
	s3Target := ReportTargetForBucket(BucketRecord{Provider: BucketProviderS3, Name: "archive"})
	gcsTarget := ReportTargetForBucket(BucketRecord{Provider: BucketProviderGCS, Name: "lake"})
	azureTarget := ReportTargetForBucket(BucketRecord{Provider: BucketProviderAzure, Name: "blobs"})
	hdfsTarget := ReportTargetForFilesystem(FilesystemRecord{Remote: &RemoteFilesystemBinding{Protocol: "hdfs", URI: "hdfs://prod-ns"}})
	extTarget := ReportTargetForFilesystem(FilesystemRecord{Remote: &RemoteFilesystemBinding{Protocol: ExternalFilesystemProtocolName, URI: "https://example.org/pub/"}})
	localTarget := ReportTargetForFilesystem(FilesystemRecord{})

	for _, tc := range []struct {
		format  string
		target  ReportTarget
		wantOK  bool
		implied map[string]string
	}{
		{"s3-inventory", s3Target, true, nil},
		{"s3-inventory", gcsTarget, false, nil},
		{"s3-inventory", azureTarget, false, nil},
		{"s3-inventory", localTarget, false, nil},
		{"s3-metadata", s3Target, true, nil},
		{"s3-metadata", gcsTarget, false, nil},
		{"gcs-insights", gcsTarget, true, map[string]string{"bucket": "lake"}},
		{"gcs-insights", s3Target, false, nil},
		{"gcs-inventory", gcsTarget, true, nil},
		{"hdfs-fsimage", hdfsTarget, true, map[string]string{"hdfs_nameservice": "prod-ns"}},
		{"hdfs-fsimage", localTarget, false, nil},
		{"hdfs-fsimage", extTarget, false, nil},
		{"listing", extTarget, true, map[string]string{"source_uri": "https://example.org/pub/"}},
		{"listing", hdfsTarget, false, nil},
		{"listing", localTarget, false, nil},
	} {
		f, _ := LookupReportFormat(tc.format)
		err := CheckReportTarget(f, tc.target, "report.format")
		if (err == nil) != tc.wantOK {
			t.Errorf("%s on %+v: err = %v, wantOK = %t", tc.format, tc.target, err, tc.wantOK)
			continue
		}
		if !tc.wantOK {
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
				t.Errorf("%s mismatch: got %v, want INVALID_REQUEST", tc.format, err)
			}
			continue
		}
		resolved, err := ResolveImpliedReportOptions(f, tc.target, nil, func(k string) string { return "report.options." + k })
		if err != nil {
			t.Fatalf("%s implied options: %v", tc.format, err)
		}
		for k, want := range tc.implied {
			if resolved[k] != want {
				t.Errorf("%s implied %s = %q, want %q", tc.format, k, resolved[k], want)
			}
			if _, err := ResolveImpliedReportOptions(f, tc.target, map[string]string{k: want}, func(name string) string { return "report.options." + name }); err != nil {
				t.Errorf("%s matching %s rejected: %v", tc.format, k, err)
			}
			if _, err := ResolveImpliedReportOptions(f, tc.target, map[string]string{k: want + "-other"}, func(name string) string { return "report.options." + name }); err == nil {
				t.Errorf("%s conflicting %s accepted", tc.format, k)
			}
		}
	}
}

func TestReportLocationAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name      string
		placement Placement
		format    string
		location  string
		wantAllow bool
	}{
		{"own client allows s3-inventory", Placement{OwnClient: true}, "s3-inventory", "s3://any/manifest.json", true},
		{"own client allows bq", Placement{OwnClient: true}, "gcs-insights", "bq://any-proj.any_ds", true},
		{"zero placement fails closed", Placement{}, "s3-inventory", "s3://inv/manifest.json", false},
		{"empty allow-import-from refuses s3-inventory", Placement{ClientsRead: true}, "s3-inventory", "s3://inv/manifest.json", false},
		{"empty allow-import-from refuses bq", Placement{ClientsRead: true}, "gcs-insights", "bq://my-proj.insights", false},

		// Manifest-based formats (s3-inventory, gcs-inventory) require whole-bucket --allow-import-from.
		{"s3-inventory whole bucket allows nested manifest", Placement{ClientsRead: true, ImportFrom: "s3://inv"}, "s3-inventory", "s3://inv/logs/2026/manifest.json", true},
		{"s3-inventory whole bucket with trailing slash allows nested manifest", Placement{ClientsRead: true, ImportFrom: "s3://inv/"}, "s3-inventory", "s3://inv/logs/2026/manifest.json", true},
		{"s3-inventory sub-bucket prefix refused", Placement{ClientsRead: true, ImportFrom: "s3://inv/team-a/"}, "s3-inventory", "s3://inv/team-a/2026/manifest.json", false},
		{"s3-inventory different bucket refused", Placement{ClientsRead: true, ImportFrom: "s3://other"}, "s3-inventory", "s3://inv/logs/2026/manifest.json", false},
		{"gcs-inventory whole bucket allows nested manifest", Placement{ClientsRead: true, ImportFrom: "gs://reports"}, "gcs-inventory", "gs://reports/daily/report_manifest.json", true},
		{"gcs-inventory sub-bucket prefix refused", Placement{ClientsRead: true, ImportFrom: "gs://reports/daily"}, "gcs-inventory", "gs://reports/daily/report_manifest.json", false},

		// s3-metadata requires matching s3://BUCKET.
		{"s3-metadata bucket root matches whole bucket", Placement{ClientsRead: true, ImportFrom: "s3://inv"}, "s3-metadata", "s3://inv", true},
		{"s3-metadata bucket root refused under subpath", Placement{ClientsRead: true, ImportFrom: "s3://inv/sub"}, "s3-metadata", "s3://inv", false},

		// gcs-insights allows exact bq://PROJECT.DATASET or project-wide bq://PROJECT.
		{"bq exact dataset match", Placement{ClientsRead: true, ImportFrom: "bq://my-proj.insights_ds"}, "gcs-insights", "bq://my-proj.insights_ds", true},
		{"bq other dataset refused", Placement{ClientsRead: true, ImportFrom: "bq://my-proj.insights_ds"}, "gcs-insights", "bq://my-proj.other_ds", false},
		{"bq project prefix allows dataset", Placement{ClientsRead: true, ImportFrom: "bq://my-proj"}, "gcs-insights", "bq://my-proj.insights_ds", true},
		{"bq other project refused", Placement{ClientsRead: true, ImportFrom: "bq://my-proj"}, "gcs-insights", "bq://other-proj.insights_ds", false},
		{"bq domain project prefix allows dataset", Placement{ClientsRead: true, ImportFrom: "bq://example.com:logs"}, "gcs-insights", "bq://example.com:logs.insights_ds", true},
		{"bq domain project exact dataset match", Placement{ClientsRead: true, ImportFrom: "bq://example.com:logs.insights_ds"}, "gcs-insights", "bq://example.com:logs.insights_ds", true},
	} {
		err := tc.placement.checkReportLocation(tc.format, tc.location)
		if (err == nil) != tc.wantAllow {
			t.Errorf("%s: err = %v, wantAllow = %t", tc.name, err, tc.wantAllow)
		}
		if err != nil {
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["reason"] != ReasonLocationNotAllowed {
				t.Errorf("%s: unexpected error %v", tc.name, err)
			}
		}
	}

	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"s3://inv", true},
		{"gs://inv/a", true},
		{"az://acct/cont", true},
		{"bq://my-proj", true},
		{"bq://my-proj.ds_1", true},
		{"bq://example.com:logs", true},
		{"bq://example.com:logs.ds_1", true},
		{"bq://", false},
		{"bq://my-proj/ds", false},
		{"bq://my-proj.ds?x=1", false},
		{"/local/path", false},
	} {
		if got := ValidImportFromPrefix(tc.raw); got != tc.want {
			t.Errorf("ValidImportFromPrefix(%q) = %t, want %t", tc.raw, got, tc.want)
		}
	}
}

type reportCreateStoreStub struct {
	InventoryListStore
	mu           sync.Mutex
	buckets      map[extid.Payload]BucketRecord
	active       *InventoryRecord
	loseInsertTo *InventoryRecord
	inserted     []PendingInventory
}

func (s *reportCreateStoreStub) GetBucketByID(_ context.Context, id extid.Payload) (BucketRecord, error) {
	b, ok := s.buckets[id]
	if !ok {
		return BucketRecord{}, ErrBucketNotFound
	}
	return b, nil
}

func (s *reportCreateStoreStub) InventoryListingBinding(_ context.Context, id extid.StorageID) (RefreshBinding, error) {
	b, ok := s.buckets[id.Payload]
	if !ok {
		return RefreshBinding{}, ErrStorageNotFound
	}
	return RefreshBinding{
		kind:   RefreshBindingBucket,
		bucket: BucketRefreshBinding{Provider: b.Provider, Namespace: b.Namespace, Name: b.Name, Options: b.Options, Anonymous: b.Anonymous},
	}, nil
}

func (s *reportCreateStoreStub) InventoryAttachmentBinding(ctx context.Context, id extid.StorageID) (RefreshBinding, error) {
	return s.InventoryListingBinding(ctx, id)
}

func (s *reportCreateStoreStub) ActiveInventory(_ context.Context, _ extid.StorageID) (InventoryRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return InventoryRecord{}, false, nil
	}
	return *s.active, true, nil
}

func (s *reportCreateStoreStub) InsertPendingInventory(_ context.Context, row PendingInventory) (InventoryRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loseInsertTo != nil {
		winner := *s.loseInsertTo
		s.active = &winner
		s.loseInsertTo = nil
		return winner, false, nil
	}
	s.inserted = append(s.inserted, row)
	rec := InventoryRecord{
		ID:               row.ID,
		StorageID:        row.StorageID,
		Ownership:        InventoryManaged,
		Origin:           OriginServer,
		Status:           InventoryPending,
		Anonymous:        row.Anonymous,
		ReportFormat:     row.ReportFormat,
		ReportRequestKey: row.ReportRequestKey,
		CreatedAt:        row.RequestedAt,
	}
	s.active = &rec
	return rec, true, nil
}

func (s *reportCreateStoreStub) MarkInventoryStarting(context.Context, extid.Payload, int64) (bool, error) {
	return false, nil
}

func (s *reportCreateStoreStub) ListingAttemptState(context.Context, extid.Payload, int64) (ListingAttemptState, error) {
	return ListingAttemptState{Status: InventoryCompleted}, nil
}

type reportSupportStub struct {
	placement     Placement
	clientBuckets map[string]extid.Payload
}

func (s reportSupportStub) CheckReachableRecord(context.Context, FilesystemRecord) (ReachableRoot, error) {
	return ReachableRoot{}, nil
}

func (s reportSupportStub) Placement() Placement { return s.placement }

func (s reportSupportStub) CheckListingRead(_ context.Context, location string) error {
	for prefix, id := range s.clientBuckets {
		if strings.HasPrefix(location, prefix) {
			return &ClientBucketError{Bucket: id}
		}
	}
	return nil
}

type noopRunnerStub struct {
	ListingRunner
	carried bool
}

func (r noopRunnerStub) Hold(extid.StorageID, extid.Payload) (ListingProcess, error) {
	return noopProcessStub{}, nil
}

func (r noopRunnerStub) Inspect(context.Context, extid.StorageID, extid.Payload) (ListingInspection, error) {
	return carriedInspectionStub{carried: r.carried}, nil
}

type carriedInspectionStub struct {
	ListingInspection
	carried bool
}

func (c carriedInspectionStub) Carried() (bool, error) { return c.carried, nil }
func (carriedInspectionStub) Close() error             { return nil }

type noopProcessStub struct{ ListingProcess }

func (noopProcessStub) Run(context.Context, ListingTarget, int64) error { return nil }
func (noopProcessStub) Release() error                                  { return nil }
func (noopProcessStub) Abandon() error                                  { return nil }
func (noopProcessStub) Outcome(int64) *ListingOutcome                   { return &ListingOutcome{} }
func (noopProcessStub) ReachedEnd() bool                                { return false }
func (noopProcessStub) ReadListing(context.Context, RefreshBinding, func()) (ImportedListing, error) {
	return ImportedListing{}, ErrNotAListing
}

func newReportTestFixture(t *testing.T, active, loseTo *InventoryRecord, placement Placement, toolOK bool) (*InventoryLister, *reportCreateStoreStub, extid.StorageID, extid.StorageID, extid.StorageID) {
	t.Helper()
	s3Payload := extid.Payload{1}
	gcsPayload := extid.Payload{2}
	clientPayload := extid.Payload{3}
	store := &reportCreateStoreStub{
		buckets: map[extid.Payload]BucketRecord{
			s3Payload:     {ID: s3Payload, Provider: BucketProviderS3, Name: "archive", Reader: ReaderServer},
			gcsPayload:    {ID: gcsPayload, Provider: BucketProviderGCS, Name: "lake", Reader: ReaderServer},
			clientPayload: {ID: clientPayload, Provider: BucketProviderS3, Name: "private", Reader: ReaderClient},
		},
		active:       active,
		loseInsertTo: loseTo,
	}
	support := reportSupportStub{
		placement:     placement,
		clientBuckets: map[string]extid.Payload{"s3://private/": clientPayload},
	}
	lister := NewInventoryLister(store, support, nil, noopRunnerStub{carried: true}, OwnHome{}, false).
		CheckingTools(func(name string) bool { return toolOK && name == "duckdb" })
	t.Cleanup(func() { _ = lister.Close(context.Background()) })
	return lister, store,
		extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: s3Payload}},
		extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: gcsPayload}},
		extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: clientPayload}}
}

func TestCreateInventoryReportConcurrency(t *testing.T) {
	s3ID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	gcsID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}

	pinnedLoc := "s3://inv/archive/2026/manifest.json"
	pinnedKey := ReportRequestKey("s3-inventory", pinnedLoc, map[string]string{"s3_region": "us-east-1"})
	otherPinnedKey := ReportRequestKey("s3-inventory", "s3://inv/archive/2025/manifest.json", nil)

	activeLive := &InventoryRecord{ID: extid.Payload{9, 1}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning}
	activePinned := &InventoryRecord{ID: extid.Payload{9, 2}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "s3-inventory", ReportRequestKey: pinnedKey}
	activeOtherPinned := &InventoryRecord{ID: extid.Payload{9, 4}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "s3-inventory", ReportRequestKey: otherPinnedKey}
	activeUnpinned := &InventoryRecord{ID: extid.Payload{9, 3}, StorageID: gcsID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "gcs-insights"}

	s3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_region": "us-east-1"}}}
	otherS3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "s3://inv/archive/2025/manifest.json"}}
	gcsReq := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "gcs-insights", Location: "bq://proj.insights"}}

	for _, tc := range []struct {
		name     string
		id       extid.StorageID
		active   *InventoryRecord
		loseTo   *InventoryRecord
		req      InventoryCreateRequest
		wantJoin bool
		wantCode apierr.Code
	}{
		{"active live + incoming live -> join", s3ID, activeLive, nil, InventoryCreateRequest{}, true, ""},
		{"active live + incoming report -> 409", s3ID, activeLive, nil, s3Req, false, apierr.CodeInventoryInProgress},
		{"active report + incoming live -> 409", s3ID, activePinned, nil, InventoryCreateRequest{}, false, apierr.CodeInventoryInProgress},
		{"active pinned + same pinned -> join", s3ID, activePinned, nil, s3Req, true, ""},
		{"active pinned + different pinned -> 409", s3ID, activePinned, nil, otherS3Req, false, apierr.CodeInventoryInProgress},
		{"active unpinned + same unpinned -> 409", gcsID, activeUnpinned, nil, gcsReq, false, apierr.CodeInventoryInProgress},
		{"losing insert: live loses to live -> join", s3ID, nil, activeLive, InventoryCreateRequest{}, true, ""},
		{"losing insert: live loses to report -> 409", s3ID, nil, activePinned, InventoryCreateRequest{}, false, apierr.CodeInventoryInProgress},
		{"losing insert: report loses to live -> 409", s3ID, nil, activeLive, s3Req, false, apierr.CodeInventoryInProgress},
		{"losing insert: pinned loses to same pinned -> join", s3ID, nil, activePinned, s3Req, true, ""},
		{"losing insert: pinned loses to different pinned -> 409", s3ID, nil, activeOtherPinned, s3Req, false, apierr.CodeInventoryInProgress},
		{"losing insert: unpinned loses to unpinned -> 409", gcsID, nil, activeUnpinned, gcsReq, false, apierr.CodeInventoryInProgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lister, _, _, _, _ := newReportTestFixture(t, tc.active, tc.loseTo, Placement{OwnClient: true}, true)
			got, created, err := lister.Create(context.Background(), tc.id, tc.req)
			if tc.wantCode != "" {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != tc.wantCode {
					t.Fatalf("got (%+v, %t, %v), want code %s", got, created, err, tc.wantCode)
				}
				return
			}
			if err != nil || created != !tc.wantJoin {
				t.Fatalf("got (%+v, created=%t, err=%v), want join=%t", got, created, err, tc.wantJoin)
			}
		})
	}
}

func TestCreateInventoryReportPendingRows(t *testing.T) {
	pinnedLoc := "s3://inv/archive/2026/manifest.json"
	pinnedKey := ReportRequestKey("s3-inventory", pinnedLoc, map[string]string{"s3_region": "us-east-1"})
	s3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_region": "us-east-1"}}}
	gcsReq := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "gcs-insights", Location: "bq://proj.insights"}}

	lister, store, s3ID, _, _ := newReportTestFixture(t, nil, nil, Placement{OwnClient: true}, true)
	rec, created, err := lister.Create(context.Background(), s3ID, s3Req)
	if err != nil || !created || rec.ReportFormat != "s3-inventory" || rec.ReportRequestKey != pinnedKey {
		t.Fatalf("pinned create = (%+v, %t, %v)", rec, created, err)
	}
	if len(store.inserted) != 1 || store.inserted[0].ReportFormat != "s3-inventory" || store.inserted[0].ReportRequestKey != pinnedKey {
		t.Fatalf("inserted = %+v", store.inserted)
	}

	lister2, store2, _, gcsID, _ := newReportTestFixture(t, nil, nil, Placement{OwnClient: true}, true)
	rec2, created2, err := lister2.Create(context.Background(), gcsID, gcsReq)
	if err != nil || !created2 || rec2.ReportFormat != "gcs-insights" || rec2.ReportRequestKey != "" {
		t.Fatalf("unpinned create = (%+v, %t, %v)", rec2, created2, err)
	}
	if len(store2.inserted) != 1 || store2.inserted[0].ReportFormat != "gcs-insights" || store2.inserted[0].ReportRequestKey != "" {
		t.Fatalf("inserted2 = %+v", store2.inserted)
	}
}

func TestCreateInventoryReportServerRefusals(t *testing.T) {
	s3ID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	gcsID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	clientBucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{3}}}

	pinnedLoc := "s3://inv/archive/2026/manifest.json"
	s3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_region": "us-east-1"}}}

	for _, tc := range []struct {
		name      string
		id        extid.StorageID
		placement Placement
		toolOK    bool
		req       InventoryCreateRequest
		wantCode  apierr.Code
	}{
		{"anonymous + report mutually exclusive", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{AnonymousGiven: true, Anonymous: true, Report: s3Req.Report}, apierr.CodeInvalidRequest},
		{"local-only format refused", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "hdfs-fsimage", Location: "/tmp/fsimage"}}, apierr.CodeInvalidRequest},
		{"local path refused under fail-closed policy", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "/tmp/manifest.json"}}, apierr.CodeInvalidRequest},
		{"endpoint_url refused under fail-closed policy", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"endpoint_url": "https://evil.test"}}}, apierr.CodeInvalidRequest},
		{"s3_profile refused under fail-closed policy", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_profile": "prod"}}}, apierr.CodeInvalidRequest},
		{"staging refused under fail-closed policy", gcsID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "gcs-insights", Location: "bq://proj.insights", Options: map[string]string{"staging": "gs://stage/tmp"}}}, apierr.CodeInvalidRequest},
		{"all_versions refused", s3ID, Placement{OwnClient: true}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"all_versions": "true"}}}, apierr.CodeInvalidRequest},
		{"client reader target bucket refused", clientBucketID, Placement{ClientsRead: true, ImportFrom: "s3://inv"}, true, s3Req, apierr.CodeInvalidRequest},
		{"report location inside client bucket refused", s3ID, Placement{ClientsRead: true, ImportFrom: "s3://private"}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "s3://private/manifest.json"}}, apierr.CodeInvalidRequest},
		{"report location outside allow-import-from refused", s3ID, Placement{ClientsRead: true, ImportFrom: "s3://other"}, true, s3Req, apierr.CodeInvalidRequest},
		{"manifest sub-bucket allow-import-from refused", s3ID, Placement{ClientsRead: true, ImportFrom: "s3://inv/archive/"}, true, s3Req, apierr.CodeInvalidRequest},
		{"s3-metadata without duckdb returns UNAVAILABLE", s3ID, Placement{OwnClient: true}, false, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-metadata", Location: "s3://archive"}}, apierr.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lister, store, _, _, _ := newReportTestFixture(t, nil, nil, tc.placement, tc.toolOK)
			_, created, err := lister.Create(context.Background(), tc.id, tc.req)
			var failure *apierr.Error
			if created || !errors.As(err, &failure) || failure.Code() != tc.wantCode {
				t.Fatalf("got (created=%t, err=%v), want %s", created, err, tc.wantCode)
			}
			if len(store.inserted) != 0 {
				t.Fatalf("refused request inserted pending row: %+v", store.inserted)
			}
		})
	}
}

func TestManagedReportSettlementAndNonResumability(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	reportedAt := now.Add(-1 * time.Hour)
	size := int64(42)
	validListing := func() ImportedListing {
		return ImportedListing{
			OfStorage:         true,
			Whole:             true,
			Full:              true,
			StorageMatch:      InventoryMatchedByName,
			ListingStartedAt:  &reportedAt,
			ListingFinishedAt: &reportedAt,
			Provenance:        ProvenanceStoreReport,
			TimeBasis:         TimeBasisReport,
			ReportFormat:      "s3-inventory",
			FileCount:         2,
			SizeBytes:         &size,
			ManifestSHA256:    strings.Repeat("a", 64),
		}
	}

	// 1. Valid report completes with 48h lag and preserved ReportFormat.
	listing := validListing()
	status, res, failure := listingEnd(InventoryRecord{ReportFormat: "s3-inventory"}, listingStop{
		listing:    &listing,
		reachedEnd: true,
		outcome:    &ListingOutcome{},
	}, now)
	if status != InventoryCompleted || failure != nil || res == nil {
		t.Fatalf("listingEnd = (%s, %+v, %+v)", status, res, failure)
	}
	if res.ReportFormat != "s3-inventory" || !res.FromReport() {
		t.Fatalf("result report format = %q, want s3-inventory", res.ReportFormat)
	}
	if res.ListingStartedAt == nil || !res.ListingStartedAt.Equal(res.ListingFinishedAt) {
		t.Fatalf("report times = (%v, %v), want equal", res.ListingStartedAt, res.ListingFinishedAt)
	}
	if wantLag := reportedAt.Add(-48 * time.Hour); !res.CurrentThrough().Equal(wantLag) {
		t.Fatalf("CurrentThrough = %v, want %v", res.CurrentThrough(), wantLag)
	}

	// 2. Future-dated report (>5m ahead), mismatched format, and non-report provenance all fail settlement.
	futureTime := now.Add(futureAllowance + time.Minute)
	for _, tc := range []struct {
		name   string
		mutate func(*ImportedListing)
	}{
		{"future reported_at fails settlement", func(l *ImportedListing) { l.ListingStartedAt = &futureTime; l.ListingFinishedAt = &futureTime }},
		{"future published_at fails settlement", func(l *ImportedListing) { l.PublishedAt = &futureTime }},
		{"mismatched report format fails settlement", func(l *ImportedListing) { l.ReportFormat = "s3-metadata" }},
		{"non-report time basis fails settlement", func(l *ImportedListing) { l.TimeBasis = TimeBasisStated }},
		{"external provenance fails settlement", func(l *ImportedListing) { l.Provenance = ProvenanceExternal; l.ReportFormat = "" }},
		{"listing provenance on report job fails settlement", func(l *ImportedListing) {
			l.Provenance = ProvenanceListing
			l.TimeBasis = TimeBasisListing
			l.ReportFormat = ""
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := validListing()
			tc.mutate(&bad)
			gotStatus, gotRes, gotErr := listingEnd(InventoryRecord{ReportFormat: "s3-inventory"}, listingStop{
				listing:    &bad,
				reachedEnd: true,
				outcome:    &ListingOutcome{},
			}, now)
			if gotStatus != InventoryFailed || gotRes != nil || gotErr == nil {
				t.Fatalf("got (%s, %+v, %+v), want InventoryFailed", gotStatus, gotRes, gotErr)
			}
		})
	}

	// 3. Non-resumability: Resume refuses interrupted managed report conversions.
	store := &resumeReportStoreStub{
		record: InventoryRecord{
			ID:           extid.Payload{5},
			StorageID:    extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}},
			Ownership:    InventoryManaged,
			Origin:       OriginServer,
			Status:       InventoryInterrupted,
			ReportFormat: "s3-inventory",
		},
	}
	lister := NewInventoryLister(store, nil, nil, nil, OwnHome{}, false)
	defer func() { _ = lister.Close(context.Background()) }()
	_, err := lister.Resume(context.Background(), store.record.ID)
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInventoryNotResumable || apiErr.Details()["reason"] != "report_conversion" {
		t.Fatalf("Resume on interrupted report = %v, want INVENTORY_NOT_RESUMABLE (report_conversion)", err)
	}

	// 4. ReportRequestKey is canonical across option orderings.
	if key1, key2 := ReportRequestKey("s3-inventory", "s3://b/m.json", map[string]string{"a": "1", "b": "2"}), ReportRequestKey("s3-inventory", "s3://b/m.json", map[string]string{"b": "2", "a": "1"}); key1 != key2 || len(key1) != 64 {
		t.Fatalf("ReportRequestKey not canonical: %q vs %q", key1, key2)
	}
}

type resumeReportStoreStub struct {
	InventoryListStore
	record InventoryRecord
}

func (s *resumeReportStoreStub) GetInventoryRecord(context.Context, extid.Payload) (InventoryRecord, error) {
	return s.record, nil
}
