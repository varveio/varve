// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestAddGCSBucketLooksUpLocation(t *testing.T) {
	t.Run("success", func(t *testing.T) { checkAddGCSBucketLocation(t, 0, false) })
	t.Run("retry_503", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusServiceUnavailable, false) })
	t.Run("retry_408", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusRequestTimeout, false) })
	t.Run("retry_429", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusTooManyRequests, false) })
	t.Run("retry_short_200", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusOK, true) })
	t.Run("malformed_200", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusOK, false) })
	t.Run("forbidden", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusForbidden, false) })
	t.Run("not_found", func(t *testing.T) { checkAddGCSBucketLocation(t, http.StatusNotFound, false) })
}

func checkAddGCSBucketLocation(t *testing.T, firstStatus int, shortBody bool) {
	t.Helper()
	var requests atomic.Int32
	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/storage/v1/b/example-results" {
			t.Errorf("unexpected metadata request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if requests.Add(1) == 1 && firstStatus != 0 {
			if shortBody {
				w.Header().Set("Content-Length", "100")
			}
			w.WriteHeader(firstStatus)
			if firstStatus == http.StatusOK {
				_, _ = io.WriteString(w, "{")
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"example-results","location":"US","locationType":"dual-region","customPlacementConfig":{"dataLocations":["US-EAST1","US-CENTRAL1"]}}`)
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", metadata.URL)

	serve := openRefreshHandler(t)
	const body = `{"kind":"bucket","protocol":"gcs","lookup_location":true,"settings":{"bucket":"example-results"}}`
	if firstStatus == http.StatusForbidden || firstStatus == http.StatusNotFound || (firstStatus == http.StatusOK && !shortBody) {
		var failure struct {
			Error struct {
				Code    string
				Details struct{ Reason string }
			}
		}
		refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", body, http.StatusConflict, &failure)
		want := "network"
		switch firstStatus {
		case http.StatusForbidden:
			want = "access_denied"
		case http.StatusNotFound:
			want = "not_found"
		}
		if failure.Error.Code != "STORAGE_UNREACHABLE" || failure.Error.Details.Reason != want || requests.Load() != 1 {
			t.Fatalf("failure = %+v after %d requests, want STORAGE_UNREACHABLE (%s) after one request", failure, requests.Load(), want)
		}
		return
	}

	var created apiv1.CreateStorageResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", body, http.StatusCreated, &created)
	wantRequests := int32(1)
	if firstStatus != 0 {
		wantRequests = 2
	}
	if got := requests.Load(); got != wantRequests {
		t.Fatalf("metadata requests = %d, want %d", got, wantRequests)
	}

	var stored apiv1.Storage
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/storage/"+created.Storage.ID, "", http.StatusOK, &stored)
	for _, answer := range []apiv1.Storage{created.Storage, stored} {
		gcs, err := answer.Settings.AsGCSSettings()
		if err != nil || gcs.Location == nil || *gcs.Location != "us" ||
			gcs.LocationType == nil || *gcs.LocationType != "dual-region" ||
			gcs.DataLocations == nil || !slices.Equal(*gcs.DataLocations, []string{"us-central1", "us-east1"}) {
			t.Fatalf("GCS location = %+v, want us, dual-region, [us-central1 us-east1]", gcs)
		}
	}
}

func TestAddS3BucketLocationLookup(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "lookup-fixture-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "lookup-fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	for _, tc := range []struct {
		name, region string
		status       int
		anonymous    bool
	}{
		{name: "replace", status: http.StatusOK, region: "eu-west-1"},
		{name: "405", status: http.StatusMethodNotAllowed},
		{name: "501", status: http.StatusNotImplemented},
		{name: "empty", status: http.StatusOK},
		{name: "anonymous", status: http.StatusOK, region: "eu-west-1", anonymous: true},
		{name: "anonymous_forbidden", status: http.StatusForbidden, anonymous: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				request := requests.Add(1)
				if r.Method != http.MethodHead || r.URL.Path != "/example-archive" {
					t.Errorf("provider request = %s %s, want HEAD /example-archive", r.Method, r.URL.Path)
				}
				if tc.anonymous && request == 1 {
					if r.Header.Values("Authorization") != nil {
						t.Error("anonymous region lookup sent an Authorization header")
					}
				} else if !strings.Contains(r.Header.Get("Authorization"), "Credential=lookup-fixture-key/") {
					t.Error("region lookup was not signed with the server's fixture credentials")
				}
				if tc.region != "" {
					w.Header().Set("X-Amz-Bucket-Region", tc.region)
				}
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(provider.Close)

			serve := openRefreshHandler(t)
			body := fmt.Sprintf(`{"kind":"bucket","protocol":"s3","lookup_location":true,"anonymous":%t,"settings":{"bucket":"example-archive","region":"us-east-1","endpoint_url":%q,"path_style":true}}`, tc.anonymous, provider.URL)
			if tc.status == http.StatusForbidden {
				var failure struct {
					Error struct {
						Code    string
						Details struct{ Reason string }
					}
				}
				refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", body, http.StatusConflict, &failure)
				if failure.Error.Code != "STORAGE_UNREACHABLE" || failure.Error.Details.Reason != "access_denied" || requests.Load() != 1 {
					t.Fatalf("failure = %+v after %d requests, want STORAGE_UNREACHABLE (access_denied) after one request", failure, requests.Load())
				}

				var stored apiv1.StoragePage
				refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/storage", "", http.StatusOK, &stored)
				if stored.Total != 0 || len(stored.Items) != 0 {
					t.Fatalf("refused lookup left %d stored Buckets, want 0", stored.Total)
				}
				return
			}

			var created apiv1.CreateStorageResult
			refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", body, http.StatusCreated, &created)
			if got := requests.Load(); got != 1 {
				t.Errorf("region lookup requests = %d, want 1", got)
			}
			skipped := tc.region == ""
			if created.LocationLookupSkipped != skipped {
				t.Errorf("location_lookup_skipped = %t, want %t", created.LocationLookupSkipped, skipped)
			}
			wantRegion := tc.region
			if skipped {
				wantRegion = "us-east-1"
			}

			var stored apiv1.Storage
			refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/storage/"+created.Storage.ID, "", http.StatusOK, &stored)
			for _, answer := range []apiv1.Storage{created.Storage, stored} {
				s3, err := answer.Settings.AsS3Settings()
				if err != nil || s3.Region != wantRegion || !s3.PathStyle || answer.Anonymous != tc.anonymous {
					t.Errorf("S3 region = %q, path style = %t, anonymous = %t, error = %v; want region %q, path style true, anonymous %t", s3.Region, s3.PathStyle, answer.Anonymous, err, wantRegion, tc.anonymous)
				}
			}

			if tc.anonymous {
				repeat := strings.Replace(body, `"anonymous":true,`, "", 1)
				var failure apiv1.Error
				refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", repeat, http.StatusConflict, &failure)
				if failure.Error.Code != "STORAGE_CONFLICT" || failure.Error.Details["field"] != "anonymous" || requests.Load() != 2 {
					t.Fatalf("repeat failure = %+v after %d requests, want STORAGE_CONFLICT on anonymous after a second HEAD", failure, requests.Load())
				}
			}
		})
	}
}
