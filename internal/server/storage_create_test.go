// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

func testLocalClient(t *testing.T, handler http.Handler) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// bucketRecord is the test record with the cloud accounts lab-aws and
// lab-gcp beside the Filesystem work.
type bucketRecord struct {
	testRecord
	handler http.Handler
	aws     string
	gcp     string
}

func newBucketRecord(t *testing.T) bucketRecord {
	t.Helper()
	record := newTestRecord(t)
	accounts := map[storage.CloudProvider]string{}
	for slug, provider := range map[string]storage.CloudProvider{"lab-aws": storage.CloudProviderAWS, "lab-gcp": storage.CloudProviderGCP} {
		account, _, err := record.backend.Service.AddCloudAccount(t.Context(), storage.NewCloudAccount{Name: slug, Slug: &slug, Provider: provider})
		if err != nil {
			t.Fatal(err)
		}
		accounts[provider] = extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String()
	}

	return bucketRecord{
		testRecord: record,
		handler:    responsecheck.Handler(t, NewHandler(record.backend)),
		aws:        accounts[storage.CloudProviderAWS],
		gcp:        accounts[storage.CloudProviderGCP],
	}
}

// create posts body to createStorage and answers the status and the decoded
// body as the wire carries them.
func (record bucketRecord) create(t *testing.T, body string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	record.handler.ServeHTTP(response, request)

	var decoded map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("%s: %v", response.Body, err)
	}
	return response.Code, decoded
}

// wantRefusal fails unless body was refused with status, code and details.
func (record bucketRecord) wantRefusal(t *testing.T, body string, status int, code string, details string) {
	t.Helper()
	got, answer := record.create(t, body)
	failure, _ := answer["error"].(map[string]any)
	if got != status || failure["code"] != code {
		t.Fatalf("%s: got %d %v, want %d %s", body, got, answer, status, code)
	}
	wantJSON(t, failure["details"], details)
}

// show reads one storage through getStorage, as JSON.
func (record bucketRecord) show(t *testing.T, storageParam string) string {
	t.Helper()
	client := testLocalClient(t, record.handler)
	shown, err := client.GetStorageWithResponse(t.Context(), storageParam)
	if err != nil {
		t.Fatal(err)
	}
	return string(shown.Body)
}

func TestCreateBucketOfEachProvider(t *testing.T) {
	record := newBucketRecord(t)

	status, s3 := record.create(t, `{"slug": "archive", "description": " Results kept ", "tags": {"site": " lab-2 "},
		"cloud_account_id": "`+record.aws+`", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("s3: %d %v", status, s3)
	}
	storageS3 := s3["storage"].(map[string]any)
	wantJSON(t, s3, `{"created": true, "registration_result": null, "marker": null, "storage": {
		"id": "`+storageS3["id"].(string)+`", "slug": "archive", "kind": "bucket", "uri": "s3://example-archive",
		"description": "Results kept", "tags": {"site": "lab-2"}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "inventory_id": null, "inventory_use": null,
		"created_at": "`+storageS3["created_at"].(string)+`", "updated_at": "`+storageS3["created_at"].(string)+`",
		"protocol": "s3", "cloud_account_id": "`+record.aws+`",
		"settings": {"bucket": "example-archive", "region": "eu-west-1", "endpoint_url": null, "path_style": false, "profile": null},
		"pricing": {"currency":"USD","dimensions":{},"price_basis":"provider","rates_as_of":"2026-11-24","region":"eu-west-1","service":"aws-s3"}}}`)
	if !strings.HasPrefix(storageS3["id"].(string), "bk_") {
		t.Fatalf("id = %v", storageS3["id"])
	}
	wantJSON(t, json.RawMessage(record.show(t, "archive")), jsonText(t, storageS3))

	// Without a slug a Bucket takes its name, and a location nobody stated
	// is null.
	status, gcs := record.create(t, `{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-results"}}`)
	if status != http.StatusCreated {
		t.Fatalf("gcs: %d %v", status, gcs)
	}
	storageGCS := gcs["storage"].(map[string]any)
	wantJSON(t, []any{storageGCS["slug"], storageGCS["uri"], storageGCS["settings"]}, `["example-results", "gs://example-results",
		{"bucket": "example-results", "location": null, "location_type": null, "data_locations": null}]`)

	status, located := record.create(t, `{"slug": "pair", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "example-pair", "location": "US", "location_type": "dual-region",
		"data_locations": ["US-EAST4", "us-central1"]}}`)
	if status != http.StatusCreated {
		t.Fatalf("gcs located: %d %v", status, located)
	}
	wantJSON(t, located["storage"].(map[string]any)["settings"], `{"bucket": "example-pair", "location": "us", "location_type": "dual-region",
		"data_locations": ["us-central1", "us-east4"]}`)

	status, azure := record.create(t, `{"slug": "media", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images",
		"region": "EastUS", "account_kind": "StorageV2", "redundancy": "LRS"}}`)
	if status != http.StatusCreated {
		t.Fatalf("azure: %d %v", status, azure)
	}
	storageAzure := azure["storage"].(map[string]any)
	wantJSON(t, []any{storageAzure["uri"], storageAzure["live_listing"], storageAzure["settings"]}, `["az://mediastore/images", true,
		{"storage_account": "mediastore", "container": "images", "region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"}]`)

	client := testLocalClient(t, record.handler)
	listed, err := client.ListStorageWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, item := range listed.JSON200.Items {
		slugs = append(slugs, slugOf(item))
	}
	if strings.Join(slugs, " ") != "archive example-results media pair work" {
		t.Fatalf("listed %v", slugs)
	}
}

func TestCreateBucketRepeat(t *testing.T) {
	record := newBucketRecord(t)
	first := `{"slug": "archive", "description": "Results", "tags": {"site": "lab-2", "team": "vision"},
		"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1", "path_style": true}}`
	if status, answer := record.create(t, first); status != http.StatusCreated {
		t.Fatalf("first: %d %v", status, answer)
	}
	before := record.show(t, "archive")

	// A repeat that states less, or the same, adds nothing and changes
	// nothing.
	for _, body := range []string{
		first,
		`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`,
		`{"tags": {"team": "vision"}, "live_listing": true, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1", "path_style": true}}`,
	} {
		status, answer := record.create(t, body)
		if status != http.StatusOK || answer["created"] != false {
			t.Fatalf("%s: %d %v", body, status, answer)
		}
		wantJSON(t, answer["storage"], before)
	}

	// The first member that differs is named, in the contract's order.
	var shown map[string]any
	if err := json.Unmarshal([]byte(before), &shown); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ body, field string }{
		{`{"slug": "second", "description": "Other", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-central-1"}}`, "slug"},
		{`{"description": "Other", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-central-1"}}`, "description"},
		{`{"live_listing": false, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`, "live_listing"},
		{`{"cloud_account_id": "` + record.aws + `", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`, "cloud_account_id"},
		{`{"tags": {"site": "lab-3"}, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-central-1"}}`, "settings.region"},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1", "path_style": false}}`, "settings.path_style"},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1", "profile": "lab-readonly"}}`, "settings.profile"},
		{`{"tags": {"team": "other", "site": "lab-3"}, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`, "tags.site"},
		{`{"tags": {"owner": "kim"}, "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`, "tags.owner"},
	} {
		record.wantRefusal(t, test.body, http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+shown["id"].(string)+`", "slug": "archive", "field": "`+test.field+`"}`)
	}

	// A request is a good one before it is compared: a cloud account the
	// Bucket cannot belong to is refused as such, never a conflict.
	record.wantRefusal(t, `{"cloud_account_id": "`+record.gcp+`", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`,
		http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)
	record.wantRefusal(t, `{"cloud_account_id": "ca_00000000000000000000", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`,
		http.StatusNotFound, "CLOUD_ACCOUNT_NOT_FOUND", `{"cloud_account": "ca_00000000000000000000"}`)
	record.wantRefusal(t, `{"slug": "S", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`,
		http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)

	wantJSON(t, json.RawMessage(record.show(t, "archive")), before)
}

func TestCreateBucketIdentity(t *testing.T) {
	record := newBucketRecord(t)
	for _, test := range []struct {
		body   string
		status int
		slug   string
	}{
		{`{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`, http.StatusCreated, "archive"},
		// Another region of the partition is a setting, not another bucket.
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1"}}`, http.StatusConflict, ""},
		{`{"slug": "archive-cn", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "cn-north-1"}}`, http.StatusCreated, "archive-cn"},
		{`{"slug": "archive-gov", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-gov-west-1"}}`, http.StatusCreated, "archive-gov"},
		{`{"slug": "archive-lab", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1", "endpoint_url": "https://minio.lab.example:9000", "path_style": true}}`, http.StatusCreated, "archive-lab"},
		// One endpoint however it is spelled; the region at an endpoint is
		// a setting, and it differs.
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1", "endpoint_url": "HTTPS://MinIO.Lab.Example:9000//"}}`, http.StatusOK, "archive-lab"},
		{`{"slug": "archive-443", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1", "endpoint_url": "https://minio.lab.example:443/s3/"}}`, http.StatusCreated, "archive-443"},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "us-east-1", "endpoint_url": "https://minio.lab.example/s3"}}`, http.StatusOK, "archive-443"},
	} {
		status, answer := record.create(t, test.body)
		if status != test.status {
			t.Fatalf("%s: %d %v", test.body, status, answer)
		}
		if test.slug != "" && answer["storage"].(map[string]any)["slug"] != test.slug {
			t.Fatalf("%s: %v", test.body, answer)
		}
	}
	shown := record.show(t, "archive-443")
	if !strings.Contains(shown, `"endpoint_url":"https://minio.lab.example/s3"`) {
		t.Fatalf("archive-443 = %s", shown)
	}
}

func TestCreateBucketSlug(t *testing.T) {
	record := newBucketRecord(t)
	bucket := func(name string) string {
		return `{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "` + name + `", "region": "us-east-1"}}`
	}

	record.wantRefusal(t, bucket("Example_Bucket"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "Example_Bucket", "reason": "invalid"}`)
	record.wantRefusal(t, bucket("s3"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "s3", "reason": "reserved"}`)
	record.wantRefusal(t, bucket("x"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "x", "reason": "reserved"}`)
	record.wantRefusal(t, bucket("work"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "work", "reason": "in_use"}`)
	record.wantRefusal(t, `{"slug": "work", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "other", "region": "us-east-1"}}`, http.StatusConflict, "SLUG_IN_USE",
		`{"slug": "work", "resource": "filesystem", "id": "`+record.id.String()+`"}`)
	for _, slug := range []string{"Upper", "az", "-dash", "bk_00000000000000000000"} {
		record.wantRefusal(t, `{"slug": "`+slug+`", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "other", "region": "us-east-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)
	}

	// A name that is a slug nobody has is the slug; a slug that is not a
	// reserved word, as "new" is not, is taken.
	if status, answer := record.create(t, bucket("example-archive")); status != http.StatusCreated || answer["storage"].(map[string]any)["slug"] != "example-archive" {
		t.Fatalf("%d %v", status, answer)
	}
	if status, answer := record.create(t, `{"slug": "new", "kind": "bucket", "protocol": "gcs", "settings": {"bucket": "other"}}`); status != http.StatusCreated {
		t.Fatalf("%d %v", status, answer)
	}
}

func TestCreateBucketRequestBoundary(t *testing.T) {
	record := newBucketRecord(t)
	s3 := `"kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-archive", "region": "eu-west-1"}`
	for _, test := range []struct {
		body    string
		status  int
		code    string
		details string
	}{
		{`{"slug": "none"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "kind"}`},
		{`{` + s3 + `, "gcs": {"bucket": "other"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "gcs"}`},
		{`{"kind": "filesystem", "settings": {"path": "/mnt/no-such-folder"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.path"}`},
		{`{"refresh": false, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "refresh"}`},
		{`{"cloud_account_id": "lab-aws", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"cloud_account_id": "` + record.gcp + `", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"cloud_account_id": "` + record.aws + `", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "us-east-1", "endpoint_url": "https://minio.example"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"description": " ", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "description"}`},
		{`{"tags": {"site": " "}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "tags.site"}`},
		{`{"tags": {"Site": "x"}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "Site", "reason": "grammar"}`},
		{`{"tags": {"varve.in_use": "true"}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "varve.in_use", "reason": "reserved"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "eu_west_1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.region"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "us-east-1", "endpoint_url": "http://minio.example?token=private"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.endpoint_url"}`},
		{`{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "b", "location": "us"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.location_type"}`},
		{`{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "b", "location": "us", "location_type": "multi-region", "data_locations": ["us-east1", "us-west1"]}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.data_locations"}`},
		{`{"kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images", "region": "eastus"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.account_kind"}`},
		// A member of another provider, and a cloud account ID of another
		// type, are refused on the wire.
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "us-east-1", "location_type": "region"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.location_type"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "us-east-1", "storage_account": "acmedata"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.storage_account"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "region": "us-east-1", "redundancy": "LRS"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.redundancy"}`},
		{`{"kind": "bucket", "protocol": "gcs", "settings": {"bucket": "b", "profile": "audit"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.profile"}`},
		{`{"kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images", "endpoint_url": "https://example.test"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.endpoint_url"}`},
		{`{"kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images", "profile": "audit"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.profile"}`},
		{`{"cloud_account_id": "bk_` + strings.TrimPrefix(record.aws, "ca_") + `", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		// The closed decoder: null, an unknown or case-folded member, a
		// required member left out, and a tag value of the wrong type.
		{`null`, http.StatusBadRequest, "INVALID_REQUEST", `{}`},
		{`{"refresh": null, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "refresh"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b", "Region": "eu-west-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.Region"}`},
		{`{"kind": "bucket", "protocol": "s3", "settings": {"bucket": "b"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "settings.region"}`},
		{`{"Name": "b", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "Name"}`},
		{`{"tags": {"team": 5}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "tags.team"}`},
	} {
		record.wantRefusal(t, test.body, test.status, test.code, test.details)
	}

	// None of the refusals added anything.
	client := testLocalClient(t, record.handler)
	listed, err := client.ListStorageWithResponse(t.Context(), nil)
	if err != nil || listed.JSON200.Total != 1 {
		t.Fatalf("listed %s, %v", listed.Body, err)
	}
}

// TestCreateAzureContainerKeepsOthers checks that a new container in the
// same storage account may omit pricing or give different pricing.
func TestCreateAzureContainerKeepsOthers(t *testing.T) {
	record := newBucketRecord(t)
	priced := `"region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"`
	if status, answer := record.create(t, `{"slug": "images", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "images", `+priced+`}}`); status != http.StatusCreated {
		t.Fatalf("%d %v", status, answer)
	}
	before := record.show(t, "images")

	for _, test := range []struct {
		body string
		want string
	}{
		{`{"kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "videos"}}`,
			`{"storage_account": "mediastore", "container": "videos", "region": null, "account_kind": null, "redundancy": null}`},
		{`{"kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "mediastore", "container": "clips", "region": "westus", "account_kind": "StorageV2", "redundancy": "LRS"}}`,
			`{"storage_account": "mediastore", "container": "clips", "region": "westus", "account_kind": "StorageV2", "redundancy": "LRS"}`},
	} {
		status, answer := record.create(t, test.body)
		if status != http.StatusCreated {
			t.Fatalf("%d %v", status, answer)
		}
		wantJSON(t, answer["storage"].(map[string]any)["settings"], test.want)
	}
	wantJSON(t, json.RawMessage(record.show(t, "images")), before)
	if status, answer := record.create(t, `{"slug": "logs", "kind": "bucket", "protocol": "azure_blob", "settings": {"storage_account": "otherstore", "container": "logs"}}`); status != http.StatusCreated {
		t.Fatalf("%d %v", status, answer)
	}
}
