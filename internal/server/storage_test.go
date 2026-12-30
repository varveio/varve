// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/wire"
)

func TestListAndShowStorage(t *testing.T) {
	record := newStorageRecord(t)
	for name, client := range clients(t, NewHandler(record.backend)) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			listed, err := client.ListStorageWithResponse(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			page := listed.JSON200
			if listed.StatusCode() != http.StatusOK || page == nil || page.Total != 4 || page.NextCursor != nil || len(page.Items) != 4 {
				t.Fatalf("list = %d %s", listed.StatusCode(), listed.Body)
			}
			items := map[string]apiv1.Storage{}
			var slugs []string
			for _, item := range page.Items {
				slugs = append(slugs, slugOf(item))
				items[slugOf(item)] = item
			}
			if strings.Join(slugs, " ") != "archive images results work" {
				t.Fatalf("slug order = %v", slugs)
			}

			work := items["work"]
			machineID := filesystemSettings(t, work).MachineID
			if !strings.HasPrefix(machineID, "mch_") || !strings.HasPrefix(work.ID, "fs_") {
				t.Fatalf("work = %s", listed.Body)
			}
			volumeMember := ""
			if id := record.volumeID; id != nil {
				volumeMember = `, "volume_id": ` + jsonText(t, apiv1.FilesystemVolumeID{Kind: string(id.Kind), Value: id.Value})
			}
			wantJSON(t, work, `{
				"id": "`+record.id.String()+`", "slug": "work", "kind": "filesystem",
				"uri": `+quote(diskTestURI(record.root))+`,
				"description": null, "tags": {}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": null, "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, work.CreatedAt)+`, "updated_at": `+jsonText(t, work.UpdatedAt)+`,
				"pricing": null, "options": null, "pricing_settings": null, "filesystem": {"machine_id": "`+machineID+`", "path": `+quote(record.root)+`, "marker_required": false, "boot_volume_group": null`+volumeMember+`},
				"protocol": null, "cloud_account_id": null}`)

			archive := items["archive"]
			wantJSON(t, archive, `{
				"id": "`+archive.ID+`", "slug": "archive", "kind": "bucket", "uri": "s3://example-archive",
				"description": null, "tags": {}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": "server", "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, archive.CreatedAt)+`, "updated_at": `+jsonText(t, archive.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{},"price_basis":"provider","rates_as_of":"2026-11-24","region":"eu-west-1","service":"aws-s3"}, "protocol": "s3", "cloud_account_id": "`+record.account+`",
				"filesystem": null, "options": {"region": "eu-west-1"}, "pricing_settings": null}`)

			results := items["results"]
			wantJSON(t, results, `{
				"id": "`+results.ID+`", "slug": "results", "kind": "bucket", "uri": "gs://results",
				"description": null, "tags": {}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": "server", "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, results.CreatedAt)+`, "updated_at": `+jsonText(t, results.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{"location_type":"multi-region"},"price_basis":"provider","rates_as_of":"2026-11-24","region":"us","service":"gcp-gcs"}, "protocol": "gcs", "cloud_account_id": null,
				"filesystem": null, "options": {}, "pricing_settings": {"location": "us", "location_type": "multi-region"}}`)

			images := items["images"]
			wantJSON(t, images, `{
				"id": "`+images.ID+`", "slug": "images", "kind": "bucket", "uri": "az://mediastore/images",
				"description": null, "tags": {}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": "server", "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, images.CreatedAt)+`, "updated_at": `+jsonText(t, images.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{"account_kind":"StorageV2","hierarchical_namespace":"false","redundancy":"LRS"},"price_basis":"assumed","rates_as_of":"2026-11-24","region":"eastus","service":"azure-blob"}, "protocol": "azure_blob", "cloud_account_id": null,
				"filesystem": null, "options": {}, "pricing_settings": {"region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"}}`)

			for _, item := range page.Items {
				for _, param := range []string{slugOf(item), item.ID} {
					shown, err := client.GetStorageWithResponse(ctx, param)
					if err != nil {
						t.Fatal(err)
					}
					if shown.StatusCode() != http.StatusOK || shown.JSON200 == nil || !sameJSON(t, *shown.JSON200, item) {
						t.Fatalf("show %s = %d %s", param, shown.StatusCode(), shown.Body)
					}
				}
			}
		})
	}
}

// TestCreateStorageRequestTakesANullSlug checks the contract's schema of
// an add: a Filesystem's slug may be a slug or null. OpenAPI 3.0 adds null
// to a schema's type only, so a null is taken only where each allOf
// member, and one oneOf member, takes it too (NullValue).
func TestCreateStorageRequestTakesANullSlug(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	slug := doc.Components.Schemas["CreateStorageRequest"].Value.Properties["slug"]

	if !takesNull(slug) {
		t.Error("CreateStorageRequest.slug refuses null")
	}
	if err := slug.Value.VisitJSON("work"); err != nil {
		t.Errorf("CreateStorageRequest.slug refuses work: %v", err)
	}
}

// takesNull reports whether ref takes a null as OpenAPI 3.0 reads
// nullable.
func takesNull(ref *openapi3.SchemaRef) bool {
	schema := ref.Value
	if !schema.Nullable {
		return false
	}
	for _, member := range schema.AllOf {
		if !takesNull(member) {
			return false
		}
	}

	return len(schema.OneOf) == 0 || slices.ContainsFunc(schema.OneOf, takesNull)
}

// TestStorageShowsItsRoot shows that a storage's description and tags are
// its root path's, and that writing them moves its updated_at.
func TestStorageShowsItsRoot(t *testing.T) {
	now := time.Date(2026, time.December, 3, 0, 0, 0, 0, time.UTC)
	record := newTestRecordWithClock(t, func() time.Time {
		now = now.Add(time.Second)
		return now
	})
	client := localClient(t, record.backend)
	ctx := t.Context()
	before, err := client.GetStorageWithResponse(ctx, "work")
	if err != nil || before.JSON200 == nil {
		t.Fatalf("show = %v %s", err, before.Body)
	}

	site := "lab-2"
	written, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{
		Path:        "",
		Description: wire.Of("Scratch disk of the lab's dev box"),
		Tags:        wire.Of(map[string]*string{"site": &site}),
	})
	if err != nil || written.JSON200 == nil || !written.JSON200.Changed {
		t.Fatalf("root write = %v %s", err, written.Body)
	}

	after, err := client.GetStorageWithResponse(ctx, "work")
	if err != nil || after.JSON200 == nil {
		t.Fatalf("show = %v %s", err, after.Body)
	}
	shown := after.JSON200
	if shown.Description == nil || *shown.Description != "Scratch disk of the lab's dev box" || len(shown.Tags) != 1 || shown.Tags["site"] != "lab-2" {
		t.Fatalf("show = %s", after.Body)
	}
	if shown.CreatedAt != before.JSON200.CreatedAt || !shown.UpdatedAt.After(before.JSON200.UpdatedAt.Time) {
		t.Fatalf("times before %s, after %s", before.Body, after.Body)
	}
}

func TestListStoragePages(t *testing.T) {
	client := localClient(t, newStorageRecord(t).backend)
	ctx := t.Context()
	one := 1

	var slugs []string
	params := &apiv1.ListStorageParams{Limit: &one}
	for range 5 {
		listed, err := client.ListStorageWithResponse(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		page := listed.JSON200
		if page == nil || page.Total != 4 || len(page.Items) != 1 {
			t.Fatalf("page = %d %s", listed.StatusCode(), listed.Body)
		}
		slugs = append(slugs, slugOf(page.Items[0]))
		if page.NextCursor == nil {
			break
		}
		params = &apiv1.ListStorageParams{Limit: &one, Cursor: page.NextCursor}
	}
	if strings.Join(slugs, " ") != "archive images results work" {
		t.Fatalf("pages = %v", slugs)
	}

	bucket := apiv1.StorageKindBucket
	buckets, err := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Kind: &bucket, Limit: &one})
	if err != nil {
		t.Fatal(err)
	}
	if buckets.JSON200 == nil || buckets.JSON200.Total != 3 || slugOf(buckets.JSON200.Items[0]) != "archive" || buckets.JSON200.NextCursor == nil {
		t.Fatalf("buckets = %s", buckets.Body)
	}
	filesystem := apiv1.StorageKindFilesystem
	filesystems, err := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Kind: &filesystem})
	if err != nil {
		t.Fatal(err)
	}
	if filesystems.JSON200 == nil || filesystems.JSON200.Total != 1 || slugOf(filesystems.JSON200.Items[0]) != "work" {
		t.Fatalf("filesystems = %s", filesystems.Body)
	}

	// 1000 is the largest page; 1001 is refused below.
	most := 1000
	if whole, err := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Limit: &most}); err != nil || whole.JSON200 == nil || len(whole.JSON200.Items) != 4 || whole.JSON200.NextCursor != nil {
		t.Fatalf("limit 1000 = %v, %v", whole, err)
	}

	// A cursor is valid only with the request that issued it.
	garbage := "not-a-cursor"
	zero, two, tooMany := 0, 2, 1001
	for name, refused := range map[string]struct {
		params *apiv1.ListStorageParams
		code   string
		field  string
	}{
		"other kind":    {&apiv1.ListStorageParams{Kind: &filesystem, Limit: &one, Cursor: buckets.JSON200.NextCursor}, "INVALID_CURSOR", ""},
		"no kind":       {&apiv1.ListStorageParams{Limit: &one, Cursor: buckets.JSON200.NextCursor}, "INVALID_CURSOR", ""},
		"other limit":   {&apiv1.ListStorageParams{Kind: &bucket, Limit: &two, Cursor: buckets.JSON200.NextCursor}, "INVALID_CURSOR", ""},
		"default limit": {&apiv1.ListStorageParams{Kind: &bucket, Cursor: buckets.JSON200.NextCursor}, "INVALID_CURSOR", ""},
		"garbage":       {&apiv1.ListStorageParams{Cursor: &garbage}, "INVALID_CURSOR", ""},
		"limit 0":       {&apiv1.ListStorageParams{Limit: &zero}, "INVALID_REQUEST", "limit"},
		"limit 1001":    {&apiv1.ListStorageParams{Limit: &tooMany}, "INVALID_REQUEST", "limit"},
	} {
		_, err := client.ListStorageWithResponse(ctx, refused.params)
		failure := wantFailure(t, err, apierr.Code(refused.code), http.StatusBadRequest)
		if field, _ := failure.Details()["field"].(string); field != refused.field {
			t.Errorf("%s: details %v", name, failure.Details())
		}
	}
}

func TestShowUnknownStorage(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)

	for _, param := range []string{"nowhere", "fs_00000000000000000000", "bk_00000000000000000000"} {
		_, err := client.GetStorageWithResponse(t.Context(), param)
		failure := wantFailure(t, err, apierr.CodeStorageNotFound, http.StatusNotFound)
		if failure.Details()["storage"] != param {
			t.Errorf("show %s: details %v", param, failure.Details())
		}
	}
}

func TestMixedCaseIDReturnsCanonicalResource(t *testing.T) {
	record := newDiskRecord(t, "data")
	created := record.add(t, jsonText(t, map[string]any{
		"filesystem": map[string]any{"path": record.path(t, "data")},
	}), http.StatusCreated)
	stored := created["storage"].(map[string]any)
	id := stored["id"].(string)
	if !strings.HasPrefix(id, "fs_") || id != strings.ToLower(id) {
		t.Fatalf("created storage ID = %q, want a lowercase ID with the fs_ prefix", id)
	}

	for _, spelling := range []string{id, strings.ToUpper(id), strings.ToUpper(id[:1]) + id[1:]} {
		status, answer := record.serve(t, http.MethodGet, "/api/v1/storage/"+spelling, "")
		if status != http.StatusOK {
			t.Fatalf("GET storage by ID %q = %d, want %d", spelling, status, http.StatusOK)
		}
		wantJSON(t, answer, jsonText(t, stored))
	}
}

func TestStoragePricingAnswers(t *testing.T) {
	data, err := os.ReadFile("../objprice/testdata/storage-pricing.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Bucket  json.RawMessage
		Pricing json.RawMessage
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}

	record := newTestRecord(t)
	handler := NewHandler(record.backend)
	const storageRoute = "/api/v1/storage"
	type storageJSON = map[string]json.RawMessage
	request := func(t *testing.T, method, path, body string, status int, answer any) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		if method == http.MethodPatch {
			req.Header.Set("Content-Type", "application/merge-patch+json")
		} else if body != "" {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Body = http.NoBody
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, response.Code, status, response.Body)
		}
		if err := json.Unmarshal(response.Body.Bytes(), answer); err != nil {
			t.Fatal(err)
		}
	}
	type receipt struct {
		Storage storageJSON
	}
	var bucket, filesystem receipt
	request(t, http.MethodPost, storageRoute, string(fixture.Bucket), http.StatusCreated, &bucket)
	request(t, http.MethodPost, storageRoute, `{"slug":"work","filesystem": {"path":`+jsonText(t, record.root)+`}}`, http.StatusOK, &filesystem)

	assertPricing := func(t *testing.T, got storageJSON, want json.RawMessage) {
		t.Helper()
		if got["pricing"] == nil {
			t.Fatal("pricing member is missing")
		}
		wantJSON(t, got["pricing"], string(want))
	}
	t.Run("add", func(t *testing.T) {
		assertPricing(t, filesystem.Storage, json.RawMessage("null"))
		assertPricing(t, bucket.Storage, fixture.Pricing)
	})
	t.Run("list", func(t *testing.T) {
		var page struct{ Items []storageJSON }
		request(t, http.MethodGet, storageRoute, "", http.StatusOK, &page)
		if len(page.Items) != 2 {
			t.Fatalf("want two storages, got %v", page.Items)
		}
		for _, item := range page.Items {
			want := fixture.Pricing
			if string(item["slug"]) == `"work"` {
				want = json.RawMessage("null")
			}
			assertPricing(t, item, want)
		}
	})

	for _, tc := range []struct {
		name, method, body string
	}{
		{"get", http.MethodGet, ""},
		{"update", http.MethodPatch, `{"description":"updated"}`},
		{"remove", http.MethodDelete, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, item := range []struct {
				slug string
				want json.RawMessage
			}{
				{"work", json.RawMessage("null")},
				{"archive", fixture.Pricing},
			} {
				path := storageRoute + "/" + item.slug
				var got storageJSON
				if tc.method == http.MethodDelete {
					var removed receipt
					request(t, tc.method, path+"?force=true", tc.body, http.StatusOK, &removed)
					got = removed.Storage
				} else {
					request(t, tc.method, path, tc.body, http.StatusOK, &got)
				}
				assertPricing(t, got, item.want)
			}
		})
	}
}

// TestARecordWithAnUnknownProviderIsReadAndShown writes two live-listed
// Buckets and a cloud account, then, as a newer binary of the same schema
// version could, gives the first Bucket and the account a provider this
// binary does not know and a setting it does not know, and the second
// Bucket a setting it does not know. Through the client in process and over
// HTTP, each is listed and shown: the first Bucket and the account with
// their provider as stored and no URI or settings, the second with the
// settings this binary knows. A refresh of a path in either Bucket is
// STORAGE_NOT_LISTABLE, a change to any of them INVALID_REQUEST, and the
// stored settings stay as they were, byte for byte.
func TestARecordWithAnUnknownProviderIsReadAndShown(t *testing.T) {
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}

	archiveSlug, logsSlug, region, live := "archive", "logs", "eu-west-1", true
	service := unknownProviderService(store)
	archive := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &archiveSlug, Options: map[string]string{storage.OptionRegion: region}, LiveListing: &live})
	logs := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-logs", Slug: &logsSlug, Options: map[string]string{storage.OptionRegion: region}, LiveListing: &live})
	off := false
	for _, storageParam := range []string{"archive", "logs"} {
		registered, err := localClient(t, Backend{Service: service, Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store}).RegisterPathWithResponse(ctx, storageParam, apiv1.CreatePathRequest{Path: "projects/atlas", Refresh: &off})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("register = %v %v", err, registered)
		}
	}
	if _, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	stored := giveUnknownProviders(t, database)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service = unknownProviderService(store)
	refresher := storage.NewRefresher(store, liveFilesystem{source: localfs.NewSource("test")}, service, nil)
	backend := Backend{Service: service, Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store, Observer: refresher, Refresher: refresher}

	for name, client := range clients(t, NewHandler(backend)) {
		t.Run(name, func(t *testing.T) {
			listed, err := client.ListStorageWithResponse(ctx, nil)
			if err != nil || listed.JSON200 == nil || len(listed.JSON200.Items) != 2 {
				t.Fatalf("list storage = %v %v", err, listed)
			}
			for _, storageParam := range []string{"archive", "logs"} {
				shown, err := client.GetStorageWithResponse(ctx, storageParam)
				if err != nil || shown.JSON200 == nil {
					t.Fatalf("show %s = %v %v", storageParam, err, shown)
				}
				listed.JSON200.Items = append(listed.JSON200.Items, *shown.JSON200)
			}
			for _, bucket := range listed.JSON200.Items {
				switch slugOf(bucket) {
				case "archive":
					if bucket.Protocol == nil || *bucket.Protocol != "r2" || bucket.URI != "" || bucket.Options == nil || len(bucket.Options) != 0 || bucket.PricingSettings != nil {
						t.Errorf("archive = provider %s, uri %q, options %v, pricing settings %v; want r2, an empty URI, empty options and no pricing settings", providerText(bucket.Protocol), bucket.URI, bucket.Options, bucket.PricingSettings)
					}
				case "logs":
					if bucket.Protocol == nil || *bucket.Protocol != "s3" || bucket.URI != "s3://example-logs" || !maps.Equal(bucket.Options, apiv1.OptionValues{"region": region}) {
						t.Errorf("logs = provider %s, uri %q, options %v; want s3 in %s alone", providerText(bucket.Protocol), bucket.URI, bucket.Options, region)
					}
				default:
					t.Errorf("unexpected storage %s", slugOf(bucket))
				}
			}

			accounts := listCloudAccounts(t, client)
			account, err := client.GetCloudAccountWithResponse(ctx, "lab-aws")
			if err != nil || account.JSON200 == nil {
				t.Fatalf("show cloud account = %v %v", err, account)
			}
			if len(accounts) != 1 || accounts[0].Provider != "oci" || account.JSON200.Provider != "oci" || account.JSON200.Aws != nil {
				t.Errorf("cloud accounts = %+v, shown %+v; want provider oci and no settings", accounts, account.JSON200)
			}

			for storageParam, want := range map[string]map[string]any{
				"archive": {"storage_id": archive.String(), "protocol": "r2"},
				"logs":    {"storage_id": logs.String(), "protocol": "s3"},
			} {
				_, err = client.RefreshPathWithResponse(ctx, storageParam, &apiv1.RefreshPathParams{Path: "projects/atlas"}, apiv1.RefreshRequest{})
				failure := wantFailure(t, err, apierr.CodeStorageNotListable, http.StatusConflict)
				wantFailureDetails(t, failure, want)
			}

			for _, change := range []struct{ storage, body, names string }{
				{"archive", `{"description": "changed"}`, `"r2"`},
				{"archive", `{"slug": "renamed"}`, `"r2"`},
				{"logs", `{"description": "changed"}`, `s3 Bucket`},
			} {
				_, err = client.UpdateStorageWithBodyWithResponse(ctx, change.storage, nil, "application/merge-patch+json", strings.NewReader(change.body))
				wantRefusalNaming(t, "change "+change.storage, err, change.names)
			}

			allContainers := true
			params := &apiv1.UpdateStorageParams{AllContainers: &allContainers}
			_, err = client.UpdateStorageWithBodyWithResponse(ctx, "logs", params, "application/merge-patch+json", strings.NewReader("{}"))
			failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
			if field, present := failure.Details()["field"]; present || !strings.Contains(failure.Error(), "s3 Bucket") {
				t.Errorf("patch logs with all_containers: got %q (field %v), want unread-settings refusal with no field", failure.Error(), field)
			}

			_, err = patchCloudAccount(t, client, "lab-aws", `{"name": "changed"}`)
			wantRefusalNaming(t, "change the cloud account", err, `"oci"`)
		})
	}

	if after := storedSettings(t, database); after != stored {
		t.Errorf("stored settings after the reads and refusals = %s, want %s", after, stored)
	}
}

// TestAnUnknownProviderIsRefusedOnCreate adds a cloud account and a Bucket
// of a provider this binary does not know and finds each refused as before
// the schema left the provider open.
func TestAnUnknownProviderIsRefusedOnCreate(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)

	_, err := client.AddCloudAccountWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"name": "lab-oci", "provider": "oci"}`))
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if failure.Error() != `"provider" is not aws, gcp or azure` {
		t.Errorf("cloud account refusal = %q", failure.Error())
	}

	slug := "archive"
	_, _, err = record.backend.Service.AddBucket(t.Context(), storage.NewBucket{Provider: "r2", Name: "example-archive", Slug: &slug})
	if err == nil || err.Error() != `unknown bucket provider "r2"` {
		t.Errorf("bucket refusal = %v", err)
	}
	if accounts := listCloudAccounts(t, client); len(accounts) != 0 {
		t.Errorf("cloud accounts after the refusals = %+v", accounts)
	}
}

// TestABucketOfAnUnknownProviderCanBeRemoved removes a Bucket a newer
// binary gave a provider this binary does not know, and finds it removed
// as one of a known provider is: the answer shows it, and the record no
// longer holds it.
func TestABucketOfAnUnknownProviderCanBeRemoved(t *testing.T) {
	ctx := t.Context()
	client := localClient(t, unknownProviderRecord(t))

	removed, err := client.RemoveStorageWithResponse(ctx, "archive", nil)
	if err != nil || removed.JSON200 == nil {
		t.Fatalf("remove archive = %v %v", err, removed)
	}
	if slugOf(removed.JSON200.Storage) != "archive" || providerText(removed.JSON200.Storage.Protocol) != "r2" {
		t.Errorf("removed = %s of %s, want archive of r2", slugOf(removed.JSON200.Storage), providerText(removed.JSON200.Storage.Protocol))
	}

	listed, err := client.ListStorageWithResponse(ctx, nil)
	if err != nil || listed.JSON200 == nil || len(listed.JSON200.Items) != 0 {
		t.Fatalf("list storage after the removal = %v %v", err, listed)
	}
}

// TestACloudAccountOfAnUnknownProviderCanBeRemoved removes a cloud account
// a newer binary gave a provider this binary does not know, and finds it
// removed as one of a known provider is.
func TestACloudAccountOfAnUnknownProviderCanBeRemoved(t *testing.T) {
	client := localClient(t, unknownProviderRecord(t))

	removed, err := client.RemoveCloudAccountWithResponse(t.Context(), "lab-aws")
	if err != nil || removed.JSON200 == nil {
		t.Fatalf("remove the cloud account = %v %v", err, removed)
	}
	if removed.JSON200.Slug != "lab-aws" || removed.JSON200.Provider != "oci" {
		t.Errorf("removed = %s of %s, want lab-aws of oci", removed.JSON200.Slug, removed.JSON200.Provider)
	}
	if accounts := listCloudAccounts(t, client); len(accounts) != 0 {
		t.Errorf("cloud accounts after the removal = %+v", accounts)
	}
}

// TestACloudAccountWithAnUnknownSettingIsReadAndNotChanged gives an aws
// cloud account, as a newer binary of the same schema version could, a
// setting this binary does not know beside its profile. Through the client
// in process and over HTTP it is listed and shown with its profile, a
// change to it is INVALID_REQUEST naming no field, and its stored settings
// stay as they were, byte for byte.
func TestACloudAccountWithAnUnknownSettingIsReadAndNotChanged(t *testing.T) {
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	profile := "lab"
	account := storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: &profile}
	if _, _, err := unknownProviderService(store).AddCloudAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	stored := updateRecord(t, database, `UPDATE cloud_accounts SET settings = '{"aws_profile": "lab", "role_session":  "nightly"}'`)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	backend := Backend{Service: unknownProviderService(store), Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store}

	for name, client := range clients(t, NewHandler(backend)) {
		t.Run(name, func(t *testing.T) {
			accounts := listCloudAccounts(t, client)
			shown, err := client.GetCloudAccountWithResponse(ctx, "lab-aws")
			if err != nil || shown.JSON200 == nil || len(accounts) != 1 {
				t.Fatalf("list %+v, show %v %v", accounts, err, shown)
			}
			for _, account := range []apiv1.CloudAccount{accounts[0], *shown.JSON200} {
				if account.Provider != apiv1.CloudProviderAws || account.Aws == nil || account.Aws.Profile == nil || *account.Aws.Profile != profile {
					t.Errorf("cloud account = %+v, want aws with the profile %s", account, profile)
				}
			}

			_, err = patchCloudAccount(t, client, "lab-aws", `{"name": "changed"}`)
			wantRefusalNaming(t, "change the cloud account", err, "aws cloud account")
			var failure *apierr.Error
			if errors.As(err, &failure) && failure.Details()["field"] != nil {
				t.Errorf("refusal names the field %v", failure.Details()["field"])
			}
		})
	}

	if after := storedSettings(t, database); after != stored {
		t.Errorf("stored settings after the reads and refusals = %s, want %s", after, stored)
	}
}

// unknownProviderRecord is a record holding the Bucket archive of the
// provider r2, with no path, and the cloud account lab-aws of the provider
// oci, which no Bucket belongs to, as a newer binary could write them.
func unknownProviderRecord(t *testing.T) Backend {
	t.Helper()
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	slug, region := "archive", "eu-west-1"
	service := unknownProviderService(store)
	addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
	if _, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	giveUnknownProviders(t, database)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	return Backend{Service: unknownProviderService(store), Explore: teststorage.NewExplore(store, explore.Readers{}, nil), Store: store}
}

// giveUnknownProviders makes, in the closed record at database, what a
// newer binary could write: the Bucket example-archive of the provider r2
// and the cloud account of the provider oci, each with a setting this
// binary does not know, and a setting it does not know beside the settings
// of the Bucket example-logs. It returns the settings stored then.
func giveUnknownProviders(t *testing.T, database string) string {
	t.Helper()
	return updateRecord(t, database,
		`UPDATE bucket_bindings SET provider = 'r2', settings = '{"jurisdiction":  "eu"}' WHERE bucket_name = 'example-archive'`,
		`UPDATE bucket_bindings SET settings = substr(settings, 1, length(settings) - 1) || ', "checksum": "crc64"}' WHERE bucket_name = 'example-logs'`,
		`UPDATE cloud_accounts SET provider = 'oci', settings = '{"tenancy":  "ocid1.tenancy.oc1..example"}'`,
	)
}

// updateRecord runs statements, as a newer binary could, in the closed
// record at database, and returns the settings stored then.
func updateRecord(t *testing.T, database string, statements ...string) string {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	return storedSettings(t, database)
}

// storedSettings is the settings text of every Bucket and cloud account in
// the record at database, as stored.
func storedSettings(t *testing.T, database string) string {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var settings string
	query := `SELECT group_concat(settings, ' | ') FROM (SELECT settings FROM bucket_bindings UNION ALL SELECT settings FROM cloud_accounts)`
	if err := db.QueryRowContext(t.Context(), query).Scan(&settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

// providerText is the provider a Bucket is shown with, or <none>.
func providerText(provider *string) string {
	if provider == nil {
		return "<none>"
	}
	return *provider
}

// unknownProviderService is the storage service over store, without a
// machine to read Filesystems on.
func unknownProviderService(store *sqlite.Store) *storage.Service {
	return teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
}

// wantRefusalNaming fails unless err is the INVALID_REQUEST refusal of a
// change to a record this binary cannot write again, whose message holds
// names.
func wantRefusalNaming(t *testing.T, operation string, err error, names string) {
	t.Helper()
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if !strings.Contains(failure.Error(), names) {
		t.Errorf("%s: refusal %q does not name %s", operation, failure.Error(), names)
	}
}
