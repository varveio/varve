// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

// patch applies body to the storage and fails unless it is answered 200.
func (record patchRecord) patch(t *testing.T, storageParam, body string) map[string]any {
	t.Helper()
	status, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+storageParam, body)
	if status != http.StatusOK {
		t.Fatalf("patch %s %s: %d %v", storageParam, body, status, answer)
	}
	return answer
}

// get reads the storage and fails unless it is answered 200.
func (record patchRecord) get(t *testing.T, storageParam string) map[string]any {
	t.Helper()
	status, answer := record.serve(t, http.MethodGet, "/api/v1/storage/"+storageParam, "")
	if status != http.StatusOK {
		t.Fatalf("get %s: %d %v", storageParam, status, answer)
	}
	return answer
}

// wantRefused fails unless body is refused with status, code and details,
// and every storage of the record reads as it did before.
func (record patchRecord) wantRefused(t *testing.T, storageParam, body string, status int, code, details string) {
	t.Helper()
	before := record.all(t)
	got, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+storageParam, body)
	failure, _ := answer["error"].(map[string]any)
	if got != status || failure["code"] != code {
		t.Fatalf("patch %s %s: got %d %v, want %d %s", storageParam, body, got, answer, status, code)
	}
	wantJSON(t, failure["details"], details)
	wantJSON(t, record.all(t), jsonText(t, before))
}

// all is every storage of the record as listStorage answers it.
func (record patchRecord) all(t *testing.T) map[string]any {
	t.Helper()
	status, answer := record.serve(t, http.MethodGet, "/api/v1/storage", "")
	if status != http.StatusOK {
		t.Fatalf("list: %d %v", status, answer)
	}
	return answer
}

// without is storage with the named members left out.
func without(storage map[string]any, members ...string) map[string]any {
	kept := map[string]any{}
	for name, value := range storage {
		kept[name] = value
	}
	for _, name := range members {
		delete(kept, name)
	}
	return kept
}

func TestUpdateBucketSettings(t *testing.T) {
	record := newPatchRecord(t)
	before := record.get(t, "archive")

	edited := record.patch(t, "archive", `{"description": " Results kept after a project ends ", "tags": {"tier": " cold "}, "options": {"profile": "lab-readonly"}}`)
	wantJSON(t, []any{edited["description"], edited["tags"], edited["options"]}, `["Results kept after a project ends", {"tier": "cold"}, {"region": "eu-west-1", "profile": "lab-readonly"}]`)
	wantJSON(t, without(edited, "description", "tags", "options", "updated_at"), jsonText(t, without(before, "description", "tags", "options", "updated_at")))
	if edited["updated_at"] == before["updated_at"] {
		t.Fatalf("updated_at stayed %v", before["updated_at"])
	}
	wantJSON(t, record.get(t, "archive"), jsonText(t, edited))

	// A region is corrected within its AWS partition; one in another
	// partition is another bucket.
	record.patch(t, "archive", `{"options": {"region": "eu-central-1"}}`)
	record.wantRefused(t, "archive", `{"options": {"region": "cn-north-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`)
	record.wantRefused(t, "archive", `{"options": {"region": "eu_west_1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`)
	record.wantRefused(t, "archive", `{"options": {"profile": "lab readonly"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.profile"}`)
	removed := record.patch(t, "archive", `{"options": {"profile": null}}`)
	wantJSON(t, removed["options"], `{"region": "eu-central-1"}`)

	// An option is given as its protocol's type, and one the Bucket cannot
	// do without, or that says which Bucket it is, stays.
	paying := record.patch(t, "archive", `{"options": {"requester_pays": true}}`)
	wantJSON(t, paying["options"], `{"region": "eu-central-1", "requester_pays": true}`)
	for _, refused := range []struct{ options, field string }{
		{`{"requester_pays": "true"}`, "options.requester_pays"},
		{`{"region": true}`, "options.region"},
		{`{"region": null}`, "options.region"},
		{`{"endpoint_url": "https://minio.lab.example"}`, "options.endpoint_url"},
		{`{"zebra": "x"}`, "options.zebra"},
	} {
		record.wantRefused(t, "archive", `{"options": `+refused.options+`}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "`+refused.field+`"}`)
	}
	unpaid := record.patch(t, "archive", `{"options": {"requester_pays": null}}`)
	wantJSON(t, unpaid["options"], `{"region": "eu-central-1"}`)

	// A bucket at an endpoint is in no partition: its region is a setting.
	create := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(`{"slug": "archive-lab", "uri": "s3://example-archive", "options": {"region": "us-east-1", "endpoint_url": "https://minio.lab.example:9000"}}`))
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	record.handler.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	lab := record.patch(t, "archive-lab", `{"options": {"region": "cn-north-1"}}`)
	wantJSON(t, lab["options"], `{"region": "cn-north-1", "endpoint_url": "https://minio.lab.example:9000", "path_style": true}`)

	// A GCS bucket's location is stated with its type.
	results := record.patch(t, "results", `{"pricing_settings": {"location": "nam4", "location_type": "dual-region"}}`)
	wantJSON(t, results["pricing_settings"], `{"location": "nam4", "location_type": "dual-region"}`)
	if results["live_listing"] != true {
		t.Errorf("results live_listing = %v, want true", results["live_listing"])
	}
	record.wantRefused(t, "results", `{"pricing_settings": {"location": null}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.location_type"}`)
	record.wantRefused(t, "results", `{"pricing_settings": {"location_type": "zone"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.location_type"}`)
	cleared := record.patch(t, "results", `{"pricing_settings": {"location": null, "location_type": null}}`)
	wantJSON(t, cleared["pricing_settings"], `null`)
	record.patch(t, "results", `{"pricing_settings": {"location": "nam4", "location_type": "dual-region"}}`)
	if whole := record.patch(t, "results", `{"pricing_settings": null}`); whole["pricing_settings"] != nil || whole["pricing"] != nil {
		t.Errorf("results with its pricing settings removed = %v, pricing %v, want null for both", whole["pricing_settings"], whole["pricing"])
	}
	record.wantRefused(t, "results", `{"pricing_settings": {"data_locations": ["us-east1", "us-west1"]}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.data_locations"}`)

	// An Azure container is read live as any Bucket is, and its pricing is
	// three facts stated together.
	if live := record.patch(t, "images", `{"live_listing": true}`); live["live_listing"] != true {
		t.Errorf("images live_listing = %v, want true", live["live_listing"])
	}
	record.wantRefused(t, "images", `{"pricing_settings": {"region": null}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.region"}`)
	record.wantRefused(t, "images", `{"pricing_settings": {"redundancy": "XRS"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.redundancy"}`)
	images := record.patch(t, "images", `{"pricing_settings": {"region": "WestEurope", "redundancy": "ZRS"}}`)
	wantJSON(t, images["pricing_settings"], `{"region": "westeurope", "account_kind": "StorageV2", "redundancy": "ZRS"}`)

	// A service container is edited through the slug it was given.
	status, answer := (bucketRecord{handler: record.handler}).create(t, `{"slug": "website", "uri": "az://mediastore/$web"}`)
	if status != http.StatusCreated {
		t.Fatalf("create $web: %d %v", status, answer)
	}
	if website := record.patch(t, "website", `{"live_listing": true}`); website["live_listing"] != true {
		t.Errorf("website live_listing = %v, want true", website["live_listing"])
	}

	// A Bucket can be read live, and can stop being.
	listed := record.patch(t, "archive", `{"live_listing": true}`)
	if listed["live_listing"] != true {
		t.Fatalf("live_listing = %v", listed["live_listing"])
	}
}

// TestUpdateStorageRefusesAnotherKindsMembers refuses, naming it, a member
// the kind of storage does not take, an empty one included, and an option or
// a pricing setting the Bucket's protocol does not have.
func TestUpdateStorageRefusesAnotherKindsMembers(t *testing.T) {
	record := newPatchRecord(t)
	for _, test := range []struct {
		storage string
		body    string
		field   string
	}{
		{"archive", `{"filesystem": {"path": "/mnt/archive"}}`, "filesystem"},
		{"archive", `{"filesystem": {}}`, "filesystem"},
		{"archive", `{"pricing_settings": {"location": "us"}}`, "pricing_settings.location"},
		{"archive", `{"pricing_settings": {"redundancy": null}}`, "pricing_settings.redundancy"},
		{"images", `{"options": {"profile": "lab-readonly"}}`, "options.profile"},
		{"images", `{"options": {"profile": null}}`, "options.profile"},
		{"results", `{"pricing_settings": {"region": "eastus"}}`, "pricing_settings.region"},
		{"work", `{"cloud_account_id": null}`, "cloud_account_id"},
		{"work", `{"options": {}}`, "options"},
		{"work", `{"slug": "disk", "pricing_settings": {"location": "us"}}`, "pricing_settings"},
		{"work", `{"pricing_settings": null}`, "pricing_settings"},
	} {
		record.wantRefused(t, test.storage, test.body, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "`+test.field+`"}`)
	}
}

func TestUpdateStorageCloudAccount(t *testing.T) {
	record := newPatchRecord(t)
	ctx := t.Context()
	gcpSlug := "lab-gcp"
	added, _, err := record.backend.Service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "Lab GCP", Slug: &gcpSlug, Provider: storage.CloudProviderGCP})
	if err != nil {
		t.Fatal(err)
	}
	gcp := extid.ID{Type: extid.CloudAccount, Payload: added.ID}.String()

	missing := extid.ID{Type: extid.CloudAccount, Payload: extid.Payload{9}}.String()
	record.wantRefused(t, "archive", `{"cloud_account_id": "`+gcp+`"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)
	record.wantRefused(t, "archive", `{"cloud_account_id": "lab-gcp"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)
	record.wantRefused(t, "archive", `{"cloud_account_id": "bk_`+strings.TrimPrefix(record.account, "ca_")+`"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "cloud_account_id"}`)
	record.wantRefused(t, "archive", `{"cloud_account_id": "`+missing+`"}`, http.StatusNotFound, "CLOUD_ACCOUNT_NOT_FOUND", `{"cloud_account": "`+missing+`"}`)

	unlinked := record.patch(t, "archive", `{"cloud_account_id": null}`)
	if unlinked["cloud_account_id"] != nil {
		t.Fatalf("cloud_account_id = %v, want null", unlinked["cloud_account_id"])
	}
	record.patch(t, "results", `{"cloud_account_id": null}`)
	linked := record.patch(t, "results", `{"cloud_account_id": "`+gcp+`"}`)
	if linked["cloud_account_id"] != gcp {
		t.Fatalf("cloud_account_id = %v, want %s", linked["cloud_account_id"], gcp)
	}
	relinked := record.patch(t, "archive", `{"cloud_account_id": "`+record.account+`"}`)
	if relinked["cloud_account_id"] != record.account {
		t.Fatalf("cloud_account_id = %v, want %s", relinked["cloud_account_id"], record.account)
	}
}

// TestUpdateStorageWritesNothingRefused applies a patch whole or not at
// all: a refused member anywhere leaves every other member unwritten, a
// move of a Filesystem included, which is not built.
func TestUpdateStorageWritesNothingRefused(t *testing.T) {
	record := newPatchRecord(t)
	for _, test := range []struct {
		storage string
		body    string
		status  int
		code    string
		details string
	}{
		{"archive", `{"slug": "cold", "tags": {"tier": "cold"}, "options": {"region": "cn-north-1"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.region"}`},
		{"work", `{"slug": "disk", "description": "Scratch", "filesystem": {"path": "/mnt/work2"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`},
		{"work", `{"description": "a\u0000b"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "description"}`},
		{"work", `{"description": " "}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "description"}`},
		{"work", `{"tags": {"site": " "}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "tags.site"}`},
		{"work", `{"tags": {"site": "lab-3", "Team": "x"}}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "Team", "reason": "grammar"}`},
		{"work", `{"tags": {"varve.storage_slug": null}}`, http.StatusBadRequest, "INVALID_KEY", `{"key": "varve.storage_slug", "reason": "reserved"}`},
		{"work", `{"slug": "Disk"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`},
		{"work", `{"slug": "s3"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`},
		{"work", `{"slug": "fs_d6jc2s8fctc5g3p2m7g0"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`},
		{"work", `{"live_listing": null}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "live_listing"}`},
		{"work", `null`, http.StatusBadRequest, "INVALID_REQUEST", `{}`},
		{"nowhere", `{"description": "x"}`, http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "nowhere"}`},
		{"bk_00000000000000000000", `{}`, http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "bk_00000000000000000000"}`},
	} {
		record.wantRefused(t, test.storage, test.body, test.status, test.code, test.details)
	}
}

// TestUpdateFilesystemRoot edits a Filesystem's description, tags and live
// listing, which are those of its root; a patch that changes nothing
// writes nothing.
func TestUpdateFilesystemRoot(t *testing.T) {
	record := newPatchRecord(t)
	before := record.get(t, "work")

	tagged := record.patch(t, "work", `{"description": "Scratch disk", "tags": {"site": "lab-2", "owner": "dana"}, "live_listing": false}`)
	wantJSON(t, []any{tagged["description"], tagged["tags"], tagged["live_listing"]}, `["Scratch disk", {"site": "lab-2", "owner": "dana"}, false]`)
	wantJSON(t, without(tagged, "description", "tags", "live_listing", "updated_at"), jsonText(t, without(before, "description", "tags", "live_listing", "updated_at")))

	client := testLocalClient(t, record.handler)
	root, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: ""})
	if err != nil || root.JSON200 == nil {
		t.Fatalf("get root: %v", err)
	}
	wantJSON(t, []any{root.JSON200.Description, root.JSON200.Tags}, `["Scratch disk", {"site": "lab-2", "owner": "dana"}]`)

	// The tags not named stay; null removes one, and the description.
	renamed := record.patch(t, "work", `{"description": null, "tags": {"site": "lab-3", "owner": null}}`)
	wantJSON(t, []any{renamed["description"], renamed["tags"]}, `[null, {"site": "lab-3"}]`)

	// Nothing to change: the same answer, and updated_at stays.
	for _, body := range []string{`{}`, `{"slug": "work", "tags": {"site": "lab-3", "owner": null}, "live_listing": false, "description": null}`, `{"filesystem": {}}`} {
		same := record.patch(t, "work", body)
		wantJSON(t, same, jsonText(t, renamed))
	}

	cleared := record.patch(t, "work", `{"tags": null}`)
	wantJSON(t, cleared["tags"], `{}`)
}

func TestRenameStorage(t *testing.T) {
	record := newPatchRecord(t)
	ctx := t.Context()
	client := testLocalClient(t, record.handler)
	archive := record.get(t, "archive")
	results := record.get(t, "results")
	archiveID, err := extid.ParseStorageID(archive["id"].(string))
	if err != nil {
		t.Fatal(err)
	}

	// A path in the Bucket, with what a person wrote on it.
	tag := "atlas"
	if _, err := client.RegisterPathWithResponse(ctx, "archive", apiv1.CreatePathRequest{Path: "atlas/2026/", Description: wire.Of("Atlas results"), Tags: wire.Of(map[string]*string{"project": &tag})}); err != nil {
		t.Fatal(err)
	}
	originalPath, err := client.GetPathWithResponse(ctx, "archive", &apiv1.GetPathParams{Path: "atlas/2026/"})
	if err != nil || originalPath.JSON200 == nil {
		t.Fatalf("get path: %v", err)
	}

	// Varve's own folder of archive, inside the Filesystem work, and two
	// rows that only look like it: another storage's folder, and a tag a
	// person could write.
	now := time.Now()
	store := record.store
	own := "inventories/" + archiveID.String()
	other := "inventories/" + results["id"].(string)
	for path, tags := range map[string]map[string]string{
		own:     {"varve.storage_id": archiveID.String(), "varve.storage_slug": "archive"},
		other:   {"varve.storage_id": results["id"].(string), "varve.storage_slug": "archive"},
		"notes": {"bucket": "archive"},
	} {
		if _, err := store.ApplyRegistrationsAtomically(ctx, record.id, []storage.RegistrationWrite{{Path: path, Input: storage.RegisterPathInput{Tags: tags}}}, now); err != nil {
			t.Fatal(err)
		}
	}

	// Another storage's slug, and a machine's, are in use.
	record.wantRefused(t, "archive", `{"slug": "results"}`, http.StatusConflict, "SLUG_IN_USE", `{"slug": "results", "resource": "bucket", "id": "`+results["id"].(string)+`"}`)
	machines, err := client.ListMachinesWithResponse(ctx, nil)
	if err != nil || machines.JSON200 == nil || len(machines.JSON200.Items) != 1 {
		t.Fatalf("list machines: %v", err)
	}
	machine := machines.JSON200.Items[0]
	record.wantRefused(t, "archive", `{"slug": "`+machine.Slug+`"}`, http.StatusConflict, "SLUG_IN_USE", `{"slug": "`+machine.Slug+`", "resource": "machine", "id": "`+machine.ID+`"}`)

	// Its own slug again changes nothing.
	wantJSON(t, record.patch(t, "archive", `{"slug": "archive"}`), jsonText(t, archive))

	cold := record.patch(t, archiveID.String(), `{"slug": "cold"}`)
	if cold["slug"] != "cold" {
		t.Fatalf("slug = %v", cold["slug"])
	}
	wantJSON(t, without(cold, "slug", "updated_at"), jsonText(t, without(archive, "slug", "updated_at")))
	wantJSON(t, record.get(t, "cold"), jsonText(t, cold))

	// The path in the Bucket is as it was, to the last digit.
	moved, err := client.GetPathWithResponse(ctx, "cold", &apiv1.GetPathParams{Path: "atlas/2026/"})
	if err != nil || moved.JSON200 == nil {
		t.Fatalf("get path: %v", err)
	}
	wantJSON(t, moved.JSON200, string(originalPath.Body))

	// The one thing that follows the slug is varve.storage_slug on the
	// storage's own folder.
	wantTags := func(path string, want map[string]string) {
		t.Helper()
		shown, err := client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: path})
		if err != nil || shown.JSON200 == nil {
			t.Fatalf("get %s: %v", path, err)
		}
		wantJSON(t, shown.JSON200.Tags, jsonText(t, want))
	}
	wantTags(own, map[string]string{"varve.storage_id": archiveID.String(), "varve.storage_slug": "cold"})
	wantTags(other, map[string]string{"varve.storage_id": results["id"].(string), "varve.storage_slug": "archive"})
	wantTags("notes", map[string]string{"bucket": "archive"})

	// The old slug names nothing, and is free for another: results takes
	// it and gives it back, and its own folder follows it each time.
	record.wantRefused(t, "archive", `{}`, http.StatusNotFound, "STORAGE_NOT_FOUND", `{"storage": "archive"}`)
	record.patch(t, "results", `{"slug": "archive"}`)
	record.patch(t, "archive", `{"slug": "gcs-results"}`)
	wantTags(other, map[string]string{"varve.storage_id": results["id"].(string), "varve.storage_slug": "gcs-results"})
	wantTags(own, map[string]string{"varve.storage_id": archiveID.String(), "varve.storage_slug": "cold"})
}

// TestStorageBodiesRefuseARepeatedMember refuses a member, or a tag's key,
// given twice, at its exact path, whichever occurrence holds what the
// contract refuses, and writes nothing.
func TestStorageBodiesRefuseARepeatedMember(t *testing.T) {
	record := newPatchRecord(t)
	record.wantRefused(t, "archive", `{"slug": null, "slug": "cold"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)
	record.wantRefused(t, "archive", `{"tags": {"team": "ops", "team": "lab"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "tags.team"}`)
	record.wantRefused(t, "archive", `{"options": {"profile": "a", "profile": null}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "options.profile"}`)

	before := record.all(t)
	create := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(`{"slug": "logs", "tags": {"team": null, "team": "ops"}, "uri": "s3://example-logs", "options": {"region": "eu-west-1"}}`))
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	record.handler.ServeHTTP(created, create)
	var answer map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	failure, _ := answer["error"].(map[string]any)
	if created.Code != http.StatusBadRequest || failure["code"] != "INVALID_REQUEST" {
		t.Fatalf("create: %d %s, want 400 INVALID_REQUEST", created.Code, created.Body)
	}
	wantJSON(t, failure["details"], `{"field": "tags.team"}`)
	wantJSON(t, record.all(t), jsonText(t, before))
}

// TestStorageBodiesRefuseWhatFollowsTheValue refuses a body with more than
// white space after its JSON value, and writes nothing.
func TestStorageBodiesRefuseWhatFollowsTheValue(t *testing.T) {
	record := newPatchRecord(t)
	record.wantRefused(t, "archive", `{"slug": "cold"} {}`, http.StatusBadRequest, "INVALID_REQUEST", `{}`)
	record.wantRefused(t, "archive", `{"slug": "cold"}x`, http.StatusBadRequest, "INVALID_REQUEST", `{}`)
	record.patch(t, "archive", "{\"slug\": \"cold\"} \n\t")

	before := record.all(t)
	create := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(`{"slug": "logs", "uri": "s3://example-logs", "options": {"region": "eu-west-1"}} {}`))
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	record.handler.ServeHTTP(created, create)
	if created.Code != http.StatusBadRequest || !strings.Contains(created.Body.String(), `"INVALID_REQUEST"`) {
		t.Fatalf("create: %d %s, want 400 INVALID_REQUEST", created.Code, created.Body)
	}
	wantJSON(t, record.all(t), jsonText(t, before))
}

// TestUpdateGCSRefusesAnEmptyListOfRegions refuses data_locations: [] on a
// configurable dual-region, whose two regions stay.
func TestUpdateGCSRefusesAnEmptyListOfRegions(t *testing.T) {
	record := newPatchRecord(t)
	create := httptest.NewRequest(http.MethodPost, "/api/v1/storage", strings.NewReader(`{"slug": "pair", "uri": "gs://example-pair", "pricing_settings": {"location": "us", "location_type": "dual-region", "data_locations": ["us-east4", "us-central1"]}}`))
	create.Header.Set("Content-Type", "application/json")
	created := httptest.NewRecorder()
	record.handler.ServeHTTP(created, create)
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}

	record.wantRefused(t, "pair", `{"pricing_settings": {"data_locations": []}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "pricing_settings.data_locations"}`)
	cleared := record.patch(t, "pair", `{"pricing_settings": {"data_locations": null}}`)
	wantJSON(t, cleared["pricing_settings"], `{"location": "us", "location_type": "dual-region"}`)
}

// TestUpdateFilesystemWithoutASlug applies a patch that leaves a
// Filesystem without a slug, and one that gives it its first; a slug cannot
// be taken away again.
func TestUpdateFilesystemWithoutASlug(t *testing.T) {
	record := newPatchRecord(t)
	ctx := t.Context()
	added, err := record.backend.Service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil || added.Resource.Filesystem.Slug != nil {
		t.Fatalf("add without a slug = (%+v, %v)", added, err)
	}
	id := added.Resource.ID().String()
	client := testLocalClient(t, record.handler)
	rootPath := func() string {
		t.Helper()
		shown, err := client.GetPathWithResponse(ctx, id, &apiv1.GetPathParams{Path: ""})
		if err != nil || shown.JSON200 == nil {
			t.Fatalf("get root: %v %s", err, shown.Body)
		}
		return jsonText(t, []any{shown.JSON200.Description, shown.JSON200.Tags})
	}
	described := record.patch(t, id, `{"description": "Scratch"}`)
	wantJSON(t, []any{described["slug"], described["description"]}, `[null, "Scratch"]`)
	if root := rootPath(); root != `["Scratch",{}]` {
		t.Fatalf("root after the patch = %s, want the description", root)
	}

	named := record.patch(t, id, `{"slug": "scratch"}`)
	wantJSON(t, []any{named["id"], named["slug"], named["description"]}, `["`+id+`", "scratch", "Scratch"]`)
	record.wantRefused(t, id, `{"slug": null}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "slug"}`)
}

// TestUpdateStorageRefusesAnEmptyPath refuses filesystem.path "" as the
// schema does, on any storage, and a path that is no folder as the move
// does.
func TestUpdateStorageRefusesAnEmptyPath(t *testing.T) {
	record := newPatchRecord(t)
	for _, storageParam := range []string{"work", "archive"} {
		record.wantRefused(t, storageParam, `{"filesystem": {"path": ""}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)
	}
	record.wantRefused(t, "work", `{"filesystem": {"path": "/mnt/work2"}}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)
}

// TestListStorageWithoutSlugsPagesEachOnce lists two Filesystems that have
// no slug before the named storage, in the order of their IDs, and pages
// through them one at a time so that each is answered exactly once.
func TestListStorageWithoutSlugsPagesEachOnce(t *testing.T) {
	record := newPatchRecord(t)
	ctx := t.Context()
	now := time.Now().UTC()
	for _, payload := range []byte{2, 1} {
		locator := fileuri.FromPath(t.TempDir())
		if _, err := record.store.AddFilesystem(ctx, storage.FilesystemAddition{
			Record:  storage.FilesystemRecord{ID: extid.Payload{payload}, CurrentLocator: locator, DeclaredLocator: locator, CreatedAt: now, UpdatedAt: now},
			Now:     now,
			Judge:   func(*storage.Resource, storage.FilesystemByID) (bool, error) { return false, nil },
			Recheck: func(context.Context) error { return nil },
		}); err != nil {
			t.Fatal(err)
		}
	}

	var listed []string
	target := "/api/v1/storage?limit=1"
	for target != "" {
		status, page := record.serve(t, http.MethodGet, target, "")
		if status != http.StatusOK {
			t.Fatalf("GET %s = %d %v", target, status, page)
		}
		for _, item := range page["items"].([]any) {
			storage := item.(map[string]any)
			name := storage["id"]
			if storage["slug"] != nil {
				name = storage["slug"]
			}
			listed = append(listed, name.(string))
		}
		target = ""
		if cursor, ok := page["next_cursor"].(string); ok {
			target = "/api/v1/storage?limit=1&cursor=" + cursor
		}
	}

	wantJSON(t, listed, `["fs_04000000000000000000", "fs_08000000000000000000", "archive", "images", "results", "work"]`)
}

func TestRemoveStorageReturnsSelectedInventory(t *testing.T) {
	record := newPatchRecord(t)
	inventory := (&testRecord{backend: record.backend, store: record.store}).useInventory(t, record.id)

	updated := record.patch(t, "work", `{"live_listing":false}`)
	receipt, _ := updated["inventory_use"].(map[string]any)
	if receipt == nil || receipt["published_at"] == nil || receipt["put_in_use_at"] != receipt["published_at"] {
		t.Fatalf("inventory_use = %v, want the receipt of the inventory put in use", updated["inventory_use"])
	}
	wantJSON(t, without(receipt, "published_at", "put_in_use_at"), `{"location":"/listings/`+record.id.String()+`/09","manifest_digest":"sha256:`+strings.Repeat("09", 32)+`"}`)

	removedStatus, removed := record.serve(t, http.MethodDelete, "/api/v1/storage/work?force=true", "")
	if removedStatus != http.StatusOK {
		t.Fatalf("delete = %d %v", removedStatus, removed)
	}
	snapshot := removed["storage"].(map[string]any)
	if snapshot["inventory_id"] != extid.NewInventoryID(inventory).String() {
		t.Fatalf("delete storage snapshot lacks the selected inventory ID: %v", snapshot)
	}
	wantJSON(t, snapshot["inventory_use"], jsonText(t, receipt))
}

// TestUpdateStorageCopiesAzurePricing patches the Azure container images
// with all_containers false and then true: false leaves its sibling in the
// storage account as it was, and true gives the sibling the pricing the
// answer shows, read back as stored. Storage's
// TestUpdateStorageWithAllContainers holds which containers take what, and
// the record's conformance suite (Resources/AzurePricing) that they take
// it in one transaction.
func TestUpdateStorageCopiesAzurePricing(t *testing.T) {
	record := newPatchRecord(t)
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderAzure, Namespace: "mediastore", Name: "videos"})
	videos := record.get(t, "videos")

	record.patch(t, "images?all_containers=false", `{"pricing_settings": {"region":"centralus"}}`)
	wantJSON(t, record.get(t, "videos"), jsonText(t, videos))

	updated := record.patch(t, "images?all_containers=true", `{"pricing_settings": {"redundancy":"ZRS"}}`)
	wantJSON(t, updated, jsonText(t, record.get(t, "images")))
	const pricing = `{"service":"azure-blob","region":"centralus","dimensions":{"account_kind":"StorageV2","hierarchical_namespace":"false","redundancy":"ZRS"},"currency":"USD","rates_as_of":"2026-11-24","price_basis":"assumed"}`
	wantJSON(t, updated["pricing"], pricing)
	sibling := record.get(t, "videos")
	wantJSON(t, sibling["pricing_settings"], `{"region":"centralus","account_kind":"StorageV2","redundancy":"ZRS"}`)
	wantJSON(t, sibling["pricing"], pricing)
}

func TestUpdateStorageRefusesAllContainersOnOtherStorage(t *testing.T) {
	record := newPatchRecord(t)
	for _, slug := range []string{"work", "archive", "results"} {
		t.Run(slug, func(t *testing.T) {
			target := slug + "?all_containers=true"
			record.wantRefused(t, target, `{"description":"changed"}`, http.StatusBadRequest, "INVALID_REQUEST", `{"field":"all_containers"}`)
		})
	}
}

// Null beside other members, on a storage with no inventory in use,
// changes nothing but those members.
func TestUpdateStorageInventoryNullWithNoneInUse(t *testing.T) {
	record := newPatchRecord(t)
	want := record.get(t, "work")
	want["description"] = "Updated"

	answer := record.patch(t, "work", `{"inventory_id":null,"description":"Updated"}`)
	wantJSON(t, without(answer, "updated_at"), jsonText(t, without(want, "updated_at")))
}

func TestUpdateStorageWithoutInventoryID(t *testing.T) {
	record := newPatchRecord(t)
	want := record.get(t, "work")
	want["description"] = "Updated"

	answer := record.patch(t, "work", `{"description":"Updated"}`)
	wantJSON(t, without(answer, "updated_at"), jsonText(t, without(want, "updated_at")))
	wantJSON(t, record.get(t, "work"), jsonText(t, answer))
}

// TestMoveFilesystem moves a Filesystem to the top of another mount,
// checking in the contract's order, and writes nothing to the disk: a
// refused move changes nothing, and a made one keeps every registered
// path's path.
func TestMoveFilesystem(t *testing.T) {
	record := newDiskRecord(t, "one", "two", "three", "four")
	record.creates.volumeID = &testFilesystemVolumeID
	one, two, three, four := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two"), filepath.Join(record.dir, "three"), filepath.Join(record.dir, "four")
	work := storageOf(record.add(t, body(`"slug": "work", `+folder(record.path(t, "one/lab"))), http.StatusCreated))
	id := work["id"].(string)
	machine := work["filesystem"].(map[string]any)["machine_id"].(string)
	scratch := storageOf(record.add(t, body(`"slug": "scratch", `+folder(three)), http.StatusCreated))
	marker := func(top string) string { return filepath.Join(top, ".varveio-fs") }
	move := func(path string) string { return `{"filesystem": {"path": ` + quote(path) + `}}` }

	// Not the top of a mount, or not a folder.
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(record.path(t, "two/sub")), http.StatusConflict, "NOT_A_MOUNT",
		`{"path": `+quote(filepath.Join(two, "sub"))+`, "mount_path": `+quote(two)+`, "path_in_mount": "sub"}`)
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move("two"), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)

	// Its own place is no move.
	status, same := record.serve(t, http.MethodPatch, "/api/v1/storage/work", move(one+"/"))
	if status != http.StatusOK {
		t.Fatalf("own place: %d %v", status, same)
	}
	wantJSON(t, same, jsonText(t, work))

	// Another Filesystem's place, whatever marker is there.
	putMarker(t, three, id+"\n")
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(three), http.StatusConflict, "STORAGE_CONFLICT",
		`{"storage_id": "`+scratch["id"].(string)+`", "slug": "scratch", "field": "filesystem.path"}`)

	// A marker that is not work's own.
	putMarker(t, two, scratch["id"].(string)+"\n")
	failure := record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "recorded_elsewhere", "marker_path": `+quote(marker(two))+`, "marker_id": "`+scratch["id"].(string)+`",
		"found_path": `+quote(two)+`, "storage_id": "`+scratch["id"].(string)+`", "slug": "scratch", "machine_id": "`+machine+`",
		"recorded_path": `+quote(three)+`}`)
	if message := failure["message"].(string); message == "" {
		t.Fatal("no message")
	}
	putMarker(t, two, "fs_d6jc2s8fctc5g3p2m7g0\n")
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "unknown_id", "marker_path": `+quote(marker(two))+`, "marker_id": "fs_d6jc2s8fctc5g3p2m7g0", "found_path": `+quote(two)+`}`)
	removeMarker(t, two)
	testtemp.Symlink(t, marker(three), marker(two))
	record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "unreadable", "marker_path": `+quote(marker(two))+`, "marker_id": null, "found_path": `+quote(two)+`}`)
	removeMarker(t, two)

	// No marker, and work requires none: moved on the caller's word, with
	// the rest of the patch, and nothing written to the disk.
	moved := record.patchOK(t, "work", `{"slug": "disk", "filesystem": {"path": `+quote(two)+`}}`)
	wantJSON(t, []any{moved["id"], moved["slug"], moved["uri"], moved["filesystem"]},
		`["`+id+`", "disk", `+quote(fileuri.FromPath(two))+`, {"machine_id": "`+machine+`", "path": `+quote(two)+`, "marker_required": false, "boot_volume_group": null, "volume_id": `+wantFilesystemVolumeID+`}]`)
	if record.marker(t, two) != "" || record.marker(t, one) != "" {
		t.Fatal("the move wrote a marker")
	}
	_, lab := record.serve(t, http.MethodGet, "/api/v1/storage/disk/path?path=lab", "")
	wantJSON(t, lab["path"], `"lab"`)

	// work's own marker at the new place: moved, and requiring it from then
	// on; the old place's marker is never looked at, present or absent.
	putMarker(t, one, id+"\n")
	putMarker(t, four, id+"\n")
	backHome := record.patchOK(t, "disk", move(four))
	wantJSON(t, backHome["filesystem"].(map[string]any)["marker_required"], `true`)
	removeMarker(t, four)
	putMarker(t, two, id+"\n")
	wantJSON(t, record.patchOK(t, "disk", move(two))["filesystem"].(map[string]any)["path"], quote(two))

	// No marker where a Filesystem that requires its own is moved: refused,
	// with the old place's marker present or not.
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move(four), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "missing", "marker_path": `+quote(marker(four))+`, "marker_id": null, "found_path": `+quote(four)+`, "storage_id": "`+id+`", "slug": "disk"}`)
	removeMarker(t, two)
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move(four), http.StatusConflict, "MARKER_CONFLICT",
		`{"reason": "missing", "marker_path": `+quote(marker(four))+`, "marker_id": null, "found_path": `+quote(four)+`, "storage_id": "`+id+`", "slug": "disk"}`)

	// A Filesystem of another machine, before any disk of the server's is
	// looked at: even a path that is no folder here.
	record.moveToOtherMachine(t, id)
	record.refused(t, http.MethodPatch, "/api/v1/storage/disk", move("/no/such/folder"), http.StatusConflict, "ON_OTHER_MACHINE",
		`{"machine_id": "`+record.machineOf(t, id)+`", "storage_id": "`+id+`"}`)
}

// TestMoveFilesystemToAnotherVolume moves a Filesystem to mounts of volumes
// with and without IDs. A known volume that is not its own is refused, with its
// marker or without; an add repeated at its own place records a volume that
// has its marker, and only that one.
func TestMoveFilesystemToAnotherVolume(t *testing.T) {
	record := newDiskRecord(t, "one", "two")
	one, two := filepath.Join(record.dir, "one"), filepath.Join(record.dir, "two")
	other := storage.VolumeID{Kind: testFilesystemVolumeID.Kind, Value: "0f0f0f0f-1111-4222-8333-444444444444"}
	const wantOther = `{"kind":"fs_uuid","value":"0f0f0f0f-1111-4222-8333-444444444444"}`
	add := body(`"slug": "work", ` + folder(one))
	record.creates.noVolumeID = true
	id := storageOf(record.add(t, add, http.StatusCreated))["id"].(string)
	move := func(path string) string { return `{"filesystem": {"path": ` + quote(path) + `}}` }
	work := func() map[string]any {
		t.Helper()
		_, stored := record.serve(t, http.MethodGet, "/api/v1/storage/work", "")
		return stored
	}
	refusedMove := func(state string) {
		t.Helper()
		before := work()
		failure := record.refused(t, http.MethodPatch, "/api/v1/storage/work", move(two), http.StatusBadRequest, "INVALID_REQUEST", `{"field": "filesystem.path"}`)
		if message := failure["message"].(string); !strings.Contains(message, "whose volume is not the one recorded for the Filesystem work") || !strings.Contains(message, one) {
			t.Errorf("%s: message = %q", state, message)
		}
		wantJSON(t, work(), jsonText(t, before))
	}
	volume := func(answer map[string]any) any { return answer["filesystem"].(map[string]any)["volume_id"] }

	// The add saw no volume ID: a move records the one it finds.
	wantJSON(t, volume(work()), `null`)
	record.creates.volumeID = &testFilesystemVolumeID
	wantJSON(t, volume(record.patchOK(t, "work", move(two))), wantFilesystemVolumeID)
	wantJSON(t, volume(record.patchOK(t, "work", move(one))), wantFilesystemVolumeID)

	// Another volume, and a repeat that finds no marker on it.
	record.creates.volumeID = &other
	refusedMove("without a marker")
	wantJSON(t, volume(storageOf(record.add(t, add, http.StatusOK))), wantFilesystemVolumeID)

	// The marker names work on both: only the repeat records the volume.
	putMarker(t, two, id+"\n")
	refusedMove("with its marker")
	putMarker(t, one, id+"\n")
	wantJSON(t, volume(storageOf(record.add(t, add, http.StatusOK))), wantOther)
	wantJSON(t, volume(record.patchOK(t, "work", move(two))), wantOther)

	// A volume whose ID is not known is not compared, and changes nothing.
	record.creates.volumeID = nil
	wantJSON(t, volume(record.patchOK(t, "work", move(one))), wantOther)
	wantJSON(t, volume(storageOf(record.add(t, add, http.StatusOK))), wantOther)
}

// TestNoMarkerOnAnotherVolume mounts another disk where a Filesystem is
// recorded and asks for its marker, by a repeated add and by
// writeStorageMarker, with force and without. A marker written there would
// make the next add record the other disk, so each is refused and names both
// volumes. The marker that a person puts there replaces the disk.
func TestNoMarkerOnAnotherVolume(t *testing.T) {
	record := newDiskRecord(t, "one")
	one := filepath.Join(record.dir, "one")
	other := storage.VolumeID{Kind: testFilesystemVolumeID.Kind, Value: "0f0f0f0f-1111-4222-8333-444444444444"}
	const wantOther = `{"kind":"fs_uuid","value":"0f0f0f0f-1111-4222-8333-444444444444"}`
	add, addMarked := body(folder(one)), body(folder(one, `"write_marker": true`))
	volume := func(answer map[string]any) any { return answer["filesystem"].(map[string]any)["volume_id"] }

	record.creates.volumeID = &testFilesystemVolumeID
	id := storageOf(record.add(t, body(`"slug": "work", `+folder(one)), http.StatusCreated))["id"].(string)

	refused := func(target, request, details string) {
		t.Helper()
		failure := record.refused(t, http.MethodPost, target, request, http.StatusBadRequest, "INVALID_REQUEST", details)
		for _, part := range []string{testFilesystemVolumeID.Value, other.Value, id, filepath.Join(one, ".varveio-fs")} {
			if message := failure["message"].(string); !strings.Contains(message, part) {
				t.Errorf("%s %s: message %q does not name %s", target, request, message, part)
			}
		}
		if got := record.marker(t, one); got != "" {
			t.Fatalf("%s %s wrote the marker %q", target, request, got)
		}
	}
	record.creates.volumeID = &other
	refused("/api/v1/storage", addMarked, `{"field": "filesystem.write_marker"}`)
	refused("/api/v1/storage/work/marker", "", `{}`)
	refused("/api/v1/storage/work/marker", `{"force": true}`, `{}`)
	wantJSON(t, volume(storageOf(record.add(t, add, http.StatusOK))), wantFilesystemVolumeID)

	putMarker(t, one, id+"\n")
	wantJSON(t, volume(storageOf(record.add(t, addMarked, http.StatusOK))), wantOther)

	// It requires its marker now, and force does not put it on a third disk.
	removeMarker(t, one)
	record.creates.volumeID = &testFilesystemVolumeID
	refused("/api/v1/storage/work/marker", `{"force": true}`, `{}`)
	record.creates.volumeID = &other
	if status, answer := record.serve(t, http.MethodPost, "/api/v1/storage/work/marker", `{"force": true}`); status != http.StatusOK {
		t.Fatalf("a marker on the recorded volume = %d %v", status, answer)
	}
}

// TestAWrittenMarkerRecordsTheFirstVolume adds a Filesystem whose volume had
// no ID, then repeats the add with a marker where the volume has one: the
// written marker counts as one found, and the volume is recorded.
func TestAWrittenMarkerRecordsTheFirstVolume(t *testing.T) {
	record := newDiskRecord(t, "one")
	one := filepath.Join(record.dir, "one")
	record.creates.noVolumeID = true
	record.add(t, body(folder(one)), http.StatusCreated)
	record.creates.volumeID = &testFilesystemVolumeID
	written := record.add(t, body(folder(one, `"write_marker": true`)), http.StatusOK)
	wantJSON(t, storageOf(written)["filesystem"].(map[string]any)["volume_id"], wantFilesystemVolumeID)
	wantJSON(t, written["marker"].(map[string]any)["outcome"], `"written"`)
}

// patchOK applies a patch and fails unless it is answered 200.
func (record diskRecord) patchOK(t *testing.T, storageParam, patch string) map[string]any {
	t.Helper()
	status, answer := record.serve(t, http.MethodPatch, "/api/v1/storage/"+storageParam, patch)
	if status != http.StatusOK {
		t.Fatalf("patch %s %s: %d %v", storageParam, patch, status, answer)
	}
	return answer
}

// TestMoveFilesystemOffTheBootDataVolume moves a Filesystem recorded with a
// boot volume group to an ordinary mount: the group, and with it the
// firmlinks, stays behind.
func TestMoveFilesystemOffTheBootDataVolume(t *testing.T) {
	record := newDiskRecord(t, "Data", "disk")
	data := storageOf(record.add(t, body(`"slug": "data", `+folder(record.path(t, "Data"))), http.StatusCreated))
	id := data["id"].(string)
	group := `{"root": "/", "firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`
	if _, err := record.db(t).Exec(`UPDATE storages SET boot_volume_group = ? WHERE storage_id = ?`, group, storageValue(t, id)); err != nil {
		t.Fatal(err)
	}
	_, recorded := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	wantJSON(t, recorded["filesystem"].(map[string]any)["boot_volume_group"], `{"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`)

	record.patchOK(t, "data", `{"filesystem": {"path": `+quote(filepath.Join(record.dir, "disk"))+`}}`)
	_, moved := record.serve(t, http.MethodGet, "/api/v1/storage/"+id, "")
	wantJSON(t, moved["filesystem"].(map[string]any)["boot_volume_group"], `null`)
}

// TestUpdateReaderWhileTheServerLists refuses to make the client the reader
// of a Bucket the server is listing, writes any other patch of it, and makes
// the change once the listing has ended
// (api/v1/spec/api/updateStorage.md#a-new-reader).
func TestUpdateReaderWhileTheServerLists(t *testing.T) {
	record := newDeleteRecord(t)
	id, err := extid.ParseStorageID(record.get(t, "archive")["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	listing, created, err := record.store.InsertPendingInventory(t.Context(), storage.PendingInventory{
		ID: extid.Payload{0xa0, 1}, StorageID: id, RequestedAt: time.Now().UTC(),
	})
	if err != nil || !created {
		t.Fatalf("insert pending inventory = (%t, %v)", created, err)
	}

	record.wantRefused(t, "archive", `{"reader": "client", "description": "kept"}`, http.StatusConflict, "INVENTORY_ACTIVE",
		`{"storage_id": "`+id.String()+`", "inventory_id": "`+extid.NewInventoryID(listing.ID).String()+`"}`)
	if patched := record.patch(t, "archive", `{"reader": "server", "description": "kept"}`); patched["description"] != "kept" {
		t.Errorf("a patch that keeps the reader = %v, want it written", patched)
	}

	settled, _, err := record.store.SettleListing(t.Context(), storage.ListingSettlement{
		ID: listing.ID, StorageID: id, Attempt: *listing.Attempt, Status: storage.InventoryFailed, FinishedAt: time.Now().UTC(),
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED"}, By: storage.SettledByWrite,
	}, "", func(storage.OwnFolderPlace, storage.ListedStorage) []storage.OwnFolderRow { return nil })
	if err != nil || !settled {
		t.Fatalf("settle the listing = (%t, %v)", settled, err)
	}
	if patched := record.patch(t, "archive", `{"reader": "client"}`); patched["reader"] != "client" {
		t.Errorf("the reader after the listing ended = %v, want client", patched["reader"])
	}
}
