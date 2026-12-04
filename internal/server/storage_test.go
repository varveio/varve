// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// storageRecord is the test record with three Buckets beside work: the S3
// bucket archive of the cloud account lab-aws, the GCS bucket results and
// the Azure container images.
type storageRecord struct {
	testRecord
	account string
}

func newStorageRecord(t *testing.T) storageRecord {
	t.Helper()
	ctx := t.Context()
	record := newTestRecord(t)
	service := record.backend.Service

	accountSlug, profile := "lab-aws", "lab-readonly"
	account, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Lab AWS", Slug: &accountSlug, Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: &profile})
	if err != nil {
		t.Fatal(err)
	}
	archive, region := "archive", "eu-west-1"
	location, locationType := "us", "multi-region"
	eastus, kind, redundancy := "eastus", "StorageV2", "LRS"
	for _, bucket := range []storage.NewBucket{
		{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &archive, Region: &region, CloudAccount: &account.ID},
		{Provider: storage.BucketProviderGCS, Name: "results", Region: &location, LocationType: &locationType},
		{Provider: storage.BucketProviderAzure, Name: "images", StorageAccount: "mediastore", Region: &eastus, AccountKind: &kind, Redundancy: &redundancy},
	} {
		addTestBucket(t, service, bucket)
	}

	return storageRecord{testRecord: record, account: extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String()}
}

// jsonText is value encoded as JSON.
func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantJSON fails unless value encodes as want, compared as JSON values.
func wantJSON(t *testing.T, value any, want string) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got, expected any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !sameJSON(t, got, expected) {
		t.Fatalf("got\n%s\nwant\n%s", data, want)
	}
}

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
				"description": null, "tags": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, work.CreatedAt)+`, "updated_at": `+jsonText(t, work.UpdatedAt)+`,
				"pricing": null, "settings": {"machine_id": "`+machineID+`", "path": `+quote(record.root)+`, "marker_required": false, "boot_volume_group": null`+volumeMember+`},
				"protocol": null, "cloud_account_id": null}`)

			archive := items["archive"]
			wantJSON(t, archive, `{
				"id": "`+archive.ID+`", "slug": "archive", "kind": "bucket", "uri": "s3://example-archive",
				"description": null, "tags": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, archive.CreatedAt)+`, "updated_at": `+jsonText(t, archive.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{},"price_basis":"provider","rates_as_of":"2026-11-24","region":"eu-west-1","service":"aws-s3"}, "protocol": "s3", "cloud_account_id": "`+record.account+`",
				"settings": {"bucket": "example-archive", "region": "eu-west-1", "endpoint_url": null, "path_style": false, "profile": null}}`)

			results := items["results"]
			wantJSON(t, results, `{
				"id": "`+results.ID+`", "slug": "results", "kind": "bucket", "uri": "gs://results",
				"description": null, "tags": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, results.CreatedAt)+`, "updated_at": `+jsonText(t, results.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{"location_type":"multi-region"},"price_basis":"provider","rates_as_of":"2026-11-24","region":"us","service":"gcp-gcs"}, "protocol": "gcs", "cloud_account_id": null,
				"settings": {"bucket": "results", "location": "us", "location_type": "multi-region", "data_locations": null}}`)

			images := items["images"]
			wantJSON(t, images, `{
				"id": "`+images.ID+`", "slug": "images", "kind": "bucket", "uri": "az://mediastore/images",
				"description": null, "tags": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
				"created_at": `+jsonText(t, images.CreatedAt)+`, "updated_at": `+jsonText(t, images.UpdatedAt)+`,
				"pricing": {"currency":"USD","dimensions":{"account_kind":"StorageV2","hierarchical_namespace":"false","redundancy":"LRS"},"price_basis":"provider","rates_as_of":"2026-11-24","region":"eastus","service":"azure-blob"}, "protocol": "azure_blob", "cloud_account_id": null,
				"settings": {"storage_account": "mediastore", "container": "images", "region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"}}`)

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

// slugOf is a storage's slug, "" for a Filesystem that has none.
func slugOf(storage apiv1.Storage) string {
	if storage.Slug == nil {
		return ""
	}

	return *storage.Slug
}

func filesystemSettings(t *testing.T, st apiv1.Storage) apiv1.FilesystemSettings {
	t.Helper()
	settings, err := st.Settings.AsFilesystemSettings()
	if err != nil {
		t.Fatalf("decode filesystem settings: %v", err)
	}
	return settings
}
