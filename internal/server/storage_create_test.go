// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
)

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
	return serveJSON(t, record.handler, http.MethodPost, "/api/v1/storage", body)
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
		"cloud_account_id": "`+record.aws+`", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`)
	if status != http.StatusCreated {
		t.Fatalf("s3: %d %v", status, s3)
	}
	storageS3 := s3["storage"].(map[string]any)
	wantJSON(t, s3, `{"created": true, "registration_result": null, "marker": null, "storage": {
		"id": "`+storageS3["id"].(string)+`", "slug": "archive", "kind": "bucket", "uri": "s3://example-archive",
		"description": "Results kept", "tags": {"site": "lab-2"}, "attributes": {}, "live_listing": true, "inventory_retention": "two", "anonymous": false, "reader": "server", "inventory_id": null, "inventory_use": null,
		"created_at": "`+storageS3["created_at"].(string)+`", "updated_at": "`+storageS3["created_at"].(string)+`",
		"protocol": "s3", "cloud_account_id": "`+record.aws+`",
		"filesystem": null, "options": {"region": "eu-west-1"}, "pricing_settings": null,
		"pricing": {"currency":"USD","dimensions":{},"price_basis":"provider","rates_as_of":"2026-11-24","region":"eu-west-1","service":"aws-s3"}}}`)
	if !strings.HasPrefix(storageS3["id"].(string), "bk_") {
		t.Fatalf("id = %v", storageS3["id"])
	}
	wantJSON(t, json.RawMessage(record.show(t, "archive")), jsonText(t, storageS3))

	// Without a slug a Bucket takes its name, and a location nobody stated
	// is null.
	status, gcs := record.create(t, `{"uri": "gs://example-results"}`)
	if status != http.StatusCreated {
		t.Fatalf("gcs: %d %v", status, gcs)
	}
	storageGCS := gcs["storage"].(map[string]any)
	wantJSON(t, []any{storageGCS["slug"], storageGCS["uri"], storageGCS["options"], storageGCS["pricing_settings"]}, `["example-results", "gs://example-results",
		{}, null]`)

	status, located := record.create(t, `{"slug": "pair", "uri": "gs://example-pair", "pricing_settings": {"location": "US", "location_type": "dual-region",
		"data_locations": ["US-EAST4", "us-central1"]}}`)
	if status != http.StatusCreated {
		t.Fatalf("gcs located: %d %v", status, located)
	}
	wantJSON(t, located["storage"].(map[string]any)["pricing_settings"], `{"location": "us", "location_type": "dual-region",
		"data_locations": ["us-central1", "us-east4"]}`)

	status, azure := record.create(t, `{"slug": "media", "uri": "az://mediastore/images", "pricing_settings": {
		"region": "EastUS", "account_kind": "StorageV2", "redundancy": "LRS"}}`)
	if status != http.StatusCreated {
		t.Fatalf("azure: %d %v", status, azure)
	}
	storageAzure := azure["storage"].(map[string]any)
	wantJSON(t, []any{storageAzure["uri"], storageAzure["live_listing"], storageAzure["options"], storageAzure["pricing_settings"]}, `["az://mediastore/images", true,
		{}, {"region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"}]`)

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
		"uri": "s3://example-archive", "options": {"region": "eu-west-1", "path_style": true}}`
	if status, answer := record.create(t, first); status != http.StatusCreated {
		t.Fatalf("first: %d %v", status, answer)
	}
	before := record.show(t, "archive")

	// A repeat that states less, or the same, adds nothing and changes
	// nothing.
	for _, body := range []string{
		first,
		`{"uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`,
		`{"tags": {"team": "vision"}, "live_listing": true, "uri": "s3://example-archive", "options": {"region": "eu-west-1", "path_style": true}}`,
	} {
		status, answer := record.create(t, body)
		if status != http.StatusOK || answer["created"] != false {
			t.Fatalf("%s: %d %v", body, status, answer)
		}
		wantJSON(t, answer["storage"], before)
	}

	// The first member that differs is named, in the contract's order.
	for _, body := range []string{
		`{"slug": "results", "uri": "gs://example-results", "pricing_settings": {"location": "us", "location_type": "multi-region"}}`,
		`{"slug": "media", "uri": "az://mediastore/images", "pricing_settings": {"region": "eastus", "account_kind": "StorageV2", "redundancy": "LRS"}}`,
	} {
		if status, answer := record.create(t, body); status != http.StatusCreated {
			t.Fatalf("%s: %d %v", body, status, answer)
		}
	}
	for _, test := range []struct{ slug, body, field string }{
		{"archive", `{"slug": "second", "description": "Other", "uri": "s3://example-archive", "options": {"region": "eu-central-1"}}`, "slug"},
		{"archive", `{"description": "Other", "uri": "s3://example-archive", "options": {"region": "eu-central-1"}}`, "description"},
		{"archive", `{"live_listing": false, "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`, "live_listing"},
		{"archive", `{"cloud_account_id": "` + record.aws + `", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`, "cloud_account_id"},
		{"archive", `{"tags": {"site": "lab-3"}, "uri": "s3://example-archive", "options": {"region": "eu-central-1"}}`, "options.region"},
		{"archive", `{"uri": "s3://example-archive", "options": {"region": "eu-west-1", "path_style": false}}`, "options.path_style"},
		{"archive", `{"uri": "s3://example-archive", "options": {"region": "eu-west-1", "profile": "lab-readonly"}}`, "options.profile"},
		{"archive", `{"tags": {"team": "other", "site": "lab-3"}, "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`, "tags.site"},
		{"archive", `{"tags": {"owner": "kim"}, "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`, "tags.owner"},
		{"results", `{"uri": "gs://example-results", "pricing_settings": {"location": "us", "location_type": "dual-region", "data_locations": ["us-central1", "us-east1"]}}`, "pricing_settings.location_type"},
		{"media", `{"uri": "az://mediastore/images", "pricing_settings": {"region": "eastus", "account_kind": "StorageV2", "redundancy": "GRS"}}`, "pricing_settings.redundancy"},
	} {
		var shown map[string]any
		if err := json.Unmarshal([]byte(record.show(t, test.slug)), &shown); err != nil {
			t.Fatal(err)
		}
		record.wantRefusal(t, test.body, http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+shown["id"].(string)+`", "slug": "`+test.slug+`", "field": "`+test.field+`"}`)
	}

	// A request is a good one before it is compared: a cloud account the
	// Bucket cannot belong to is refused as such, never a conflict.
	record.wantRefusal(t, `{"cloud_account_id": "`+record.gcp+`", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`,
		http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)
	record.wantRefusal(t, `{"cloud_account_id": "ca_00000000000000000000", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`,
		http.StatusNotFound, "CLOUD_ACCOUNT_NOT_FOUND", `{"cloud_account": "ca_00000000000000000000"}`)
	record.wantRefusal(t, `{"slug": "S", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`,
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
		{`{"slug": "archive", "uri": "s3://example-archive", "options": {"region": "eu-west-1"}}`, http.StatusCreated, "archive"},
		// Another region of the partition is a setting, not another bucket.
		{`{"uri": "s3://example-archive", "options": {"region": "us-east-1"}}`, http.StatusConflict, ""},
		{`{"slug": "archive-cn", "uri": "s3://example-archive", "options": {"region": "cn-north-1"}}`, http.StatusCreated, "archive-cn"},
		{`{"slug": "archive-gov", "uri": "s3://example-archive", "options": {"region": "us-gov-west-1"}}`, http.StatusCreated, "archive-gov"},
		{`{"slug": "archive-lab", "uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "https://minio.lab.example:9000", "path_style": true}}`, http.StatusCreated, "archive-lab"},
		// One endpoint however it is spelled; the region at an endpoint is
		// a setting, and it differs.
		{`{"uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "HTTPS://MinIO.Lab.Example:9000//"}}`, http.StatusOK, "archive-lab"},
		{`{"slug": "archive-443", "uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "https://minio.lab.example:443/s3/"}}`, http.StatusCreated, "archive-443"},
		{`{"uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "https://minio.lab.example/s3"}}`, http.StatusOK, "archive-443"},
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
		return `{"uri": "s3://` + name + `", "options": {"region": "us-east-1"}}`
	}

	record.wantRefusal(t, bucket("Example_Bucket"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "Example_Bucket", "reason": "invalid"}`)
	record.wantRefusal(t, bucket("s3"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "s3", "reason": "reserved"}`)
	record.wantRefusal(t, bucket("x"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "x", "reason": "reserved"}`)
	record.wantRefusal(t, bucket("work"), http.StatusBadRequest, "SLUG_REQUIRED", `{"resource": "bucket", "candidate": "work", "reason": "in_use"}`)
	record.wantRefusal(t, `{"slug": "work", "uri": "s3://other", "options": {"region": "us-east-1"}}`, http.StatusConflict, "SLUG_IN_USE",
		`{"slug": "work", "resource": "filesystem", "id": "`+record.id.String()+`"}`)
	for _, slug := range []string{"Upper", "az", "-dash", "bk_00000000000000000000"} {
		record.wantRefusal(t, `{"slug": "`+slug+`", "uri": "s3://other", "options": {"region": "us-east-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)
	}

	// A name that is a slug nobody has is the slug; a slug that is not a
	// reserved word, as "new" is not, is taken.
	if status, answer := record.create(t, bucket("example-archive")); status != http.StatusCreated || answer["storage"].(map[string]any)["slug"] != "example-archive" {
		t.Fatalf("%d %v", status, answer)
	}
	if status, answer := record.create(t, `{"slug": "new", "uri": "gs://other"}`); status != http.StatusCreated {
		t.Fatalf("%d %v", status, answer)
	}
}

func TestCreateBucketRequestBoundary(t *testing.T) {
	record := newBucketRecord(t)
	s3 := `"uri": "s3://example-archive", "options": {"region": "eu-west-1"}`
	for _, test := range []struct {
		body    string
		status  int
		code    string
		details string
	}{
		{`{"slug": "none"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "uri"}`},
		{`{` + s3 + `, "gcs": {"bucket": "other"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "gcs"}`},
		{`{"filesystem": {"path": "/mnt/no-such-folder"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{`{"refresh": false, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "refresh"}`},
		{`{"cloud_account_id": "lab-aws", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"cloud_account_id": "` + record.gcp + `", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"cloud_account_id": "` + record.aws + `", "uri": "s3://b", "options": {"region": "us-east-1", "endpoint_url": "https://minio.example"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		{`{"description": " ", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "description"}`},
		{`{"tags": {"site": " "}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "tags.site"}`},
		{`{"tags": {"Site": "x"}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "Site", "reason": "grammar"}`},
		{`{"tags": {"varve.in_use": "true"}, ` + s3 + `}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "varve.in_use", "reason": "reserved"}`},
		{`{"uri": "s3://b", "options": {"region": "eu_west_1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`},
		{`{"uri": "s3://b", "options": {"region": "us-east-1", "endpoint_url": "http://minio.example?token=private"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.endpoint_url"}`},
		{`{"uri": "gs://b", "pricing_settings": {"location": "us"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.location_type"}`},
		{`{"uri": "gs://b", "pricing_settings": {"location": "us", "location_type": "multi-region", "data_locations": ["us-east1", "us-west1"]}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.data_locations"}`},
		{`{"uri": "az://mediastore/images", "pricing_settings": {"region": "eastus"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.account_kind"}`},
		// A storage is one of a Bucket and a Filesystem.
		{`{` + s3 + `, "filesystem": {"path": "/mnt/lab"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem"}`},
		{`{"uri": "ftp://b"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "uri"}`},
		// An option is given as its protocol's type.
		{`{"uri": "s3://b", "options": {"region": "us-east-1", "path_style": "true"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.path_style"}`},
		{`{"uri": "s3://b", "options": {"region": true}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`},
		// An option or a pricing setting of another protocol, and a cloud
		// account ID of another type, are refused.
		{`{"uri": "s3://b", "options": {"region": "us-east-1"}, "pricing_settings": {"location": "us", "location_type": "region"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.location"}`},
		{`{"uri": "gs://b", "pricing_settings": {"redundancy": "LRS"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.redundancy"}`},
		{`{"uri": "s3://b", "options": {"region": "us-east-1", "location_type": "region"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.location_type"}`},
		{`{"uri": "s3://b", "options": {"region": "us-east-1", "storage_account": "acmedata"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.storage_account"}`},
		{`{"uri": "s3://b", "options": {"region": "us-east-1", "redundancy": "LRS"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.redundancy"}`},
		{`{"uri": "gs://b", "options": {"profile": "audit"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.profile"}`},
		{`{"uri": "az://mediastore/images", "options": {"endpoint_url": "https://example.test"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.endpoint_url"}`},
		{`{"uri": "az://mediastore/images", "options": {"profile": "audit"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.profile"}`},
		{`{"cloud_account_id": "bk_` + strings.TrimPrefix(record.aws, "ca_") + `", ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`},
		// The closed decoder: null, an unknown or case-folded member, a
		// required member left out, and a tag value of the wrong type.
		{`null`, http.StatusBadRequest, "INVALID_REQUEST", `{}`},
		{`{"refresh": null, ` + s3 + `}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "refresh"}`},
		{`{"uri": "s3://b", "options": {"Region": "eu-west-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.Region"}`},
		{`{"uri": "s3://b"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`},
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

// TestAnUnreadEndpointIsShownWithoutSecrets shows an endpoint that another
// version stored, and this one refuses, without a user, a query or a fragment.
func TestAnUnreadEndpointIsShownWithoutSecrets(t *testing.T) {
	protocol, _ := storage.ProtocolOf(storage.BucketProviderS3)
	for stored, want := range map[string]string{
		"https://store.example:9000/a":                             "https://store.example:9000/a",
		"https://user:secret@store.example?token=private#fragment": "https://store.example",
		"https://store.example/team@east":                          "https://store.example/team@east",
		"https://user:se/cr@et@store.example":                      "https://store.example",
		"user:secret@store.example":                                "store.example",
	} {
		if got := optionsToWire(protocol, map[string]string{storage.OptionEndpointURL: stored}); got[storage.OptionEndpointURL] != want {
			t.Errorf("endpoint shown for %q = %v, want %q", stored, got, want)
		}
	}
}

// TestCreateBucketFromAlias expands offline alias URIs into canonical S3
// Buckets, guarantees identical Bucket identity on repeated adds with canonical
// s3:// options, preserves caller overrides, enforces cloud account and endpoint
// policy after expansion, and refuses pending discovery aliases without
// overloading lookup_location.
func TestCreateBucketFromAlias(t *testing.T) {
	record := newBucketRecord(t)

	status, created := record.create(t, `{"uri": "t3://logs"}`)
	if status != http.StatusCreated {
		t.Fatalf("t3://logs: %d %v", status, created)
	}
	stored := created["storage"].(map[string]any)
	if stored["uri"] != "s3://logs" || stored["protocol"] != "s3" {
		t.Fatalf("stored = %v, want canonical s3://logs", stored)
	}
	wantJSON(t, stored["options"], `{"endpoint_url": "https://t3.storage.dev", "path_style": false, "region": "auto"}`)

	// Repeating with canonical s3:// and explicit Tigris options resolves to
	// the exact same Bucket identity.
	status, repeated := record.create(t, `{"uri": "s3://logs", "options": {"endpoint_url": "https://t3.storage.dev", "region": "auto", "path_style": false}}`)
	if status != http.StatusOK || repeated["created"] != false || repeated["storage"].(map[string]any)["id"] != stored["id"] {
		t.Fatalf("canonical repeat after t3:// = %d %v, want 200 created=false id=%v", status, repeated, stored["id"])
	}

	// Repeating with tigris:// also resolves to the exact same Bucket.
	status, repeatedTigris := record.create(t, `{"uri": "tigris://logs"}`)
	if status != http.StatusOK || repeatedTigris["created"] != false || repeatedTigris["storage"].(map[string]any)["id"] != stored["id"] {
		t.Fatalf("tigris:// repeat after t3:// = %d %v, want 200 created=false id=%v", status, repeatedTigris, stored["id"])
	}

	// Caller override on path_style is preserved and conflicts with recorded false.
	record.wantRefusal(t, `{"uri": "t3://logs", "options": {"path_style": true}}`, http.StatusConflict, "STORAGE_CONFLICT",
		`{"storage_id": "`+stored["id"].(string)+`", "slug": "logs", "field": "options.path_style"}`)

	// Caller override on path_style on a new Bucket stores true.
	status, override := record.create(t, `{"uri": "t3://logs-path-style", "options": {"path_style": true}}`)
	if status != http.StatusCreated {
		t.Fatalf("t3 override: %d %v", status, override)
	}
	wantJSON(t, override["storage"].(map[string]any)["options"], `{"endpoint_url": "https://t3.storage.dev", "path_style": true, "region": "auto"}`)

	// Cloud account attachment is refused because expanded alias has a custom endpoint.
	record.wantRefusal(t, `{"uri": "t3://cloud-acct-check", "cloud_account_id": "`+record.aws+`"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)

	// Pending aliases are refused on the API, including when lookup_location is true.
	for _, body := range []string{
		`{"uri": "b2://pending-b2"}`,
		`{"uri": "b2://pending-b2", "lookup_location": true}`,
		`{"uri": "r2://pending-r2"}`,
		`{"uri": "r2://pending-r2", "lookup_location": true}`,
	} {
		record.wantRefusal(t, body, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "uri"}`)
	}

	// Invalid option types or conflicting endpoints on aliases are refused.
	record.wantRefusal(t, `{"uri": "t3://bad-ep", "options": {"endpoint_url": "https://evil.example"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.endpoint_url"}`)
	record.wantRefusal(t, `{"uri": "t3://bad-type", "options": {"path_style": "false"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.path_style"}`)

	// Offline b2:// with explicit region expands to canonical B2 endpoint + path_style=true.
	status, b2Created := record.create(t, `{"uri": "b2://b2-logs", "options": {"region": "us-east-005"}}`)
	if status != http.StatusCreated {
		t.Fatalf("b2:// with region: %d %v", status, b2Created)
	}
	wantJSON(t, b2Created["storage"].(map[string]any)["options"], `{"endpoint_url": "https://s3.us-east-005.backblazeb2.com", "path_style": true, "region": "us-east-005"}`)
}
