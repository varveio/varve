// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"maps"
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
		{"create null slug", false, `{"slug":null,"uri": "gs://lab"}`, "slug"},
		{"create null refresh", false, `{"refresh":null,"uri": "s3://b", "options": {"region":"r"}}`, "refresh"},
		{"create wrong type", false, `{"live_listing":"yes","filesystem": {"path":"/x"}}`, "live_listing"},
		{"create null tag", false, `{"tags":{"team":null},"filesystem": {"path":"/x"}}`, "tags.team"},
		{"create wrong tag type", false, `{"tags":{"site":"x","team":5},"filesystem": {"path":"/x"}}`, "tags.team"},
		{"create tags not object", false, `{"tags":"team","filesystem": {"path":"/x"}}`, "tags"},
		{"create null attributes", false, `{"attributes":null,"filesystem":{"path":"/x"}}`, "attributes"},
		{"create attributes not object", false, `{"attributes":[],"filesystem":{"path":"/x"}}`, "attributes"},
		{"create repeated attribute", false, `{"attributes":{"k":"a","k":"b"},"filesystem":{"path":"/x"}}`, "attributes.k"},
		{"create neither uri nor filesystem", false, `{"slug":"lab"}`, "uri"},
		{"create uri and filesystem", false, `{"uri":"s3://b","filesystem":{"path":"/x"}}`, "filesystem"},
		{"create null uri", false, `{"uri":null}`, "uri"},
		{"create uri not text", false, `{"uri":5}`, "uri"},
		{"create null filesystem", false, `{"filesystem":null}`, "filesystem"},
		{"create filesystem options", false, `{"filesystem":{"path":"/x"},"options":{}}`, "options"},
		{"create filesystem pricing", false, `{"filesystem":{"path":"/x"},"pricing_settings":{}}`, "pricing_settings"},
		{"create protocol", false, `{"uri":"s3://b","protocol":"s3"}`, "protocol"},
		{"create null options", false, `{"uri":"s3://b","options":null}`, "options"},
		{"create options not object", false, `{"uri":"s3://b","options":"region"}`, "options"},
		{"create null option", false, `{"uri":"s3://b","options":{"region":"r","profile":null}}`, "options.profile"},
		{"create number option", false, `{"uri":"s3://b","options":{"region":5}}`, "options.region"},
		{"create nested option", false, `{"uri":"s3://b","options":{"region":["r"]}}`, "options.region"},
		{"create null pricing", false, `{"uri":"gs://b","pricing_settings":null}`, "pricing_settings"},
		{"create null location", false, `{"uri":"gs://b","pricing_settings":{"location":null}}`, "pricing_settings.location"},
		{"create unknown pricing", false, `{"uri":"az://a/c","pricing_settings":{"tier":"hot"}}`, "pricing_settings.tier"},
		{"create folded pricing", false, `{"uri":"az://a/c","pricing_settings":{"Region":"eastus"}}`, "pricing_settings.Region"},
		{"create nested unknown first", false, `{"uri":"gs://b","pricing_settings":{"location":"us","zebra":1},"aardvark":2}`, "pricing_settings.zebra"},
		{"create tags before nested unknown", false, `{"tags":[],"uri":"gs://b","pricing_settings":{"zebra":1}}`, "tags"},
		{"create tag type before nested unknown", false, `{"tags":{"team":1},"uri":"gs://b","pricing_settings":{"zebra":1}}`, "tags.team"},
		{"create unknown before nested required", false, `{"filesystem":{},"aardvark":2}`, "aardvark"},
		{"filesystem missing path", false, `{"filesystem": {}}`, "filesystem.path"},
		{"filesystem null marker", false, `{"filesystem": {"path":"/x","write_marker":null}}`, "filesystem.write_marker"},
		{"filesystem null group", false, `{"filesystem": {"path":"/x","boot_volume_group":null}}`, "filesystem.boot_volume_group"},
		{"filesystem group without firmlinks", false, `{"filesystem": {"path":"/x","boot_volume_group":{}}}`, "filesystem.boot_volume_group.firmlinks"},
		{"filesystem group unknown", false, `{"filesystem": {"path":"/x","boot_volume_group":{"firmlinks":[],"root":"/"}}}`, "filesystem.boot_volume_group.root"},
		{"filesystem firmlinks not an array", false, `{"filesystem": {"path":"/x","boot_volume_group":{"firmlinks":{}}}}`, "filesystem.boot_volume_group.firmlinks"},
		{"filesystem firmlink missing a path", false, `{"filesystem": {"path":"/x","boot_volume_group":{"firmlinks":[{"machine_path":"/a"}]}}}`, "filesystem.boot_volume_group.firmlinks[0].filesystem_path"},
		{"patch null body", true, `null`, ""},
		{"patch string body", true, `"x"`, ""},
		{"patch folded name", true, `{"Slug":"a"}`, "Slug"},
		{"patch null slug", true, `{"slug":null}`, "slug"},
		{"patch null live listing", true, `{"live_listing":null}`, "live_listing"},
		{"patch wrong slug", true, `{"slug":5}`, "slug"},
		{"patch wrong inventory ID type", true, `{"inventory_id":5}`, "inventory_id"},
		{"patch wrong tag type", true, `{"tags":{"site":null,"team":true}}`, "tags.team"},
		{"patch uri", true, `{"uri":"s3://b"}`, "uri"},
		{"patch protocol", true, `{"protocol":"s3"}`, "protocol"},
		{"patch null options", true, `{"options":null}`, "options"},
		{"patch number option", true, `{"options":{"region":5}}`, "options.region"},
		{"patch null filesystem", true, `{"filesystem":null}`, "filesystem"},
		{"patch null path", true, `{"filesystem": {"path":null}}`, "filesystem.path"},
		{"patch gcs wrong regions", true, `{"pricing_settings":{"data_locations":"us"}}`, "pricing_settings.data_locations"},
		{"create repeated tag", false, `{"tags":{"team":null,"team":"ops"}}`, "tags.team"},
		{"create repeated member", false, `{"uri": "s3://b", "options": {"region":"r"},"slug":"a","slug":"b"}`, "slug"},
		{"create repeated nested", false, `{"uri":"s3://b","options":{"region":"r","region":"s"}}`, "options.region"},
		{"patch repeated slug", true, `{"slug":null,"slug":"cold"}`, "slug"},
		{"patch repeated escaped", true, `{"slug":"a","sl\u0075g":"b"}`, "slug"},
		{"patch repeated object", true, `{"pricing_settings":{"location":"us"},"pricing_settings":{}}`, "pricing_settings"},
		{"patch repeated nested", true, `{"pricing_settings":{"location":null,"location":"us"}}`, "pricing_settings.location"},
		{"patch repeated tag", true, `{"tags":{"team":"a","team":null}}`, "tags.team"},
		{"patch empty path", true, `{"filesystem": {"path":""}}`, "filesystem.path"},
		{"patch nested unknown first", true, `{"pricing_settings":{"zebra":1},"aardvark":2}`, "pricing_settings.zebra"},
		{"patch tags before nested unknown", true, `{"tags":[],"pricing_settings":{"zebra":1}}`, "tags"},
		{"patch tag type before nested unknown", true, `{"tags":{"team":1},"pricing_settings":{"zebra":1}}`, "tags.team"},
		{"patch azure folded", true, `{"pricing_settings":{"Region":"eastus"}}`, "pricing_settings.Region"},
		{"patch null add_attributes", true, `{"add_attributes":null}`, "add_attributes"},
		{"patch null remove_attribute_values", true, `{"remove_attribute_values":null}`, "remove_attribute_values"},
		{"patch add_attributes null key", true, `{"add_attributes":{"k":null}}`, "add_attributes.k"},
		{"patch add_attributes null elem", true, `{"add_attributes":{"k":[null]}}`, "add_attributes.k"},
		{"patch add_attributes int elem", true, `{"add_attributes":{"k":[1]}}`, "add_attributes.k"},
		{"patch remove_attribute_values wrong type", true, `{"remove_attribute_values":{"k":"a"}}`, "remove_attribute_values.k"},
		{"patch repeated attribute key", true, `{"attributes":{"k":"a","k":"b"}}`, "attributes.k"},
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
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil || empty.Slug.Set || empty.Tags.Set || empty.Options != nil || empty.PricingSettings.Set {
		t.Fatalf("{} = (%+v, %v), want every member absent", empty, err)
	}

	var patch StoragePatch
	body := `{"slug":"scratch","description":null,"tags":{"site":"lab-3","owner":null},"cloud_account_id":null,"options":{"profile":null,"requester_pays":true},"pricing_settings":{"location":"us","data_locations":null}}`
	if err := json.Unmarshal([]byte(body), &patch); err != nil {
		t.Fatal(err)
	}
	if patch.Options == nil {
		t.Fatal("options are absent")
	}
	options, pricing := *patch.Options, patch.PricingSettings.Value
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
	case !maps.Equal(options, OptionValues{"profile": nil, "requester_pays": true}):
		t.Fatalf("options = %+v, want the profile removed, requester_pays set and no other", options)
	case pricing.Location.Value != "us" || !pricing.DataLocations.Null || pricing.LocationType.Set:
		t.Fatalf("pricing_settings = %+v, want the location set, the data locations removed and no type", pricing)
	}

	var cleared StoragePatch
	if err := json.Unmarshal([]byte(`{"tags":null,"attributes":null,"pricing_settings":null}`), &cleared); err != nil || !cleared.Tags.Null || !cleared.Attributes.Null || !cleared.PricingSettings.Null {
		t.Fatalf("null = (%+v, %v), want every tag, attribute and pricing setting removed", cleared, err)
	}

	var withAttrs StoragePatch
	if err := json.Unmarshal([]byte(`{"attributes":{"storage_kind":"lake","tags":["a","b"]},"add_attributes":{"extra":["c"]},"remove_attribute_values":{"old":["d"]}}`), &withAttrs); err != nil {
		t.Fatalf("decode storage patch attributes: %v", err)
	}
	if !withAttrs.Attributes.Set || withAttrs.Attributes.Null || withAttrs.AddAttributes == nil || withAttrs.RemoveAttributeValues == nil {
		t.Fatalf("withAttrs = %+v", withAttrs)
	}

	var create CreateStorageRequest
	if err := json.Unmarshal([]byte(`{"uri":"s3://b","attributes":{"storage_kind":"lake","formats":["bam","fastq"]}}`), &create); err != nil {
		t.Fatalf("decode create storage attributes: %v", err)
	}
	if create.Attributes == nil || (*create.Attributes)["storage_kind"] != "lake" {
		t.Fatalf("create.Attributes = %+v", create.Attributes)
	}
}

// TestStorageAnswersTolerateWhatALaterServerAdds decodes a storage answer of
// a protocol this client does not know, with an option and a pricing setting
// it does not know, keeping the options as they are.
func TestStorageAnswersTolerateWhatALaterServerAdds(t *testing.T) {
	var storage Storage
	body := `{"kind":"bucket","protocol":"future","options":{"jurisdiction":"eu","tiered":true},"pricing_settings":{"region":"eu","tier":"hot"}}`
	if err := json.Unmarshal([]byte(body), &storage); err != nil {
		t.Fatal(err)
	}
	if storage.Protocol == nil || *storage.Protocol != "future" || !maps.Equal(storage.Options, OptionValues{"jurisdiction": "eu", "tiered": true}) {
		t.Errorf("protocol %v, options %v", storage.Protocol, storage.Options)
	}
	if storage.PricingSettings == nil || storage.PricingSettings.Region == nil || *storage.PricingSettings.Region != "eu" {
		t.Errorf("pricing_settings = %+v, want the region eu", storage.PricingSettings)
	}
}
