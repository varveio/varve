// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	_ "github.com/varveio/swath/source/all"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// copyTreeFixture copies a committed EntryTree dataset from swathtest and
// replaces its extensions.swath block with ext.
func copyTreeFixture(t *testing.T, name string, ext map[string]any) string {
	t.Helper()
	dir := swathtest.Copy(t, swathtest.Dataset(t, name))
	manifestPath := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["extensions"] = map[string]any{reader.Extension: ext}
	updated, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRemoteFilesystemExternalEndToEnd(t *testing.T) {
	ctx := context.Background()
	rec := openV1Record(t)

	// 1. Add import-only external filesystem via POST /api/v1/storage.
	extURI := "https://opendata.dwd.de/"
	slug := apiv1.Slug("dwd")
	added, err := rec.Client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{
		Filesystem: &apiv1.NewFilesystem{URI: &extURI},
		Slug:       &slug,
	})
	if err != nil {
		t.Fatal(err)
	}
	if added.JSON201 == nil || !added.JSON201.Created {
		t.Fatalf("AddStorage(external) = %d %s", added.StatusCode(), added.Body)
	}
	st := added.JSON201.Storage
	if st.Kind != apiv1.StorageKindFilesystem || st.Protocol == nil || *st.Protocol != "external" || st.URI != extURI || st.Filesystem != nil || st.Reader != nil {
		t.Fatalf("unexpected external storage wire shape: %+v", st)
	}
	if st.ID[:3] != "fs_" {
		t.Fatalf("storage ID = %q, want fs_ prefix", st.ID)
	}

	// Idempotent repeat add returns 200 with same ID.
	repeat, err := rec.Client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{
		Filesystem: &apiv1.NewFilesystem{URI: &extURI},
		Slug:       &slug,
	})
	if err != nil || repeat.JSON200 == nil || repeat.JSON200.Created || repeat.JSON200.Storage.ID != st.ID {
		t.Fatalf("repeat AddStorage(external) = (%+v, %v)", repeat, err)
	}

	// 2. Live operations & createInventory are refused cleanly on external fs_.
	_, err = rec.Client.CreateInventoryWithResponse(ctx, st.ID, apiv1.CreateInventoryRequest{})
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	liveSrc := apiv1.SourceLive
	_, err = rec.Client.ListEntriesWithResponse(ctx, st.ID, &apiv1.ListEntriesParams{Source: &liveSrc})
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	_, err = rec.Client.CheckStorageWithResponse(ctx, st.ID)
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	// 3. Mismatched source.uri is refused with other_storage (never empty container match!).
	wrongURIDataset := copyTreeFixture(t, swathtest.ExternalEntries, map[string]any{
		"version":      reader.MetadataVersion,
		"published_at": "2026-11-12T09:00:05Z",
		"origin":       map[string]any{"kind": "listing"},
		"source":       map[string]any{"kind": "external", "uri": "https://other.example.com/"},
		"scope":        map[string]any{"kind": "whole"},
		"coverage":     map[string]any{"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": []string{}, "filters": []any{}},
	})
	_, err = rec.ImportListing(ctx, st.ID, swathtest.Import{Location: wrongURIDataset})
	var invErr *apierr.Error
	if !errors.As(err, &invErr) || invErr.Code() != apierr.CodeInvalidInventory || invErr.Details()["reason"] != "other_storage" {
		t.Fatalf("mismatched external URI import = %v, want INVALID_INVENTORY other_storage", err)
	}

	// 4. Undated external dataset (no source_time!) falls back to PublishedAt (TimeBasisStated)
	// and is admitted and put in use cleanly.
	undatedDataset := copyTreeFixture(t, swathtest.ExternalEntries, map[string]any{
		"version":      reader.MetadataVersion,
		"published_at": "2026-11-12T09:00:05Z",
		"origin":       map[string]any{"kind": "listing"},
		"source":       map[string]any{"kind": "external", "uri": extURI},
		"scope":        map[string]any{"kind": "whole"},
		"coverage":     map[string]any{"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": []string{}, "filters": []any{}},
	})
	imported, err := rec.ImportListing(ctx, st.ID, swathtest.Import{Location: undatedDataset})
	if err != nil {
		t.Fatalf("ImportListing(undated external): %v", err)
	}
	if !imported.Created || !imported.Inventory.InUse {
		t.Fatalf("undated external import = %+v, want created and in use", imported)
	}
	if imported.Inventory.Result == nil || imported.Inventory.Result.FileCount != 4 || imported.Inventory.Result.SizeBytes == nil || *imported.Inventory.Result.SizeBytes != 35 || imported.Inventory.Result.UnsizedFiles == nil || *imported.Inventory.Result.UnsizedFiles != 1 || imported.Inventory.Result.AllocatedBytes != nil {
		t.Fatalf("undated external result = %+v, want 4 files, 35 bytes, 1 unsized, nil allocated", imported.Inventory.Result)
	}

	// 5. ls (ListEntries): root, explicit dir "a", implicit dir "implicit", empty dir "empty".
	rootPage, err := rec.Client.ListEntriesWithResponse(ctx, st.ID, nil)
	if err != nil || rootPage.JSON200 == nil {
		t.Fatalf("ListEntries(root) = (%+v, %v)", rootPage, err)
	}
	byKey := map[string]apiv1.Entry{}
	var seenFileA, seenDirA bool
	for _, item := range rootPage.JSON200.Items {
		if item.Path != nil && *item.Path == "a" {
			if item.Kind == apiv1.EntryKindFile {
				seenFileA = true
				if item.Entry == nil || item.Entry.SizeBytes == nil || *item.Entry.SizeBytes != 10 || item.Entry.AllocatedBytes != nil {
					t.Errorf("file 'a' entry = %+v, want size=10 alloc=nil", item.Entry)
				}
			}
			if item.Kind == apiv1.EntryKindDirectory {
				seenDirA = true
				if item.Subtree == nil || item.Subtree.FileCount != 2 || item.Subtree.SizeBytes == nil || *item.Subtree.SizeBytes != 20 || item.Subtree.UnsizedFiles != 1 || item.Subtree.AllocatedBytes != nil {
					t.Errorf("dir 'a/' subtree = %+v, want files=2 size=20 unsized=1 alloc=nil", item.Subtree)
				}
			}
		}
		if item.Path != nil {
			byKey[*item.Path] = item
		}
	}
	if !seenFileA || !seenDirA {
		t.Fatalf("root ls missing 'a' beside 'a/': file=%v dir=%v", seenFileA, seenDirA)
	}
	if imp, ok := byKey["implicit"]; !ok || imp.Kind != apiv1.EntryKindDirectory || imp.Subtree == nil || imp.Subtree.FileCount != 1 || *imp.Subtree.SizeBytes != 5 {
		t.Errorf("implicit dir in root ls = %+v", imp)
	}
	if hl, ok := byKey["link"]; !ok || hl.Kind != apiv1.EntryKindOther || hl.Entry != nil || hl.RawLinkTarget == nil || string(*hl.RawLinkTarget) != "a/known" {
		t.Errorf("hardlink in root ls = %+v, want kind=other entry=nil target=a/known", hl)
	}

	// Browse inside implicit directory (no explicit KindDir row!).
	impPath := "implicit"
	impPage, err := rec.Client.ListEntriesWithResponse(ctx, st.ID, &apiv1.ListEntriesParams{Path: &impPath})
	if err != nil || impPage.JSON200 == nil || len(impPage.JSON200.Items) != 1 || *impPage.JSON200.Items[0].Path != "implicit/child" {
		t.Fatalf("ListEntries(implicit) = (%+v, %v)", impPage, err)
	}

	// 6. du (GetUsage): root totals & logical-byte ranking & AllocatedBytes == nil.
	usageResp, err := rec.Client.GetUsageWithResponse(ctx, st.ID, nil)
	if err != nil || usageResp.JSON200 == nil {
		t.Fatalf("GetUsage(root) = (%+v, %v)", usageResp, err)
	}
	sub := usageResp.JSON200.Subtree
	if sub.FileCount == nil || *sub.FileCount != 4 || sub.SizeBytes == nil || *sub.SizeBytes != 35 || sub.UnsizedFiles != 1 || sub.AllocatedBytes != nil {
		t.Fatalf("du root subtree = %+v, want 4 files, 35 bytes, 1 unsized, nil allocated", sub)
	}

	// 7. summary (GetPathPatterns): logical sizes, 4 files, 35 bytes, nil allocated.
	patResp, err := rec.Client.GetPathPatternsWithResponse(ctx, st.ID, nil)
	if err != nil || patResp.JSON200 == nil {
		t.Fatalf("GetPathPatterns(root) = (%+v, %v)", patResp, err)
	}
	if patResp.JSON200.Subtree.FileCount == nil || *patResp.JSON200.Subtree.FileCount != 4 || patResp.JSON200.Subtree.SizeBytes == nil || *patResp.JSON200.Subtree.SizeBytes != 35 || patResp.JSON200.Subtree.AllocatedBytes != nil {
		t.Fatalf("path-patterns subtree = %+v, want 4 files, 35 bytes, nil allocated", patResp.JSON200.Subtree)
	}

	// 8. Register paths + refreshPath from inventory:
	//    - "a" -> observed as KindFile (10 bytes, nil allocated)
	//    - "implicit" -> observed as KindDirectory (1 file, 5 bytes, nil allocated)
	//    - "missing-path" -> NOT marked absent on ProvenanceExternal (CanEstablishAbsence == false)!
	for _, p := range []string{"a", "implicit", "missing-path"} {
		val := "weather"
		if p == "implicit" {
			val = "climate"
		}
		_, err := rec.Client.RegisterPathWithResponse(ctx, st.ID, apiv1.CreatePathRequest{
			Path: p,
			Tags: wire.Of(map[string]*string{"team": &val}),
		})
		if err != nil {
			t.Fatalf("RegisterPath(%q): %v", p, err)
		}
	}
	gotA, err := rec.Path(ctx, st.ID, "a")
	if err != nil || gotA.Observation == nil || gotA.Observation.Kind != apiv1.ObservedKindFile || gotA.Observation.Entry == nil || *gotA.Observation.Entry.SizeBytes != 10 || gotA.Observation.Entry.AllocatedBytes != nil {
		t.Fatalf("registered 'a' = %+v (err=%v), want file 10 bytes nil alloc", gotA, err)
	}
	gotImp, err := rec.Path(ctx, st.ID, "implicit")
	if err != nil || gotImp.Observation == nil || gotImp.Observation.Kind != apiv1.ObservedKindDirectory || gotImp.Observation.Subtree == nil || gotImp.Observation.Subtree.FileCount != 1 || *gotImp.Observation.Subtree.SizeBytes != 5 || gotImp.Observation.Subtree.AllocatedBytes != nil {
		t.Fatalf("registered 'implicit' = %+v (err=%v), want dir 1 file 5 bytes nil alloc", gotImp, err)
	}
	gotMissing, err := rec.Path(ctx, st.ID, "missing-path")
	if err != nil {
		t.Fatalf("GetPath(missing-path): %v", err)
	}
	if gotMissing.Observation != nil {
		t.Fatalf("missing-path on ProvenanceExternal was falsely observed as %+v, want nil (never absent)", gotMissing.Observation)
	}
	invSource := apiv1.SourceInventory
	refResp, err := rec.Client.RefreshPathWithResponse(ctx, st.ID, &apiv1.RefreshPathParams{Path: "missing-path"}, apiv1.RefreshPathJSONRequestBody{
		Source: &invSource,
	})
	if err == nil && (refResp.JSON200 != nil && refResp.JSON200.Registration != nil && refResp.JSON200.Registration.Observation != nil) {
		t.Fatalf("RefreshPath(missing-path) on ProvenanceExternal falsely observed = %+v", refResp.JSON200.Registration.Observation)
	}
	if stillMissing, err := rec.Path(ctx, st.ID, "missing-path"); err != nil || stillMissing.Observation != nil {
		t.Fatalf("missing-path after RefreshPath on ProvenanceExternal = (%+v, %v), want nil", stillMissing, err)
	}

	// 9. find --group-by (QueryPaths with group_by): sums logical bytes cleanly, AllocatedBytes == nil.
	groupBy := []string{"team"}
	include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}
	queryResp, err := rec.Client.QueryPathsWithResponse(ctx, apiv1.QueryPathsJSONRequestBody{
		Filter:  &apiv1.PathFilter{StorageIds: &[]apiv1.StorageID{st.ID}},
		Include: &include,
		GroupBy: &groupBy,
	})
	if err != nil || queryResp.JSON200 == nil || len(queryResp.JSON200.Groups) != 1 {
		t.Fatalf("QueryPaths(group_by=team) = (%+v, %v)", queryResp, err)
	}
	teamGroup, ok := queryResp.JSON200.Groups["team"]
	if !ok || len(teamGroup.Values) < 2 {
		t.Fatalf("expected at least 2 group values for team, got %+v", queryResp.JSON200.Groups)
	}
	for _, g := range teamGroup.Values {
		if g.AllocatedBytes != nil {
			t.Errorf("group %v unexpectedly has AllocatedBytes=%d", g.Value, *g.AllocatedBytes)
		}
	}

	// 10. analyzeInventory on Filesystem returns NOT_IMPLEMENTED cleanly.
	_, err = rec.Client.AnalyzeInventoryWithResponse(ctx, st.ID, apiv1.AnalyzeInventoryJSONRequestBody{})
	wantAPIError(t, err, apierr.CodeNotImplemented)

	// 11. Dated external dataset (--listed-at) newer than registered_at uses stated
	// source_time, replaces older inventory, and STILL never marks "missing-path" absent!
	newerStated := time.Now().UTC().Add(1 * time.Minute).Truncate(time.Second)
	datedDataset := copyTreeFixture(t, swathtest.ExternalEntries, map[string]any{
		"version":      reader.MetadataVersion,
		"published_at": newerStated.Add(5 * time.Second).Format(time.RFC3339),
		"origin":       map[string]any{"kind": "listing"},
		"source_time":  map[string]any{"at": newerStated.Format(time.RFC3339), "basis": "stated"},
		"source":       map[string]any{"kind": "external", "uri": extURI},
		"scope":        map[string]any{"kind": "whole"},
		"coverage":     map[string]any{"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": []string{}, "filters": []any{}},
	})
	datedImp, err := rec.ImportListing(ctx, st.ID, swathtest.Import{Location: datedDataset})
	if err != nil || !datedImp.Inventory.InUse {
		t.Fatalf("ImportListing(dated external) = (%+v, %v)", datedImp, err)
	}
	if datedImp.Inventory.Result == nil || datedImp.Inventory.Result.ListingFinishedAt == nil || !datedImp.Inventory.Result.ListingFinishedAt.Time.Equal(newerStated) {
		t.Fatalf("dated external ListingFinishedAt = %+v, want %v", datedImp.Inventory.Result, newerStated)
	}
	if _, err := rec.Client.RefreshPathWithResponse(ctx, st.ID, &apiv1.RefreshPathParams{Path: "missing-path"}, apiv1.RefreshPathJSONRequestBody{Source: &invSource}); err != nil {
		t.Fatalf("RefreshPath(missing-path) on newer dated external: %v", err)
	}
	if stillMissing, err := rec.Path(ctx, st.ID, "missing-path"); err != nil || stillMissing.Observation != nil {
		t.Fatalf("missing-path after newer ProvenanceExternal RefreshPath = (%+v, %v), want nil (never absent!)", stillMissing, err)
	}
}

func TestRemoteFilesystemHDFSAndWebHDFSListing(t *testing.T) {
	ctx := context.Background()
	rec := openV1Record(t)

	// 1. Add hdfs://analytics remote filesystem via POST /api/v1/storage.
	hdfsURI := "hdfs://analytics"
	slug := apiv1.Slug("analytics")
	readerServer := apiv1.BucketReaderServer
	added, err := rec.Client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{
		URI:    &hdfsURI,
		Slug:   &slug,
		Reader: &readerServer,
	})
	if err != nil || added.JSON201 == nil {
		t.Fatalf("AddStorage(hdfs) = (%+v, %v)", added, err)
	}
	st := added.JSON201.Storage
	if st.Kind != apiv1.StorageKindFilesystem || st.Protocol == nil || *st.Protocol != "hdfs" || st.URI != "hdfs://analytics" || st.Filesystem != nil || st.Reader == nil || *st.Reader != apiv1.BucketReaderServer {
		t.Fatalf("unexpected hdfs storage wire shape: %+v", st)
	}

	// ClassLocal options (namenode, ca_bundle) and anonymous (even false!) must be refused over HTTP!
	_, err = rec.Client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{
		URI:     new("hdfs://analytics2"),
		Slug:    new(apiv1.Slug("analytics2")),
		Options: &apiv1.OptionValues{"namenode": "http://127.0.0.1:9870"},
	})
	wantAPIError(t, err, apierr.CodeInvalidRequest)

	_, err = rec.Client.AddStorageWithResponse(ctx, apiv1.CreateStorageRequest{
		URI:       new("hdfs://analytics3"),
		Slug:      new(apiv1.Slug("analytics3")),
		Anonymous: new(false),
	})
	wantAPIError(t, err, apierr.CodeInvalidRequest)

	// 2. Import undated hdfs-fsimage dataset (newer than registered_at) -> falls back to PublishedAt,
	// CanEstablishAbsence == false so "gone" stays unobserved (never absent!).
	if _, err := rec.Client.RegisterPathWithResponse(ctx, st.ID, apiv1.CreatePathRequest{Path: "gone"}); err != nil {
		t.Fatal(err)
	}
	fsimageAt := time.Now().UTC().Add(1 * time.Minute).Truncate(time.Second)
	fsimageDS := copyTreeFixture(t, swathtest.HDFSEntries, map[string]any{
		"version":      reader.MetadataVersion,
		"published_at": fsimageAt.Format(time.RFC3339),
		"origin":       map[string]any{"kind": "hdfs-fsimage"},
		"source":       map[string]any{"kind": "hdfs", "uri": "hdfs://analytics", "container": "analytics"},
		"scope":        map[string]any{"kind": "whole"},
		"coverage":     map[string]any{"complete": true, "stop_reason": "end_of_scope", "unreadable": 0, "exclusions": []string{}, "filters": []any{}},
	})

	fsimageImp, err := rec.ImportListing(ctx, st.ID, swathtest.Import{Location: fsimageDS})
	if err != nil || !fsimageImp.Inventory.InUse {
		t.Fatalf("ImportListing(hdfs-fsimage) = (%+v, %v)", fsimageImp, err)
	}
	if fsimageImp.Inventory.Result == nil || fsimageImp.Inventory.Result.FileCount != 2 || *fsimageImp.Inventory.Result.SizeBytes != 30 {
		t.Fatalf("hdfs-fsimage result = %+v, want 2 files 30 bytes", fsimageImp.Inventory.Result)
	}

	invSource := apiv1.SourceInventory
	refGone, err := rec.Client.RefreshPathWithResponse(ctx, st.ID, &apiv1.RefreshPathParams{Path: "gone"}, apiv1.RefreshPathJSONRequestBody{Source: &invSource})
	if err == nil && (refGone.JSON200 != nil && refGone.JSON200.Registration != nil && refGone.JSON200.Registration.Observation != nil) {
		t.Fatalf("RefreshPath(gone) under hdfs-fsimage falsely observed = %+v", refGone.JSON200.Registration.Observation)
	}
	if p, err := rec.Path(ctx, st.ID, "gone"); err != nil || p.Observation != nil {
		t.Fatalf("missing path under hdfs-fsimage = (%+v, %v), want nil observation", p, err)
	}

	// 3. Import live WebHDFS listing (ProvenanceListing, newer than both registered_at and fsimage) ->
	// puts in use and establishes absence!
	liveStart := fsimageAt.Add(1 * time.Minute)
	liveFinish := liveStart.Add(4 * time.Second)
	liveHDFSDS := copyTreeFixture(t, swathtest.HDFSEntries, map[string]any{
		"version":      reader.MetadataVersion,
		"published_at": liveFinish.Add(1 * time.Second).Format(time.RFC3339),
		"source":       map[string]any{"kind": "hdfs", "uri": "hdfs://analytics", "container": "analytics"},
		"scope":        map[string]any{"kind": "whole"},
		"coverage": map[string]any{
			"complete":            true,
			"stop_reason":         "end_of_scope",
			"unreadable":          0,
			"exclusions":          []string{},
			"filters":             []any{},
			"listing_started_at":  liveStart.Format(time.RFC3339),
			"listing_finished_at": liveFinish.Format(time.RFC3339),
		},
	})
	liveImp, err := rec.ImportListing(ctx, st.ID, swathtest.Import{Location: liveHDFSDS})
	if err != nil || !liveImp.Inventory.InUse {
		t.Fatalf("ImportListing(live WebHDFS) = (%+v, %v)", liveImp, err)
	}
	if _, err := rec.Client.RefreshPathWithResponse(ctx, st.ID, &apiv1.RefreshPathParams{Path: "gone"}, apiv1.RefreshPathJSONRequestBody{Source: &invSource}); err != nil {
		t.Fatalf("RefreshPath(gone) under live WebHDFS listing: %v", err)
	}
	if p, err := rec.Path(ctx, st.ID, "gone"); err != nil || p.Observation == nil || p.Observation.Kind != apiv1.ObservedKindAbsent {
		t.Fatalf("missing path under live WebHDFS listing = (%+v, %v), want absent", p, err)
	}

	// 4. UpdateStorage can switch reader on hdfs and enable live_listing,
	// yet client live path refresh APIs (beginPathRefresh, completePathRefresh,
	// and PublishPathRefresh) MUST STILL refuse HDFS because Capabilities.Live is false!
	readerClient := apiv1.BucketReaderClient
	patched, err := rec.Client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, st.ID, nil, apiv1.StoragePatch{
		Reader:      wire.Of(readerClient),
		LiveListing: wire.Of(true),
	})
	if err != nil || patched.JSON200 == nil || patched.JSON200.Reader == nil || *patched.JSON200.Reader != apiv1.BucketReaderClient || !patched.JSON200.LiveListing {
		t.Fatalf("UpdateStorage(reader=client, live_listing=true) = (%+v, %v)", patched, err)
	}
	_, err = rec.Client.BeginPathRefreshWithResponse(ctx, st.ID, &apiv1.BeginPathRefreshParams{Path: "a"})
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	fsStorageID, err := extid.ParseStorageID(st.ID)
	if err != nil {
		t.Fatalf("ParseStorageID(%q): %v", st.ID, err)
	}
	now := time.Now().UTC()
	_, err = rec.backend.Refresher.CompletePathRefresh(ctx, fsStorageID, "a", storage.ClientRefresh{
		Plan: storage.PathRefreshPlan{
			BeganAt:    now,
			Paths:      []string{"a"},
			Registered: false,
		},
		Results: []storage.ClientPathResult{{Path: "a", Reached: true}},
	}, nil)
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	// Direct SQLite publication layer also enforces CheckClientLiveRead on ClientRead=true.
	_, err = rec.store.PublishPathRefresh(ctx, fsStorageID, storage.PathRead{
		StorageID:  fsStorageID,
		Path:       "a",
		Source:     storage.ObservationSourceLive,
		ClientRead: true,
		BeganAt:    now,
		EndedAt:    now,
		Captured:   map[string]bool{"a": true},
	})
	wantAPIError(t, err, apierr.CodeStorageNotListable)

	// 5. End-to-end WebHDFS listing via swathlist.RemoteFilesystemListing against a mock WebHDFS server.
	mockWebHDFS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		op := r.URL.Query().Get("op")
		if op == "GETFILESTATUS" {
			_, _ = w.Write([]byte(`{"FileStatus":{"pathSuffix":"","type":"DIRECTORY","length":0,"modificationTime":1762938001000,"permission":"755","fileId":1,"owner":"hdfs","group":"supergroup","replication":0,"blockSize":0}}`))
			return
		}
		if op != "LISTSTATUS_BATCH" {
			http.Error(w, "unexpected op", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/webhdfs/v1/", "/webhdfs/v1":
			_, _ = w.Write([]byte(`{"DirectoryListing":{"partialListing":{"FileStatuses":{"FileStatus":[{"pathSuffix":"warehouse","type":"DIRECTORY","length":0,"modificationTime":1762938001000,"permission":"755","fileId":100,"owner":"hdfs","group":"supergroup","replication":0,"blockSize":0}]}},"remainingEntries":0}}`))
		case "/webhdfs/v1/warehouse":
			_, _ = w.Write([]byte(`{"DirectoryListing":{"partialListing":{"FileStatuses":{"FileStatus":[{"pathSuffix":"part-0.parquet","type":"FILE","length":1234,"modificationTime":1762938002000,"permission":"644","fileId":101,"owner":"hdfs","group":"supergroup","replication":3,"blockSize":134217728}]}},"remainingEntries":0}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockWebHDFS.Close()

	listingDoc, err := swathlist.RemoteFilesystemListing(
		storage.RemoteFilesystemBinding{Protocol: "hdfs", URI: "hdfs://analytics", Reader: storage.ReaderServer},
		func(name string) (string, bool) {
			if name == "VARVE_HDFS_NAMENODES_ANALYTICS" {
				return mockWebHDFS.URL, true
			}
			return "", false
		},
	)
	if err != nil {
		t.Fatalf("RemoteFilesystemListing(mock WebHDFS): %v", err)
	}
	outDir := filepath.Join(t.TempDir(), "webhdfs-out")
	listRes, err := swath.List(ctx, swath.ListOptions{
		Source:     listingDoc.Source,
		Connection: listingDoc.Connection,
		Output:     outDir,
		Stdout:     io.Discard,
		Stderr:     io.Discard,
	})
	if err != nil || listRes.Status != swath.ListCompleted {
		t.Fatalf("swath.List(mock WebHDFS) = (%+v, %v), want completed", listRes, err)
	}
	// Import the dataset Swath just produced from mock WebHDFS into the hdfs://analytics storage!
	webhdfsImp, err := rec.ImportListing(ctx, st.ID, swathtest.Import{Location: outDir})
	if err != nil {
		t.Fatalf("ImportListing(mock WebHDFS output): %v", err)
	}
	if webhdfsImp.Inventory.Result == nil || webhdfsImp.Inventory.Result.FileCount != 1 || webhdfsImp.Inventory.Result.SizeBytes == nil || *webhdfsImp.Inventory.Result.SizeBytes != 1234 {
		t.Fatalf("mock WebHDFS imported result = %+v, want 1 file 1234 bytes", webhdfsImp.Inventory.Result)
	}
}

func wantAPIError(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) || apiErr.Code() != code {
		t.Fatalf("err = %v, want code %s", err, code)
	}
}
