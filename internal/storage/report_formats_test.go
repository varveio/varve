// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/swath/report"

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
			settable:   []string{"anonymous", "mode", "s3_region"},
			clientOnly: []string{"duckdb", "endpoint_url", "s3_profile", "seed_from"},
		},
		{
			name: "s3-metadata", targetProtocol: "s3", serverSupported: true,
			availNoTool: false, availWithDuckDB: true,
			settable:   []string{"s3_region", "snapshot"},
			clientOnly: []string{"duckdb", "s3_profile", "seed_from"},
		},
		{
			name: "gcs-insights", targetProtocol: "gcs", serverSupported: true,
			availNoTool: true, availWithDuckDB: true,
			settable:   []string{"billing_project", "bucket", "location", "max_bytes_billed"},
			clientOnly: []string{"duckdb", "endpoint_url", "gcs_credentials_file", "staging"},
		},
		{
			name: "gcs-inventory", targetProtocol: "gcs", serverSupported: true,
			availNoTool: true, availWithDuckDB: true,
			settable:   []string{"mode"},
			clientOnly: []string{"duckdb", "gcs_credentials_file", "seed_from"},
		},
		{
			name: "hdfs-fsimage", targetProtocol: "hdfs", serverSupported: false,
			availNoTool: false, availWithDuckDB: false,
			settable:   []string{"hdfs_nameservice"},
			clientOnly: []string{"hdfs_version_file"},
		},
		{
			name: "listing", targetProtocol: "", serverSupported: false,
			availNoTool: false, availWithDuckDB: false,
			settable:   []string{"listed_at", "mode", "partial", "source_uri"},
			clientOnly: []string{"duckdb"},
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
		target  ReportTargetInfo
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
			// Matching caller value is accepted; conflicting caller value is rejected.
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
		location  string
		wantAllow bool
	}{
		{"own client allows s3", Placement{OwnClient: true}, "s3://any/manifest.json", true},
		{"own client allows bq", Placement{OwnClient: true}, "bq://any-proj.any_ds", true},
		{"zero placement fails closed", Placement{}, "s3://inv/manifest.json", false},
		{"empty allow-import-from refuses s3", Placement{ClientsRead: true}, "s3://inv/manifest.json", false},
		{"empty allow-import-from refuses bq", Placement{ClientsRead: true}, "bq://my-proj.insights", false},
		{"s3 manifest under prefix", Placement{ClientsRead: true, ImportFrom: "s3://inv/logs/2026"}, "s3://inv/logs/2026/manifest.json", true},
		{"s3 sibling prefix refused", Placement{ClientsRead: true, ImportFrom: "s3://inv/logs/2026"}, "s3://inv/logs/2026-evil/manifest.json", false},
		{"s3 bucket root matches s3-metadata", Placement{ClientsRead: true, ImportFrom: "s3://inv"}, "s3://inv", true},
		{"s3 bucket root refused under subpath", Placement{ClientsRead: true, ImportFrom: "s3://inv/sub"}, "s3://inv", false},
		{"gs manifest under prefix", Placement{ClientsRead: true, ImportFrom: "gs://reports/daily"}, "gs://reports/daily/report_manifest.json", true},
		{"bq exact dataset match", Placement{ClientsRead: true, ImportFrom: "bq://my-proj.insights_ds"}, "bq://my-proj.insights_ds", true},
		{"bq other dataset refused", Placement{ClientsRead: true, ImportFrom: "bq://my-proj.insights_ds"}, "bq://my-proj.other_ds", false},
		{"bq project prefix allows dataset", Placement{ClientsRead: true, ImportFrom: "bq://my-proj"}, "bq://my-proj.insights_ds", true},
		{"bq other project refused", Placement{ClientsRead: true, ImportFrom: "bq://my-proj"}, "bq://other-proj.insights_ds", false},
		{"bq domain project prefix allows dataset", Placement{ClientsRead: true, ImportFrom: "bq://example.com:logs"}, "bq://example.com:logs.insights_ds", true},
		{"bq domain project exact dataset match", Placement{ClientsRead: true, ImportFrom: "bq://example.com:logs.insights_ds"}, "bq://example.com:logs.insights_ds", true},
	} {
		err := tc.placement.checkReportLocation(tc.location)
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
	activeCalls  int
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
	s.activeCalls++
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

func TestCreateInventoryReportConcurrencyAndValidation(t *testing.T) {
	s3Payload := extid.Payload{1}
	s3ID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: s3Payload}}
	gcsPayload := extid.Payload{2}
	gcsID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: gcsPayload}}
	clientBucketPayload := extid.Payload{3}
	clientBucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: clientBucketPayload}}

	newLister := func(active *InventoryRecord, loseTo *InventoryRecord, placement Placement, toolOK bool) (*InventoryLister, *reportCreateStoreStub) {
		store := &reportCreateStoreStub{
			buckets: map[extid.Payload]BucketRecord{
				s3Payload:           {ID: s3Payload, Provider: BucketProviderS3, Name: "archive", Reader: ReaderServer},
				gcsPayload:          {ID: gcsPayload, Provider: BucketProviderGCS, Name: "lake", Reader: ReaderServer},
				clientBucketPayload: {ID: clientBucketPayload, Provider: BucketProviderS3, Name: "private", Reader: ReaderClient},
			},
			active:       active,
			loseInsertTo: loseTo,
		}
		support := reportSupportStub{
			placement:     placement,
			clientBuckets: map[string]extid.Payload{"s3://private/": clientBucketPayload},
		}
		lister := NewInventoryLister(store, support, nil, noopRunnerStub{carried: true}, OwnHome{}, false).
			CheckingTools(func(name string) bool { return toolOK && name == "duckdb" })
		t.Cleanup(func() { _ = lister.Close(context.Background()) })
		return lister, store
	}

	pinnedLoc := "s3://inv/archive/2026/manifest.json"
	pinnedKey := ReportRequestKey("s3-inventory", pinnedLoc, map[string]string{"s3_region": "us-east-1"})
	otherPinnedKey := ReportRequestKey("s3-inventory", "s3://inv/archive/2025/manifest.json", nil)

	activeLive := &InventoryRecord{ID: extid.Payload{9, 1}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning}
	activePinned := &InventoryRecord{ID: extid.Payload{9, 2}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "s3-inventory", ReportRequestKey: pinnedKey}
	activeUnpinned := &InventoryRecord{ID: extid.Payload{9, 3}, StorageID: gcsID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "gcs-insights"}

	s3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_region": "us-east-1"}}}
	otherS3Req := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "s3://inv/archive/2025/manifest.json"}}
	gcsReq := InventoryCreateRequest{Report: &ReportCreateRequest{Format: "gcs-insights", Location: "bq://proj.insights"}}

	// 1. Concurrency matrix on active lookup:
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
		{"losing insert: live loses to report -> 409", s3ID, nil, activePinned, InventoryCreateRequest{}, false, apierr.CodeInventoryInProgress},
		{"losing insert: pinned loses to same pinned -> join", s3ID, nil, activePinned, s3Req, true, ""},
		{"losing insert: pinned loses to different pinned -> 409", s3ID, nil, &InventoryRecord{ID: extid.Payload{9, 4}, StorageID: s3ID, Ownership: InventoryManaged, Origin: OriginServer, Status: InventoryRunning, ReportFormat: "s3-inventory", ReportRequestKey: otherPinnedKey}, s3Req, false, apierr.CodeInventoryInProgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lister, _ := newLister(tc.active, tc.loseTo, Placement{OwnClient: true}, true)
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

	// 2. Fresh start records ReportFormat and pinned ReportRequestKey (empty for unpinned).
	t.Run("fresh pinned and unpinned pending rows", func(t *testing.T) {
		lister, store := newLister(nil, nil, Placement{OwnClient: true}, true)
		rec, created, err := lister.Create(context.Background(), s3ID, s3Req)
		if err != nil || !created || rec.ReportFormat != "s3-inventory" || rec.ReportRequestKey != pinnedKey {
			t.Fatalf("pinned create = (%+v, %t, %v)", rec, created, err)
		}
		if len(store.inserted) != 1 || store.inserted[0].ReportFormat != "s3-inventory" || store.inserted[0].ReportRequestKey != pinnedKey {
			t.Fatalf("inserted = %+v", store.inserted)
		}

		lister2, store2 := newLister(nil, nil, Placement{OwnClient: true}, true)
		rec2, created2, err := lister2.Create(context.Background(), gcsID, gcsReq)
		if err != nil || !created2 || rec2.ReportFormat != "gcs-insights" || rec2.ReportRequestKey != "" {
			t.Fatalf("unpinned create = (%+v, %t, %v)", rec2, created2, err)
		}
		if len(store2.inserted) != 1 || store2.inserted[0].ReportFormat != "gcs-insights" || store2.inserted[0].ReportRequestKey != "" {
			t.Fatalf("inserted2 = %+v", store2.inserted)
		}
	})

	// 3. Server-side refusals before creating a pending row:
	for _, tc := range []struct {
		name      string
		id        extid.StorageID
		placement Placement
		toolOK    bool
		req       InventoryCreateRequest
		wantCode  apierr.Code
	}{
		{"anonymous + report mutually exclusive", s3ID, Placement{}, true, InventoryCreateRequest{AnonymousGiven: true, Anonymous: true, Report: s3Req.Report}, apierr.CodeInvalidRequest},
		{"local-only format refused", s3ID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "hdfs-fsimage", Location: "/tmp/fsimage"}}, apierr.CodeInvalidRequest},
		{"local path refused under fail-closed policy", s3ID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "/tmp/manifest.json"}}, apierr.CodeInvalidRequest},
		{"endpoint_url refused under fail-closed policy", s3ID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"endpoint_url": "https://evil.test"}}}, apierr.CodeInvalidRequest},
		{"s3_profile refused under fail-closed policy", s3ID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"s3_profile": "prod"}}}, apierr.CodeInvalidRequest},
		{"staging refused under fail-closed policy", gcsID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "gcs-insights", Location: "bq://proj.insights", Options: map[string]string{"staging": "gs://stage/tmp"}}}, apierr.CodeInvalidRequest},
		{"all_versions refused", s3ID, Placement{}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: pinnedLoc, Options: map[string]string{"all_versions": "true"}}}, apierr.CodeInvalidRequest},
		{"client reader target bucket refused", clientBucketID, Placement{ClientsRead: true, ImportFrom: "s3://inv"}, true, s3Req, apierr.CodeInvalidRequest},
		{"report location inside client bucket refused", s3ID, Placement{ClientsRead: true, ImportFrom: "s3://private"}, true, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-inventory", Location: "s3://private/manifest.json"}}, apierr.CodeInvalidRequest},
		{"report location outside allow-import-from refused", s3ID, Placement{ClientsRead: true, ImportFrom: "s3://other"}, true, s3Req, apierr.CodeInvalidRequest},
		{"s3-metadata without duckdb returns UNAVAILABLE", s3ID, Placement{OwnClient: true}, false, InventoryCreateRequest{Report: &ReportCreateRequest{Format: "s3-metadata", Location: "s3://archive"}}, apierr.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lister, store := newLister(nil, nil, tc.placement, tc.toolOK)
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
	reportedAt := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	size := int64(42)
	listing := ImportedListing{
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
	status, res, failure := listingEnd(InventoryRecord{ReportFormat: "s3-inventory"}, listingStop{
		listing:    &listing,
		reachedEnd: true,
		outcome:    &ListingOutcome{},
	})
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

	// Non-resumability: Resume refuses interrupted managed report conversions.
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

	// Verify ValidateReportRequest refuses unknown format and options cleanly.
	_, err = ValidateReportRequest("no-such-format", "s3://b/m.json", nil, report.ValidationPolicy{}, "report.")
	if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInvalidRequest || apiErr.Details()["field"] != "report.format" {
		t.Fatalf("unknown format err = %v", err)
	}
	if key1, key2 := ReportRequestKey("s3-inventory", "s3://b/m.json", map[string]string{"a": "1", "b": "2"}), ReportRequestKey("s3-inventory", "s3://b/m.json", map[string]string{"b": "2", "a": "1"}); key1 != key2 || len(key1) != 64 {
		t.Fatalf("ReportRequestKey not canonical: %q vs %q", key1, key2)
	}
	if names := slices.Collect(func(yield func(string) bool) {
		for _, f := range ReportFormats() {
			if !yield(f.Name) {
				return
			}
		}
	}); !slices.Contains(names, "s3-inventory") {
		t.Fatalf("missing s3-inventory in %v", names)
	}
}

type resumeReportStoreStub struct {
	InventoryListStore
	record InventoryRecord
}

func (s *resumeReportStoreStub) GetInventoryRecord(context.Context, extid.Payload) (InventoryRecord, error) {
	return s.record, nil
}
