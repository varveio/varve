// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

func TestUpdateStorageCopiesAzurePricing(t *testing.T) {
	record := newPatchRecord(t)
	account := addCloudAccount(t, testLocalClient(t, record.handler), `{"name":"Media","slug":"media","provider":"azure"}`)
	region, kind, redundancy := "westus", "BlobStorage", "LRS"
	for _, bucket := range []storage.NewBucket{
		{Provider: storage.BucketProviderAzure, StorageAccount: "mediastore", Name: "videos", Region: &region, AccountKind: &kind, Redundancy: &redundancy},
		{Provider: storage.BucketProviderAzure, StorageAccount: "mediastore", Name: "docs"},
		{Provider: storage.BucketProviderAzure, StorageAccount: "otherstore", Name: "other"},
	} {
		addTestBucket(t, record.backend.Service, bucket)
	}
	record.patch(t, "videos", `{"cloud_account_id":"`+account.ID+`","description":"sibling","tags":{"team":"video"}}`)
	videos := record.get(t, "videos")
	docs := record.get(t, "docs")
	other := record.get(t, "other")

	record.patch(t, "images?all_containers=false", `{"kind":"bucket","protocol":"azure_blob","settings":{"region":"centralus"}}`)
	wantJSON(t, record.get(t, "videos"), jsonText(t, videos))

	updated := record.patch(t, "images?all_containers=true", `{"slug":"photos","description":"named","tags":{"team":"photo"},"live_listing":true,"kind":"bucket","protocol":"azure_blob","settings":{"redundancy":"ZRS"}}`)
	wantJSON(t, updated, jsonText(t, record.get(t, "photos")))
	listed := record.all(t)["items"].([]any)
	bySlug := make(map[string]map[string]any)
	for _, item := range listed {
		bucket := item.(map[string]any)
		bySlug[bucket["slug"].(string)] = bucket
	}
	for slug, before := range map[string]map[string]any{"videos": videos, "docs": docs} {
		sibling := bySlug[slug]
		wantJSON(t, sibling["settings"], `{"storage_account":"mediastore","container":"`+slug+`","region":"centralus","account_kind":"StorageV2","redundancy":"ZRS"}`)
		wantJSON(t, sibling["pricing"], jsonText(t, updated["pricing"]))
		wantJSON(t, without(sibling, "settings", "pricing", "updated_at"), jsonText(t, without(before, "settings", "pricing", "updated_at")))
	}
	wantJSON(t, bySlug["other"], jsonText(t, other))
}

func TestUpdateStorageCopiesExistingAzurePricing(t *testing.T) {
	record := newPatchRecord(t)
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderAzure, StorageAccount: "mediastore", Name: "videos"})

	record.patch(t, "images?all_containers=true", `{}`)
	wantJSON(t, record.get(t, "videos")["settings"], `{"storage_account":"mediastore","container":"videos","region":"eastus","account_kind":"StorageV2","redundancy":"LRS"}`)

	record.patch(t, "images?all_containers=true", `{"kind":"bucket","protocol":"azure_blob","settings":{"region":null,"account_kind":null,"redundancy":null}}`)
	wantJSON(t, record.get(t, "videos")["settings"], `{"storage_account":"mediastore","container":"videos","region":null,"account_kind":null,"redundancy":null}`)
}

func TestUpdateStorageRefusesAllContainersOnOtherStorage(t *testing.T) {
	record := newPatchRecord(t)
	for _, slug := range []string{"work", "archive", "results"} {
		t.Run(slug, func(t *testing.T) {
			target := slug + "?all_containers=true"
			record.wantRefused(t, target, `{"description":"changed"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field":"all_containers"}`)
			_, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+target, `{}`)
			message := answer["error"].(map[string]any)["message"]
			if message != `"all_containers" is taken only by an Azure container` {
				t.Fatalf("refusal message: got %q, want the Azure-only refusal", message)
			}
		})
	}
}

func TestUpdateStorageRollsBackAzurePricing(t *testing.T) {
	record, database := azurePricingRecord(t)
	updateRecord(t, database, `
CREATE TRIGGER refuse_second_container
BEFORE UPDATE OF settings ON bucket_bindings
WHEN NEW.bucket_name = 'second'
  AND (SELECT json_extract(settings, '$.region')
       FROM bucket_bindings WHERE bucket_name = 'first') = 'eastus'
BEGIN
  SELECT RAISE(ABORT, 'injected second container update failure');
END`)

	before := record.all(t)
	status, response := record.serve(t, http.MethodPatch, "/api/v1/storage/first?all_containers=true",
		`{"description":"changed","kind": "bucket", "protocol": "azure_blob", "settings":{"region":"eastus","account_kind":"StorageV2","redundancy":"ZRS"}}`)
	if status != http.StatusInternalServerError {
		t.Fatalf("second container update: got %d %v, want 500", status, response)
	}
	wantJSON(t, record.all(t), jsonText(t, before))
}

func TestUpdateStorageRefusesSiblingWithUnreadSettings(t *testing.T) {
	record, database := azurePricingRecord(t)
	before := updateRecord(t, database, `
UPDATE bucket_bindings
SET settings = json_set(settings, '$.future_setting', 1)
WHERE bucket_name = 'second'
`)

	record.wantRefused(t, "first?all_containers=true", `{"description":"changed"}`, http.StatusBadRequest, "INVALID_REQUEST", `{}`)
	if after := storedSettings(t, database); after != before {
		t.Fatalf("stored settings = %q, want %q", after, before)
	}
}

func azurePricingRecord(t *testing.T) (patchRecord, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "db", "varve.db")
	store, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	service := unknownProviderService(store)
	for _, name := range []string{"first", "second"} {
		addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderAzure, StorageAccount: "mediastore", Name: name})
	}
	return patchRecord{handler: NewHandler(Backend{Service: service, Store: store})}, path
}
