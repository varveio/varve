// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestQueryGroupsFromSelectedInventory(t *testing.T) {
	ctx := t.Context()
	record := newWiredRecord(t)
	backend := record.backend
	handler := record.Handler
	bucket := func(name string) extid.StorageID {
		id, err := extid.Parse(record.AddGCSBucket(t, name))
		if err != nil {
			t.Fatal(err)
		}
		return extid.StorageID{ID: id}
	}
	selected := bucket("fixture-gcs")
	other := bucket("other-bucket")
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	register := func(id extid.StorageID, path, value string) {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"team": &value}), Refresh: new(false)}
		response, err := client.RegisterPathWithResponse(ctx, id.String(), request)
		if err != nil || (response.JSON201 == nil && response.JSON200 == nil) {
			t.Fatalf("registerPath %s = %v %s", path, err, response.Body)
		}
	}
	register(selected, "", "keep")
	register(selected, "bulk/", "child")
	register(other, "other", "elsewhere")

	location := swathtest.Dataset(t, swathtest.GCSObjects)
	seedGroupInventory(t, backend, selected, location)

	query := func(values string) apiv1.PathGroup {
		body := fmt.Sprintf(`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q,%q],"query":"direct:team:%s"}}`, selected.String(), other.String(), values)
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/paths/query", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		var result apiv1.PathQueryResult
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &result) != nil {
			t.Fatalf("query = %d %s", resp.Code, resp.Body)
		}
		return result.Groups["team"]
	}
	expected := swathtest.LoadExpectation(t, swathtest.GCSObjects)
	childFiles, childBytes := expected.PrefixTotals(t, "bulk/")
	group := query("keep")
	if group.Basis != "partition" || group.Overlaps || len(group.Storages) != 1 || group.Storages[0].StorageID != selected.String() || len(group.Values) != 1 {
		t.Fatalf("partition = %+v", group)
	}
	value := group.Values[0]
	// The root counts nulls/no-metadata, which has no time, so its newest is unknown.
	if value.FileCount == nil || *value.FileCount != expected.Rows-childFiles || value.SizeBytes == nil || *value.SizeBytes != expected.Bytes-childBytes || value.UnobservedCount != 0 || value.AllocatedBytes != nil || value.LastModifiedAt != nil || value.OldestObservedAt == nil {
		t.Fatalf("root without bulk/ = %+v", value)
	}
	group = query("elsewhere")
	if group.Basis != "subtree" || len(group.Storages) != 1 || group.Storages[0].StorageID != other.String() || group.Values[0].UnobservedCount != 1 {
		t.Fatalf("no match on selected inventory = %+v", group)
	}
	group = query("child,elsewhere")
	if group.Basis != "mixed" || group.Overlaps || len(group.Storages) != 2 || len(group.Values) == 0 || group.Values[0].SizeBytes == nil || *group.Values[0].SizeBytes != childBytes {
		t.Fatalf("mixed = %+v", group)
	}
}

// seedGroupInventory records the listing at location for selected and
// puts it in use, and for a Bucket counts its stored totals.
func seedGroupInventory(t *testing.T, backend server.Backend, selected extid.StorageID, location string) {
	t.Helper()
	ctx := t.Context()
	store := swathtest.RecordStore(t, backend)
	binding, err := store.InventoryAttachmentBinding(ctx, selected)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := readListing(ctx, listingread.New(nil, listingread.Options{}), binding, location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := swathtest.RecordResultInUse(ctx, store, selected, handle, swathtest.ResultOf(listing)); err != nil {
		t.Fatal(err)
	}
	if selected.Type == extid.Bucket {
		if _, err := backend.Service.AnalyzeInventory(ctx, selected, storage.FiguresOptions{}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueryGroupsFilesystemSizes(t *testing.T) {
	ctx := t.Context()
	opened := openV1Record(t)
	created, root := opened.InventoryFilesystem(t)
	if _, err := opened.Register(ctx, created.ID, apiv1.CreatePathRequest{Path: "a.txt", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	id := swathtest.StorageIDOf(t, created)

	seedGroupInventory(t, opened.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))
	record := wiredRecord{Wired: swathtest.Wired{Handler: NewAPIHandler(opened.backend)}}
	status, body := record.Call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(`{"include":["groups"],"filter":{"storage_ids":[%q],"under_path":"a.txt"},"group_by":["team"]}`, id.String()))
	if status != 200 {
		t.Fatalf("query = %d %v", status, body)
	}
	group := body["groups"].(map[string]any)["team"].(map[string]any)
	values := group["values"].([]any)
	if len(values) != 1 {
		t.Fatalf("group = %v", group)
	}
	// A Filesystem with an inventory in use is partitioned from it: a.txt,
	// registered without a reading, adds what the inventory lists.
	value := values[0].(map[string]any)
	if group["basis"] != "partition" || value["file_count"] != float64(1) || value["size_bytes"] != float64(5) || value["allocated_bytes"] != float64(4096) || value["unobserved_count"] != float64(0) {
		t.Fatalf("a.txt = %v in %v", value, group)
	}
}
