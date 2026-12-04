// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestConflictText(t *testing.T) {
	dual := addTyped{
		"gcs-location":      {"us"},
		"gcs-location-type": {"dual-region"},
		"gcs-data-location": {"us-east4", "us-central1"},
	}
	regional := addTyped{"gcs-location": {"us-central1"}, "gcs-location-type": {"region"}}

	cases := []struct {
		name      string
		field     string
		provider  apiv1.StorageProtocol
		typed     addTyped
		recorded  dataLocations
		sentence  string
		steps     []step
		posixOnly bool
	}{
		{
			name:     "slug",
			field:    "slug",
			typed:    addTyped{"slug": {"second"}},
			sentence: "work is recorded already, and its --slug is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --slug second"}},
		},
		{
			name:      "a typed value is quoted",
			field:     "description",
			typed:     addTyped{"description": {"the lab's box"}},
			sentence:  "work is recorded already, and its --description is not the one given",
			steps:     []step{{"to change it", `varve storage edit work --description 'the lab'\''s box'`}},
			posixOnly: true,
		},
		{
			name:     "the one pair of the tag named",
			field:    "tags.site",
			typed:    addTyped{"tag": {"owner=dana", "site=lab-3"}},
			sentence: "work is recorded already, and its --tag site is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --tag site=lab-3"}},
		},
		{
			name:     "the live-listing flag typed",
			field:    "live_listing",
			typed:    addTyped{"no-live-listing": nil},
			sentence: "work is recorded already, and its --no-live-listing is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --no-live-listing"}},
		},
		{
			name:     "the GCS group in its order, data locations as typed",
			provider: apiv1.StorageProtocolGcs,
			field:    "settings.data_locations",
			typed:    dual,
			sentence: "work is recorded already, and its --gcs-data-location is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --gcs-location us --gcs-location-type dual-region --gcs-data-location us-east4 --gcs-data-location us-central1"}},
		},
		{
			name:     "the Azure group in its order",
			provider: apiv1.StorageProtocolAzureBlob,
			field:    "settings.redundancy",
			typed:    addTyped{"azure-redundancy": {"LRS"}, "azure-account-kind": {"StorageV2"}, "azure-region": {"eastus"}},
			sentence: "work is recorded already, and its --azure-redundancy is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS"}},
		},
		{
			name:     "the Azure region",
			provider: apiv1.StorageProtocolAzureBlob,
			field:    "settings.region",
			typed:    addTyped{"azure-redundancy": {"LRS"}, "azure-account-kind": {"StorageV2"}, "azure-region": {"eastus"}},
			sentence: "work is recorded already, and its --azure-region is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS"}},
		},
		{
			name:     "the S3 region",
			provider: apiv1.StorageProtocolS3,
			field:    "settings.region",
			typed:    addTyped{"s3-region": {"eu-west-1"}},
			sentence: "work is recorded already, and its --s3-region is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --s3-region eu-west-1"}},
		},
		{
			name:     "two data locations recorded",
			provider: apiv1.StorageProtocolGcs,
			field:    "settings.location",
			typed:    regional,
			recorded: dataLocationsTwo,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"work is recorded with two data locations, which only a dual-region has", "forget its location first (--remove-gcs-location), then state the new one"}},
		},
		{
			name:     "no data locations recorded",
			provider: apiv1.StorageProtocolGcs,
			field:    "settings.location",
			typed:    regional,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --gcs-location us-central1 --gcs-location-type region"}},
		},
		{
			name:     "the read did not return the Bucket",
			provider: apiv1.StorageProtocolGcs,
			field:    "settings.location",
			typed:    regional,
			recorded: dataLocationsUnknown,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"work could not be read again", "if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one"}},
		},
		{
			name:     "path style",
			provider: apiv1.StorageProtocolS3,
			field:    "settings.path_style",
			typed:    addTyped{"s3-path-style": nil},
			sentence: "work is recorded already, and its --s3-path-style is not the one given",
			steps:    []step{{"path style is fixed when a Bucket is added", "leave out --s3-path-style to keep work as it is"}},
		},
		{
			name:     "the path-style flag typed",
			provider: apiv1.StorageProtocolS3,
			field:    "settings.path_style",
			typed:    addTyped{"no-s3-path-style": nil},
			sentence: "work is recorded already, and its --no-s3-path-style is not the one given",
			steps:    []step{{"path style is fixed when a Bucket is added", "leave out --no-s3-path-style to keep work as it is"}},
		},
	}

	for _, c := range cases {
		if c.posixOnly && runtime.GOOS == "windows" {
			continue
		}
		text, known := conflictText("work", c.provider, c.field, c.typed, c.recorded)
		if !known || text.sentence != c.sentence || !slices.Equal(text.steps, c.steps) {
			t.Errorf("%s: conflictText = %v, %+v; want %q, %+v", c.name, known, text, c.sentence, c.steps)
		}
	}

	if _, known := conflictText("work", "", "settings.path", addTyped{}, dataLocationsNone); known {
		t.Errorf("conflictText knows settings.path, which storage add has no flag for")
	}
}

func TestReadsRecordedBucket(t *testing.T) {
	cases := []struct {
		field string
		typed addTyped
		reads bool
	}{
		{field: "settings.location", typed: addTyped{"gcs-location-type": {"region"}}, reads: true},
		{field: "settings.data_locations", typed: addTyped{"gcs-location-type": {"multi-region"}}, reads: true},
		{field: "settings.location", typed: addTyped{"gcs-location-type": {"dual-region"}}},
		{field: "settings.location", typed: addTyped{"gcs-location": {"us"}}},
		{field: "slug", typed: addTyped{"gcs-location-type": {"region"}}},
	}

	for _, c := range cases {
		if reads := readsRecordedBucket(apiv1.StorageProtocolGcs, c.field, c.typed); reads != c.reads {
			t.Errorf("readsRecordedBucket(gcs, %q, %v) = %v, want %v", c.field, c.typed, reads, c.reads)
		}
	}
}

// TestStorageAddConflictRereadFails runs storage add against a stand-in
// whose reread of the Bucket after a settings.location conflict fails: no
// storage edit command is printed, since the CLI cannot tell whether it
// would run.
func TestStorageAddConflictRereadFails(t *testing.T) {
	const storageID = "bk_d6jc2s8fctc5g3p2m7g0"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/storage":             {refusal(http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id": "`+storageID+`", "slug": "second", "field": "settings.location"}`)},
		"GET /api/v1/storage/" + storageID: {refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)},
	})

	got := runAgainst(t, server, "storage", "add", "gs://second", "--gcs-location", "us", "--gcs-location-type", "multi-region")
	got.check(t, commandRun{exit: 1, stderr: "" +
		"error: second is recorded already, and its --gcs-location is not the one given\n" +
		"  second could not be read again: if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one\n",
	})
}

func TestStorageAddLookupConflict(t *testing.T) {
	for _, tc := range []struct {
		name, address, field, flag string
		settings                   []string
	}{
		{"s3", "s3://second", "settings.region", "--s3-region", []string{"--s3-region", "us-east-1"}},
		{"gcs", "gs://second", "settings.location", "--gcs-location", []string{"--gcs-location", "us", "--gcs-location-type", "multi-region"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "bk_d6jc2s8fctc5g3p2m7g0"
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/storage": {refusal(http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id":"`+id+`","slug":"second","field":"`+tc.field+`"}`)},
			})
			args := append([]string{"storage", "add", tc.address, "--lookup-location"}, tc.settings...)
			runAgainst(t, server, args...).check(t, commandRun{
				exit:   1,
				stderr: "error: second is recorded already, and its " + tc.flag + " is not the one this add would record\n  to compare: varve storage show second\n",
			})
			if sent := stand.writes(); len(sent) != 1 || !strings.Contains(sent[0], `"lookup_location":true`) {
				t.Errorf("requests = %v, want one add with lookup_location true", sent)
			}
			if got := stand.queries("GET /api/v1/storage/" + id); len(got) != 0 {
				t.Errorf("conflict caused %d getStorage requests, want 0", len(got))
			}
		})
	}
}
