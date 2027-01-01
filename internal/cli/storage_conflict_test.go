// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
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
		protocol  string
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
			name:     "a typed value that may hold a credential",
			field:    "description",
			typed:    addTyped{"description": {"KEY:it's-SECRET@bucket"}},
			sentence: "work is recorded already, and its --description is not the one given",
			steps:    []step{{"to change it", withheld}},
		},
		{
			name:      "a typed value that holds an email address",
			field:     "description",
			typed:     addTyped{"description": {"Contact: alice@example.com"}},
			sentence:  "work is recorded already, and its --description is not the one given",
			steps:     []step{{"to change it", "varve storage edit work --description 'Contact: alice@example.com'"}},
			posixOnly: true,
		},
		{
			name:      "a typed value with an address in a sentence",
			field:     "description",
			typed:     addTyped{"description": {"See https://example.com/@alice"}},
			sentence:  "work is recorded already, and its --description is not the one given",
			steps:     []step{{"to change it", "varve storage edit work --description 'See https://example.com/@alice'"}},
			posixOnly: true,
		},
		{
			name:     "a typed address with an @ in its path",
			field:    "description",
			typed:    addTyped{"description": {"git+https://example.com/@alice"}},
			sentence: "work is recorded already, and its --description is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --description git+https://example.com/@alice"}},
		},
		{
			name:     "a typed address with user information",
			field:    "description",
			typed:    addTyped{"description": {"git+https://u:SECRET@example.com/@alice"}},
			sentence: "work is recorded already, and its --description is not the one given",
			steps:    []step{{"to change it", withheld}},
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
			protocol: "gcs",
			field:    "pricing_settings.data_locations",
			typed:    dual,
			sentence: "work is recorded already, and its --gcs-data-location is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --gcs-location us --gcs-location-type dual-region --gcs-data-location us-east4 --gcs-data-location us-central1"}},
		},
		{
			name:     "the Azure group in its order",
			protocol: "azure_blob",
			field:    "pricing_settings.redundancy",
			typed:    addTyped{"azure-redundancy": {"LRS"}, "azure-account-kind": {"StorageV2"}, "azure-region": {"eastus"}},
			sentence: "work is recorded already, and its --azure-redundancy is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS"}},
		},
		{
			name:     "the Azure region",
			protocol: "azure_blob",
			field:    "pricing_settings.region",
			typed:    addTyped{"azure-redundancy": {"LRS"}, "azure-account-kind": {"StorageV2"}, "azure-region": {"eastus"}},
			sentence: "work is recorded already, and its --azure-region is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --azure-region eastus --azure-account-kind StorageV2 --azure-redundancy LRS"}},
		},
		{
			name:     "the S3 region",
			protocol: "s3",
			field:    "options.region",
			typed:    addTyped{"s3-region": {"eu-west-1"}},
			sentence: "work is recorded already, and its --s3-region is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --s3-region eu-west-1"}},
		},
		{
			name:     "two data locations recorded",
			protocol: "gcs",
			field:    "pricing_settings.location",
			typed:    regional,
			recorded: dataLocationsTwo,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"work is recorded with two data locations, which only a dual-region has", "forget its location first (--remove-gcs-location), then state the new one"}},
		},
		{
			name:     "no data locations recorded",
			protocol: "gcs",
			field:    "pricing_settings.location",
			typed:    regional,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --gcs-location us-central1 --gcs-location-type region"}},
		},
		{
			name:     "the read did not return the Bucket",
			protocol: "gcs",
			field:    "pricing_settings.location",
			typed:    regional,
			recorded: dataLocationsUnknown,
			sentence: "work is recorded already, and its --gcs-location is not the one given",
			steps:    []step{{"work could not be read again", "if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one"}},
		},
		{
			name:     "path style",
			protocol: "s3",
			field:    "options.path_style",
			typed:    addTyped{"s3-path-style": nil},
			sentence: "work is recorded already, and its --s3-path-style is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --s3-path-style"}},
		},
		{
			name:     "the path-style flag typed",
			protocol: "s3",
			field:    "options.path_style",
			typed:    addTyped{"no-s3-path-style": nil},
			sentence: "work is recorded already, and its --no-s3-path-style is not the one given",
			steps:    []step{{"to change it", "varve storage edit work --no-s3-path-style"}},
		},
	}

	for _, c := range cases {
		if c.posixOnly && runtime.GOOS == "windows" {
			continue
		}
		text, known := conflictText(thisHost(), "work", c.protocol, c.field, c.typed, c.recorded)
		if !known || text.sentence != c.sentence || !slices.Equal(text.steps, c.steps) {
			t.Errorf("%s: conflictText = %v, %+v; want %q, %+v", c.name, known, text, c.sentence, c.steps)
		}
	}

	if _, known := conflictText(thisHost(), "work", "", "filesystem.path", addTyped{}, dataLocationsNone); known {
		t.Errorf("conflictText knows filesystem.path, which storage add has no flag for")
	}
}

func TestReadsRecordedBucket(t *testing.T) {
	cases := []struct {
		field string
		typed addTyped
		reads bool
	}{
		{field: "pricing_settings.location", typed: addTyped{"gcs-location-type": {"region"}}, reads: true},
		{field: "pricing_settings.data_locations", typed: addTyped{"gcs-location-type": {"multi-region"}}, reads: true},
		{field: "pricing_settings.location", typed: addTyped{"gcs-location-type": {"dual-region"}}},
		{field: "pricing_settings.location", typed: addTyped{"gcs-location": {"us"}}},
		{field: "slug", typed: addTyped{"gcs-location-type": {"region"}}},
	}

	for _, c := range cases {
		if reads := readsRecordedBucket("gcs", c.field, c.typed); reads != c.reads {
			t.Errorf("readsRecordedBucket(gcs, %q, %v) = %v, want %v", c.field, c.typed, reads, c.reads)
		}
	}
}

// TestStorageAddConflict runs storage add against a stand-in that refuses
// it as STORAGE_CONFLICT (cli.yaml, *Errors*, STORAGE_CONFLICT) and checks
// the error, its step and every request sent. A conflict on
// pricing_settings.location reads the Bucket again to tell the step; where that
// read fails no storage edit command is printed, since the CLI cannot tell
// whether it would run. With --lookup-location the conflict is with what
// the lookup found, and nothing is read again. A conflict on path style
// names the flag that was typed.
func TestStorageAddConflict(t *testing.T) {
	const id = "bk_d6jc2s8fctc5g3p2m7g0"
	conflict := func(slug, field string) map[string][]standInAnswer {
		return map[string][]standInAnswer{
			"POST /api/v1/storage": {refusal(http.StatusConflict, "STORAGE_CONFLICT", `{"storage_id":"`+id+`","slug":"`+slug+`","field":"`+field+`"}`)},
		}
	}
	rereadFails := conflict("second", "pricing_settings.location")
	rereadFails["GET /api/v1/storage/"+id] = []standInAnswer{refusal(http.StatusServiceUnavailable, "UNAVAILABLE", `{}`)}

	for _, c := range []struct {
		name   string
		args   []string
		routes map[string][]standInAnswer
		stderr string
		sent   []string
	}{
		{
			name:   "the read again fails",
			args:   []string{"gs://second", "--gcs-location", "us", "--gcs-location-type", "multi-region"},
			routes: rereadFails,
			stderr: "error: second is recorded already, and its --gcs-location is not the one given\n" +
				"  second could not be read again: if it is recorded with two data locations, forget its location first (--remove-gcs-location), then state the new one\n",
			sent: []string{
				`POST /api/v1/storage {"pricing_settings":{"location":"us","location_type":"multi-region"},"uri":"gs://second"}`,
				"GET /api/v1/storage/" + id,
			},
		},
		{
			name:   "S3 with --lookup-location",
			args:   []string{"s3://second", "--lookup-location", "--s3-region", "us-east-1"},
			routes: conflict("second", "options.region"),
			stderr: "error: second is recorded already, and its --s3-region is not the one this add would record\n  to compare: varve storage show second\n",
			sent:   []string{`POST /api/v1/storage {"lookup_location":true,"options":{"region":"us-east-1"},"uri":"s3://second"}`},
		},
		{
			name:   "GCS with --lookup-location",
			args:   []string{"gs://second", "--lookup-location", "--gcs-location", "us", "--gcs-location-type", "multi-region"},
			routes: conflict("second", "pricing_settings.location"),
			stderr: "error: second is recorded already, and its --gcs-location is not the one this add would record\n  to compare: varve storage show second\n",
			sent:   []string{`POST /api/v1/storage {"lookup_location":true,"pricing_settings":{"location":"us","location_type":"multi-region"},"uri":"gs://second"}`},
		},
		{
			name:   "--no-s3-path-style",
			args:   []string{"s3://example-styled", "--s3-region", "eu-west-1", "--no-s3-path-style"},
			routes: conflict("styled", "options.path_style"),
			stderr: "error: styled is recorded already, and its --no-s3-path-style is not the one given\n" +
				"  to change it: varve storage edit styled --no-s3-path-style\n",
			sent: []string{`POST /api/v1/storage {"options":{"path_style":false,"region":"eu-west-1"},"uri":"s3://example-styled"}`},
		},
		{
			name:   "--s3-path-style",
			args:   []string{"s3://example-hosted", "--s3-region", "eu-west-1", "--s3-path-style"},
			routes: conflict("hosted", "options.path_style"),
			stderr: "error: hosted is recorded already, and its --s3-path-style is not the one given\n" +
				"  to change it: varve storage edit hosted --s3-path-style\n",
			sent: []string{`POST /api/v1/storage {"options":{"path_style":true,"region":"eu-west-1"},"uri":"s3://example-hosted"}`},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, stand := serveRoutes(t, c.routes)
			runAgainst(t, server, append([]string{"storage", "add"}, c.args...)...).check(t, commandRun{stderr: c.stderr, exit: 1})

			var sent []string
			for _, request := range stand.sent {
				sent = append(sent, strings.TrimSuffix(request.route+" "+request.body, " "))
			}
			if !slices.Equal(sent, c.sent) {
				t.Errorf("sent %q, want %q", sent, c.sent)
			}
		})
	}
}
