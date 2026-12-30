// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// TestCheckStorageRefusals refuses a check the server does not make: of a
// member that says nothing about a read, of a Filesystem, of a Bucket with
// live listing off, and of one that only clients read, recorded or not.
func TestCheckStorageRefusals(t *testing.T) {
	record := newPushRecord(t)
	record.addBucket(t, `{"slug": "saved", "uri": "gs://saved", "live_listing": false}`)
	record.addBucket(t, `{"slug": "near", "uri": "gs://near", "reader": "client"}`)
	record.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderServer, ClientsRead: true})

	for _, test := range []struct{ name, route, body, field, reason string }{
		{"a slug", "/storage/check", `{"uri": "gs://new", "slug": "new"}`, "slug", ""},
		{"no address", "/storage/check", `{"options": {}}`, "uri", ""},
		{"an option of another protocol", "/storage/check", `{"uri": "gs://new", "options": {"region": "us-east-1"}}`, "options.region", ""},
		{"the address of a Bucket the client reads", "/storage/check", `{"uri": "gs://near"}`, "uri", "client_reader"},
		{"a Bucket the client reads", "/storage/near/check", "", "storage", "client_reader"},
		{"a Filesystem", "/storage/work/check", "", "storage", ""},
		{"live listing off", "/storage/saved/check", "", "", "live_listing_off"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := http.Post(record.url+test.route, "application/json", strings.NewReader(test.body))
			if err != nil {
				t.Fatal(err)
			}
			refusal := decodeRefusal(response)
			field, _ := refusal.Details["field"].(string)
			reason, _ := refusal.Details["reason"].(string)
			if response.StatusCode == http.StatusOK || field != test.field || reason != test.reason {
				t.Errorf("%d %s %v, want field %q and reason %q", response.StatusCode, refusal.Code, refusal.Details, test.field, test.reason)
			}
		})
	}
}

// TestAStorageNamedCheck reads and removes a Bucket whose slug is the word of
// checkNewStorage's address, which is the POST alone.
func TestAStorageNamedCheck(t *testing.T) {
	record := newPushRecord(t)
	record.addBucket(t, `{"slug": "check", "uri": "gs://saved"}`)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		request, err := http.NewRequestWithContext(t.Context(), method, record.url+"/storage/check", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Errorf("%s /storage/check = %d, want 200", method, response.StatusCode)
		}
	}
}

// TestCheckNewStorageUnderTheDefaultClient refuses a Bucket no record holds on
// a server whose new Buckets its clients read.
func TestCheckNewStorageUnderTheDefaultClient(t *testing.T) {
	record := newPushRecord(t)
	record.backend.Service.SetPlacement(storage.Placement{DefaultBucketReader: storage.ReaderClient, ClientsRead: true})
	response, err := http.Post(record.url+"/storage/check", "application/json", strings.NewReader(`{"uri": "gs://new"}`))
	if err != nil {
		t.Fatal(err)
	}
	if refusal := decodeRefusal(response); refusal.Details["reason"] != "client_reader" {
		t.Errorf("%s %v, want the reason client_reader", refusal.Code, refusal.Details)
	}
}

// TestCheckStorageReadsABucket checks an S3 Bucket given no region. It is
// asked for in us-east-1, which the answer suggests when it is read there.
// Recorded with that region, it is read with nothing to suggest.
func TestCheckStorageReadsABucket(t *testing.T) {
	record := newPushRecord(t)
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<ListBucketResult><KeyCount>0</KeyCount><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer endpoint.Close()

	options := apiv1.OptionValues{"endpoint_url": endpoint.URL}
	checked, err := record.client.CheckNewStorageWithResponse(t.Context(), apiv1.CheckStorageRequest{URI: "s3://example-archive", Options: &options, Anonymous: new(true)})
	if err != nil || checked.JSON200 == nil {
		t.Fatalf("checkNewStorage = %v %s", err, checked.Body)
	}
	if got := checked.JSON200; !got.Reachable || got.Reason != nil || got.SuggestedOptions["region"] != "us-east-1" {
		t.Errorf("checkNewStorage = %s, want reachable with the region us-east-1", checked.Body)
	}

	record.addBucket(t, `{"slug": "archive", "uri": "s3://example-archive", "anonymous": true, "options": {"region": "us-east-1", "endpoint_url": "`+endpoint.URL+`"}}`)
	recorded, err := record.client.CheckStorageWithResponse(t.Context(), "archive")
	if err != nil || recorded.JSON200 == nil || !recorded.JSON200.Reachable || len(recorded.JSON200.SuggestedOptions) != 0 {
		t.Errorf("checkStorage = %v %s, want reachable with nothing to suggest", err, recorded.Body)
	}
}

// TestCheckNewStorageRefusesPendingAliases refuses aliases that require
// reader-side discovery on the HTTP API without touching any provider.
func TestCheckNewStorageRefusesPendingAliases(t *testing.T) {
	record := newPushRecord(t)
	for _, tc := range []struct {
		name  string
		body  string
		field string
	}{
		{"bare b2", `{"uri": "b2://logs"}`, "uri"},
		{"bare r2", `{"uri": "r2://logs"}`, "uri"},
		{"t3 with evil endpoint", `{"uri": "t3://logs", "options": {"endpoint_url": "https://evil.example"}}`, "options.endpoint_url"},
		{"t3 with wrong path_style type", `{"uri": "t3://logs", "options": {"path_style": "yes"}}`, "options.path_style"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := http.Post(record.url+"/storage/check", "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			refusal := decodeRefusal(response)
			if response.StatusCode != http.StatusBadRequest || refusal.Code != "INVALID_REQUEST" || refusal.Details["field"] != tc.field {
				t.Fatalf("%s: got %d %s %v, want 400 INVALID_REQUEST field %q", tc.name, response.StatusCode, refusal.Code, refusal.Details, tc.field)
			}
		})
	}
}
