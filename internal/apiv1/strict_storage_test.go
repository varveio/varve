// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
)

// TestStorageBodiesRefuseWhatTheContractDoesNot names, for every refusal
// one member causes, that member as the contract writes it.
func TestStorageBodiesRefuseWhatTheContractDoesNot(t *testing.T) {
	cases := []struct {
		name  string
		patch bool
		body  string
		field string
	}{
		{"create null body", false, `null`, ""},
		{"create array body", false, `[]`, ""},
		{"create folded name", false, `{"Slug":"a"}`, "Slug"},
		{"create unknown", false, `{"slug":"a","name":"b"}`, "name"},
		{"create null slug", false, `{"slug":null,"kind":"bucket","protocol":"gcs","settings":{"bucket":"lab"}}`, "slug"},
		{"create null refresh", false, `{"refresh":null,"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r"}}`, "refresh"},
		{"create wrong type", false, `{"live_listing":"yes","kind":"filesystem","settings":{"path":"/x"}}`, "live_listing"},
		{"create null tag", false, `{"tags":{"team":null},"kind":"filesystem","settings":{"path":"/x"}}`, "tags.team"},
		{"create wrong tag type", false, `{"tags":{"site":"x","team":5},"kind":"filesystem","settings":{"path":"/x"}}`, "tags.team"},
		{"create tags not object", false, `{"tags":"team","kind":"filesystem","settings":{"path":"/x"}}`, "tags"},
		{"create filesystem protocol", false, `{"settings":{"path":"/x"},"kind":"filesystem","protocol":null}`, "protocol"},
		{"create bucket requires protocol", false, `{"settings":{"bucket":"lab"},"kind":"bucket"}`, "protocol"},
		{"patch selector only", true, `{"kind":"filesystem"}`, "kind"},
		{"patch settings only", true, `{"settings":{}}`, "kind"},
		{"patch unknown protocol", true, `{"settings":{},"kind":"bucket","protocol":"future"}`, "protocol"},
		{"s3 null", false, `{"kind":"bucket","protocol":"s3","settings":null}`, "settings"},
		{"s3 not object", false, `{"kind":"bucket","protocol":"s3","settings":"b"}`, "settings"},
		{"s3 missing region", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b"}}`, "settings.region"},
		{"s3 folded region", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","Region":"r"}}`, "settings.Region"},
		{"s3 null profile", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r","profile":null}}`, "settings.profile"},
		{"s3 wrong region", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":5}}`, "settings.region"},
		{"gcs missing bucket", false, `{"kind":"bucket","protocol":"gcs","settings":{}}`, "settings.bucket"},
		{"gcs null location", false, `{"kind":"bucket","protocol":"gcs","settings":{"bucket":"b","location":null}}`, "settings.location"},
		{"azure missing container", false, `{"kind":"bucket","protocol":"azure_blob","settings":{"storage_account":"a"}}`, "settings.container"},
		{"create nested unknown first", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"example","region":"us-east-1","zebra":1},"aardvark":2}`, "settings.zebra"},
		{"create tags before nested unknown", false, `{"tags":[],"kind":"bucket","protocol":"gcs","settings":{"zebra":1}}`, "tags"},
		{"create tag type before nested unknown", false, `{"tags":{"team":1},"kind":"bucket","protocol":"gcs","settings":{"zebra":1}}`, "tags.team"},
		{"create unknown before nested required", false, `{"kind":"bucket","protocol":"s3","settings":{},"aardvark":2}`, "aardvark"},
		{"azure unknown", false, `{"kind":"bucket","protocol":"azure_blob","settings":{"storage_account":"a","container":"c","tier":"hot"}}`, "settings.tier"},
		{"filesystem missing path", false, `{"kind":"filesystem","settings":{}}`, "settings.path"},
		{"filesystem null marker", false, `{"kind":"filesystem","settings":{"path":"/x","write_marker":null}}`, "settings.write_marker"},
		{"filesystem null group", false, `{"kind":"filesystem","settings":{"path":"/x","boot_volume_group":null}}`, "settings.boot_volume_group"},
		{"filesystem group without firmlinks", false, `{"kind":"filesystem","settings":{"path":"/x","boot_volume_group":{}}}`, "settings.boot_volume_group.firmlinks"},
		{"filesystem group unknown", false, `{"kind":"filesystem","settings":{"path":"/x","boot_volume_group":{"firmlinks":[],"root":"/"}}}`, "settings.boot_volume_group.root"},
		{"filesystem firmlinks not an array", false, `{"kind":"filesystem","settings":{"path":"/x","boot_volume_group":{"firmlinks":{}}}}`, "settings.boot_volume_group.firmlinks"},
		{"filesystem firmlink missing a path", false, `{"kind":"filesystem","settings":{"path":"/x","boot_volume_group":{"firmlinks":[{"machine_path":"/a"}]}}}`, "settings.boot_volume_group.firmlinks[0].filesystem_path"},
		{"patch null body", true, `null`, ""},
		{"patch string body", true, `"x"`, ""},
		{"patch folded name", true, `{"Slug":"a"}`, "Slug"},
		{"patch null slug", true, `{"slug":null}`, "slug"},
		{"patch null live listing", true, `{"live_listing":null}`, "live_listing"},
		{"patch wrong slug", true, `{"slug":5}`, "slug"},
		{"patch wrong inventory ID type", true, `{"inventory_id":5}`, "inventory_id"},
		{"patch wrong tag type", true, `{"tags":{"site":null,"team":true}}`, "tags.team"},
		{"patch null s3", true, `{"kind":"bucket","protocol":"s3","settings":null}`, "settings"},
		{"patch null filesystem", true, `{"kind":"filesystem","settings":null}`, "settings"},
		{"patch null region", true, `{"kind":"bucket","protocol":"s3","settings":{"region":null}}`, "settings.region"},
		{"patch s3 bucket", true, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b"}}`, "settings.bucket"},
		{"patch s3 endpoint", true, `{"kind":"bucket","protocol":"s3","settings":{"endpoint_url":"https://x"}}`, "settings.endpoint_url"},
		{"patch null path", true, `{"kind":"filesystem","settings":{"path":null}}`, "settings.path"},
		{"patch gcs wrong regions", true, `{"kind":"bucket","protocol":"gcs","settings":{"data_locations":"us"}}`, "settings.data_locations"},
		{"create repeated tag", false, `{"tags":{"team":null,"team":"ops"}}`, "tags.team"},
		{"create repeated member", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r"},"slug":"a","slug":"b"}`, "slug"},
		{"create repeated nested", false, `{"kind":"bucket","protocol":"s3","settings":{"bucket":"b","region":"r","bucket":"c"}}`, "settings.bucket"},
		{"patch repeated slug", true, `{"slug":null,"slug":"cold"}`, "slug"},
		{"patch repeated escaped", true, `{"slug":"a","sl\u0075g":"b"}`, "slug"},
		{"patch repeated object", true, `{"kind":"bucket","protocol":"gcs","settings":{"location":"us"},"settings":{}}`, "settings"},
		{"patch repeated nested", true, `{"kind":"bucket","protocol":"gcs","settings":{"location":null,"location":"us"}}`, "settings.location"},
		{"patch repeated tag", true, `{"tags":{"team":"a","team":null}}`, "tags.team"},
		{"patch empty path", true, `{"kind":"filesystem","settings":{"path":""}}`, "settings.path"},
		{"patch nested unknown first", true, `{"kind":"bucket","protocol":"gcs","settings":{"zebra":1},"aardvark":2}`, "settings.zebra"},
		{"patch tags before nested unknown", true, `{"tags":[],"kind":"bucket","protocol":"gcs","settings":{"zebra":1}}`, "tags"},
		{"patch tag type before nested unknown", true, `{"tags":{"team":1},"kind":"bucket","protocol":"gcs","settings":{"zebra":1}}`, "tags.team"},
		{"patch azure folded", true, `{"kind":"bucket","protocol":"azure_blob","settings":{"Region":"eastus"}}`, "settings.Region"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var err error
			if c.patch {
				var patch StoragePatch
				err = json.Unmarshal([]byte(c.body), &patch)
			} else {
				var request CreateStorageRequest
				err = json.Unmarshal([]byte(c.body), &request)
			}

			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest {
				t.Fatalf("%s: error %v, want INVALID_REQUEST", c.body, err)
			}
			field, _ := failure.Details()["field"].(string)
			if field != c.field {
				t.Fatalf("%s: field %q, want %q", c.body, field, c.field)
			}
		})
	}
}

// TestStoragePatchKeepsAbsentNullAndValueApart decodes the three states of
// a merge patch's members, nested ones included.
func TestStoragePatchKeepsAbsentNullAndValueApart(t *testing.T) {
	var empty StoragePatch
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil || empty.Slug.Set || empty.Tags.Set || empty.Settings != nil {
		t.Fatalf("{} = (%+v, %v), want every member absent", empty, err)
	}

	var patch StoragePatch
	body := `{"slug":"scratch","description":null,"tags":{"site":"lab-3","owner":null},"cloud_account_id":null,"settings":{"profile":null},"kind":"bucket","protocol":"s3"}`
	if err := json.Unmarshal([]byte(body), &patch); err != nil {
		t.Fatal(err)
	}
	s3, err := patch.Settings.AsS3Patch()
	if err != nil {
		t.Fatal(err)
	}
	site, owner := patch.Tags.Value["site"], patch.Tags.Value["owner"]
	switch {
	case patch.Slug.Value != "scratch" || patch.Slug.Null:
		t.Fatalf("slug = %+v", patch.Slug)
	case !patch.Description.Set || !patch.Description.Null:
		t.Fatalf("description = %+v, want null", patch.Description)
	case site == nil || *site != "lab-3" || owner != nil || len(patch.Tags.Value) != 2:
		t.Fatalf("tags = %+v, want site set and owner removed", patch.Tags.Value)
	case !patch.CloudAccountID.Null || patch.LiveListing.Set:
		t.Fatalf("cloud_account_id = %+v, live_listing = %+v", patch.CloudAccountID, patch.LiveListing)
	case !s3.Profile.Null || s3.Region.Set:
		t.Fatalf("s3 = %+v, want the profile removed and the region absent", s3)
	}

	var gcsPatch StoragePatch
	if err := json.Unmarshal([]byte(`{"settings":{"location":"us","data_locations":null},"kind":"bucket","protocol":"gcs"}`), &gcsPatch); err != nil {
		t.Fatal(err)
	}
	gcs, err := gcsPatch.Settings.AsGCSPatch()
	if err != nil || gcs.Location.Value != "us" || !gcs.DataLocations.Null || gcs.LocationType.Set {
		t.Fatalf("gcs = %+v, error %v", gcs, err)
	}

	var cleared StoragePatch
	if err := json.Unmarshal([]byte(`{"tags":null}`), &cleared); err != nil || !cleared.Tags.Null {
		t.Fatalf("tags null = (%+v, %v), want every tag removed", cleared.Tags, err)
	}
}

// TestStorageDecodesKnownSettingsAndKeepsOpaqueSettings verifies that decoding rejects malformed or null settings for known providers and preserves opaque settings for unknown providers.
func TestStorageDecodesKnownSettingsAndKeepsOpaqueSettings(t *testing.T) {
	var storage Storage
	for _, body := range []string{
		`{"kind":"bucket","protocol":"s3","settings":{"region":5}}`,
		`{"kind":"bucket","protocol":"s3","settings":null}`,
		`{"kind":"filesystem","settings":null}`,
	} {
		if err := json.Unmarshal([]byte(body), &storage); err == nil {
			t.Fatalf("decoded %s", body)
		}
	}
	if err := json.Unmarshal([]byte(`{"kind":"bucket","protocol":"future","settings":{"region":5}}`), &storage); err != nil {
		t.Fatal(err)
	}
	settings, err := storage.Settings.AsOpaqueStorageSettings()
	if err != nil || settings["region"] != float64(5) {
		t.Fatalf("settings = %+v, error %v", settings, err)
	}
}
