// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// TestRefreshBodyRulesBeforeQuery sends refreshPath, with no path in the
// query, a body that decodes but breaks a rule of a member's schema: the
// answer names that member, not the missing path.
func TestRefreshBodyRulesBeforeQuery(t *testing.T) {
	cases := []struct {
		body  string
		field string
	}{
		{`{"max_duration_seconds":0}`, "max_duration_seconds"},
		{`{"source":"bogus"}`, "source"},
		{`{"expected_inventory_id":"broken"}`, "expected_inventory_id"},
		{`{"inventory_id":"broken"}`, "inventory_id"},
	}
	for _, c := range cases {
		response, envelope := serveRequest(t, http.MethodPost, "/api/v1/storage/work/path/refresh", c.body)
		if response.Code != http.StatusBadRequest || envelope.Error.Code != apiv1.ErrorCodeINVALIDREQUEST {
			t.Fatalf("%s: HTTP %d %+v, want 400 INVALID_REQUEST", c.body, response.Code, envelope.Error)
		}
		if field := envelope.Error.Details["field"]; field != c.field {
			t.Errorf("%s: details.field = %v, want %s", c.body, field, c.field)
		}
	}
}

type credentialDeadlineResolver struct {
	cancel func()
}

// Resolve returns a credential deadline, after canceling the caller when requested.
func (resolver credentialDeadlineResolver) Resolve(context.Context, extid.StorageID, storage.RefreshBinding) (observation.MultiSource, error) {
	if resolver.cancel != nil {
		resolver.cancel()
	}

	return nil, &storage.BucketUnreachableError{Reason: "access_denied", Err: context.DeadlineExceeded}
}

type credentialDeadlineChildren struct{ credentialDeadlineResolver }

// ListBucketChildren returns the refusal produced when live credentials cannot load.
func (source credentialDeadlineChildren) ListBucketChildren(ctx context.Context, _ storage.BucketRecord, request storage.BucketChildrenRequest) (storage.BucketChildrenResult, error) {
	_, err := source.Resolve(ctx, request.ID, storage.RefreshBinding{})
	return storage.BucketChildrenResult{}, storage.BucketUnreachable(request.ID, err)
}

// TestRefreshCredentialDeadline distinguishes a provider deadline during
// credential lookup from the caller giving up during that same lookup.
func TestRefreshCredentialDeadline(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	addTestBucket(t, record.backend.Service, storage.NewBucket{
		Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region, LiveListing: &live,
	})
	client := localClient(t, record.backend)
	registered, err := client.RegisterPathWithResponse(t.Context(), slug, apiv1.CreatePathRequest{Path: "atlas", Refresh: new(false)})
	if err != nil || registered.JSON201 == nil {
		t.Fatalf("register = %+v, %v", registered, err)
	}

	for _, tc := range []struct {
		name   string
		status int
		code   apiv1.ErrorCode
		reason string
		route  string
		body   string
		path   string
	}{
		{"provider deadline", http.StatusConflict, apiv1.ErrorCodeSTORAGEUNREACHABLE, "access_denied", "path/refresh?path=atlas", "{}", "atlas"},
		{"caller canceled", 499, apiv1.ErrorCodeCANCELED, "", "path/refresh?path=atlas", "{}", "atlas"},
		{"register canceled", 499, apiv1.ErrorCodeCANCELED, "", "paths", `{"path":"single"}`, "single"},
		{"batch register canceled", 499, apiv1.ErrorCodeCANCELED, "", "paths/batch", `{"items":[{"path":"batch","refresh":true}]}`, "batch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resolver := credentialDeadlineResolver{}
			if tc.status == 499 {
				resolver.cancel = cancel
			}
			backend := record.backend
			backend.Refresher = storage.NewRefresher(record.store, resolver, backend.Service, nil)
			backend.Observer = backend.Refresher
			request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/storage/archive/"+tc.route, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")

			response := httptest.NewRecorder()
			NewHandler(backend).ServeHTTP(response, request)
			var envelope apiv1.Error
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			reason, _ := envelope.Error.Details["reason"].(string)
			if response.Code != tc.status || envelope.Error.Code != tc.code || reason != tc.reason {
				t.Errorf("POST %s = HTTP %d %s, reason %q, want %d %s, reason %q", tc.route, response.Code, envelope.Error.Code, reason, tc.status, tc.code, tc.reason)
			}

			shown, err := client.GetPathWithResponse(t.Context(), slug, &apiv1.GetPathParams{Path: tc.path})
			if err != nil || shown.JSON200 == nil {
				t.Fatalf("get registered path %q = %+v, %v", tc.path, shown, err)
			}
		})
	}
}

// TestListEntriesCredentialDeadline checks the HTTP mapping of a live Bucket refusal.
func TestListEntriesCredentialDeadline(t *testing.T) {
	record := newTestRecord(t)
	backend := record.backend
	slug, region := "archive", "us-east-1"
	addTestBucket(t, backend.Service, storage.NewBucket{
		Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region, LiveListing: new(true),
	})

	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		resolver := credentialDeadlineResolver{}
		status, code, reason := http.StatusConflict, apiv1.ErrorCodeSTORAGEUNREACHABLE, "access_denied"
		if canceled {
			resolver.cancel = cancel
			status, code, reason = 499, apiv1.ErrorCodeCANCELED, ""
		}
		backend.Service = teststorage.New(record.store, storage.Machine{}, storage.Readers{Buckets: credentialDeadlineChildren{resolver}}, nil, nil)
		request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/storage/archive/entries?source=live", nil)

		response := httptest.NewRecorder()
		NewHandler(backend).ServeHTTP(response, request)
		var envelope apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		gotReason, _ := envelope.Error.Details["reason"].(string)
		if response.Code != status || envelope.Error.Code != code || gotReason != reason {
			t.Errorf("list entries = HTTP %d %s, reason %q, want %d %s, reason %q", response.Code, envelope.Error.Code, gotReason, status, code, reason)
		}
	}
}
