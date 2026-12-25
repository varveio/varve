// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestInventoryClosedEndpoint(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	const secret = "inventory-test-secret"
	run := func(wantExit int, args ...string) (string, string) {
		t.Helper()

		process := varveProcess(t, home, args,
			"AWS_ACCESS_KEY_ID=inventory-test-key", "AWS_SECRET_ACCESS_KEY="+secret,
			"AWS_SESSION_TOKEN=", "AWS_EC2_METADATA_DISABLED=true")
		var stdout, stderr bytes.Buffer
		process.Stdout, process.Stderr = &stdout, &stderr
		if err := process.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != wantExit {
				t.Fatalf("%v: %v\nstdout: %s\nstderr: %s", args, err, &stdout, &stderr)
			}
		} else if wantExit != 0 {
			t.Fatalf("%v: exited 0, want %d", args, wantExit)
		}
		if args[0] == "inventory" {
			for _, forbidden := range []string{secret, "inventory-test-key", "127.0.0.1:1", "connection refused"} {
				if strings.Contains(stdout.String(), forbidden) || strings.Contains(stderr.String(), forbidden) {
					t.Errorf("%v: output includes %q", args, forbidden)
				}
			}
		}
		return stdout.String(), stderr.String()
	}

	run(0, "storage", "add", "s3://unreachable", "--endpoint-url", "https://127.0.0.1:1", "--s3-path-style", "--s3-region", "us-east-1")
	created, diagnostic := run(1, "inventory", "create", "unreachable")
	id, status, _ := strings.Cut(strings.TrimSpace(created), " ")
	if !strings.HasPrefix(id, "inv_") || status != "failed" {
		t.Fatalf("create output = %q, want inventory ID and failed status", created)
	}
	const message = "the listing could not reach storage over the network"
	if want := "error: the listing of unreachable failed: " + message + "\n"; diagnostic != want {
		t.Errorf("create diagnostic = %q, want %q", diagnostic, want)
	}

	shown, _ := run(0, "inventory", "show", id)
	if want := "\nError:        " + message + "\n"; !strings.Contains(shown, want) {
		t.Errorf("show output lacks %q:\n%s", want, shown)
	}

	readJSON, _ := run(0, "inventory", "show", id, "-o", "json")
	createJSON, _ := run(1, "inventory", "create", "unreachable", "-o", "json")
	var current apiv1.Inventory
	if err := json.Unmarshal([]byte(readJSON), &current); err != nil {
		t.Fatal(err)
	}
	var next apiv1.CreateInventoryResult
	if err := json.Unmarshal([]byte(createJSON), &next); err != nil {
		t.Fatal(err)
	}
	for _, inventory := range []apiv1.Inventory{current, next.Inventory} {
		failure := inventory.Error
		if inventory.Status != apiv1.InventoryStatusFailed || failure == nil ||
			failure.Code != apiv1.ErrorCodeLISTINGFAILED || len(failure.Details) != 1 || failure.Details["reason"] != "network" {
			t.Errorf("inventory %s has status %q and error %+v, want failed with LISTING_FAILED and reason network", inventory.ID, inventory.Status, failure)
		}
	}
}

// TestPlainHTTPEndpointRequestGoesToTheHostGiven adds a Bucket at an http
// endpoint whose host is not loopback without --s3-path-style, and reads it
// live through a proxy named in HTTP_PROXY, which receives each request
// whole: the signed request is for the host the user gave, the bucket in
// its path, and the note names that host.
func TestPlainHTTPEndpointRequestGoesToTheHostGiven(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	type seen struct{ host, path, authorization string }
	var mu sync.Mutex
	var requests []seen
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		requests = append(requests, seen{request.Host, request.URL.Path, request.Header.Get("Authorization")})
		mu.Unlock()
		writer.WriteHeader(http.StatusForbidden)
		writer.Write([]byte(`<Error><Code>AccessDenied</Code><Message>denied</Message></Error>`))
	}))
	t.Cleanup(proxy.Close)
	run := func(wantExit int, args ...string) (string, string) {
		t.Helper()
		process := varveProcess(t, home, args,
			"AWS_ACCESS_KEY_ID=endpoint-test-key", "AWS_SECRET_ACCESS_KEY=endpoint-test-secret",
			"AWS_SESSION_TOKEN=", "AWS_PROFILE=", "AWS_EC2_METADATA_DISABLED=true",
			"HTTP_PROXY="+proxy.URL, "http_proxy="+proxy.URL, "NO_PROXY=", "no_proxy=")
		var stdout, stderr bytes.Buffer
		process.Stdout, process.Stderr = &stdout, &stderr
		err := process.Run()
		var exit *exec.ExitError
		if (wantExit == 0 && err != nil) || (wantExit != 0 && (!errors.As(err, &exit) || exit.ExitCode() != wantExit)) {
			t.Fatalf("%v: %v, want exit %d\nstdout: %s\nstderr: %s", args, err, wantExit, &stdout, &stderr)
		}
		return stdout.String(), stderr.String()
	}
	const note = "note: requests to this endpoint, with their signatures and any session token, are sent unencrypted and can be read or replayed on the network\n" +
		"  endpoint: http://minio.lab.example:9000\n"

	run(0, "storage", "add", "s3://example-archive", "--slug", "archive", "--s3-region", "us-east-1", "--endpoint-url", "http://minio.lab.example:9000", "--live-listing")
	shown, _ := run(0, "storage", "show", "archive", "-o", "json")
	var storage apiv1.Storage
	if err := json.Unmarshal([]byte(shown), &storage); err != nil {
		t.Fatal(err)
	}
	settings, err := storage.Settings.AsS3Settings()
	if err != nil || storage.Protocol == nil || *storage.Protocol != apiv1.StorageProtocolS3 || !settings.PathStyle {
		t.Errorf("storage show -o json: S3 settings %+v, error %v, want path_style true", settings, err)
	}

	_, stderr := run(1, "ls", "--live", "archive:atlas/")
	if !strings.HasPrefix(stderr, note) {
		t.Errorf("ls --live: stderr %q, want the note first", stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) == 0 {
		t.Fatal("the proxy received no request")
	}
	for _, request := range requests {
		if request.host != "minio.lab.example:9000" || !strings.HasPrefix(request.path, "/example-archive") || request.authorization == "" {
			t.Errorf("request for host %q, path %q, signed %t; want a signed request for minio.lab.example:9000 with /example-archive in its path", request.host, request.path, request.authorization != "")
		}
	}
}
