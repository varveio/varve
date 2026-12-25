// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
)

// TestWhoMayNameAListingsAddress asks each server that varve starts to import
// s3://datasets/run/ from a store that refuses every request. A server that
// lets the address be named says that it cannot read there.
func TestWhoMayNameAListingsAddress(t *testing.T) {
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer store.Close()
	for name, value := range map[string]string{
		"AWS_ENDPOINT_URL_S3": store.URL, "AWS_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": "fixture-access", "AWS_SECRET_ACCESS_KEY": "fixture-secret",
		"AWS_CA_BUNDLE": "", "AWS_EC2_METADATA_DISABLED": "true",
	} {
		t.Setenv(name, value)
	}
	const (
		bucket = `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "archive", "region": "us-east-1"}}`
		commit = `{"location": "s3://datasets/run/"}`
	)

	served := func(t *testing.T, address, token string) string {
		t.Helper()
		reason := ""
		for _, call := range []struct{ route, body string }{{"/storage", bucket}, {"/storage/archive/inventories/commit", commit}} {
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, address+"/api/v1"+call.route, strings.NewReader(call.body))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", "application/json")
			if token == "" {
				request.Header.Set("Origin", address) // As a browser's page does.
			} else {
				request.Header.Set("Authorization", "Bearer "+token)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			var answer struct {
				Error struct{ Details struct{ Reason string } }
			}
			err = json.NewDecoder(response.Body).Decode(&answer)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			reason = answer.Error.Details.Reason
		}
		return reason
	}

	for _, test := range []struct{ name, from, want string }{
		{"varve serve", "", "location_not_allowed"},
		{"varve serve, under the prefix", "s3://datasets", "location_unreadable"},
		{"varve serve, elsewhere", "s3://datasets/runs", "location_not_allowed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			isolateEndpointEnvironment(t)
			ctx, cancel := untilTestDeadline(t)
			defer cancel()
			output, done := newListenOutput(), make(chan error, 1)
			socket := localEndpoint(t)
			go func() {
				done <- serve(ctx, cli.ServeOptions{Socket: socket, Listen: "127.0.0.1:0", DefaultBucketReader: "server", AllowImportFrom: test.from, Stderr: output})
			}()
			address, tokenPath := waitForListener(t, ctx, output, done)
			token, err := os.ReadFile(tokenPath)
			if err != nil {
				t.Fatal(err)
			}
			if reason := served(t, "http://"+address, strings.TrimSpace(string(token))); reason != test.want {
				t.Errorf("commitInventory answers the reason %q, want %s", reason, test.want)
			}
			cancel()
			<-done
		})
	}
	t.Run("varve ui", func(t *testing.T) {
		isolateEndpointEnvironment(t)
		ctx, cancel := untilTestDeadline(t)
		defer cancel()
		output, done := make(uiLaunchOutput, 1), make(chan error, 1)
		go func() {
			root := newRoot(io.Discard, output, cancel)
			root.SetArgs([]string{"ui", "--listen", "127.0.0.1:0", "--no-open", "--insecure-no-auth"})
			done <- root.ExecuteContext(ctx)
		}()
		select {
		case launch := <-output:
			if reason := served(t, strings.TrimSuffix(launch, "/"), ""); reason != "location_unreadable" {
				t.Errorf("commitInventory answers the reason %q, want location_unreadable", reason)
			}
			cancel()
			<-done
		case err := <-done:
			t.Fatalf("UI exited before serving: %v", err)
		}
	})
	t.Run("a command with no server", func(t *testing.T) {
		isolateEndpointEnvironment(t)
		client, closeRecord, err := connectLocal(t.Context(), func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = closeRecord() }()
		if _, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(bucket)); err != nil {
			t.Fatal(err)
		}
		_, err = client.CommitInventoryWithResponse(context.Background(), "archive", apiv1.CommitInventoryRequest{Location: new("s3://datasets/run/")})
		refusal, ok := errors.AsType[*apierr.Error](err)
		if !ok || refusal.Details()["reason"] != "location_unreadable" {
			t.Errorf("commitInventory = %v, want location_unreadable", err)
		}
	})
}
