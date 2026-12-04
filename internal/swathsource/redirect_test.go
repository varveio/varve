// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
)

// TestBucketReadRefusesARedirectToAnotherScheme checks that a live read of
// an S3 Bucket whose https endpoint answers with a redirect to http does
// not follow it: the answer is unknown, and the http target receives no
// request, so neither the signature nor the session token reaches it.
func TestBucketReadRefusesARedirectToAnotherScheme(t *testing.T) {
	var mu sync.Mutex
	var targetRequests []http.Header
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		targetRequests = append(targetRequests, r.Header.Clone())
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	var endpointSigned bool
	endpoint := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		endpointSigned = endpointSigned || r.Header.Get("Authorization") != ""
		mu.Unlock()
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	defer endpoint.Close()

	isolateAWSEnvironment(t, endpoint)

	region, pathStyle := "us-east-1", true
	bucket := storage.BucketRecord{
		Provider:     storage.BucketProviderS3,
		Namespace:    "aws",
		Name:         "fixture-bucket",
		Region:       &region,
		EndpointURL:  &endpoint.URL,
		UsePathStyle: &pathStyle,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lister, err := Open(ctx, Request{Bucket: &bucket})
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	defer lister.Close()

	result, err := lister.Lookup(ctx, []byte("fixture-key"))
	if err == nil && result.State != listing.LookupUnknown {
		t.Errorf("Lookup() = %+v, nil; want an unknown answer or an error for the redirect", result)
	}

	mu.Lock()
	defer mu.Unlock()
	if !endpointSigned {
		t.Error("the https endpoint received no signed request")
	}
	if len(targetRequests) != 0 {
		t.Errorf("the http redirect target received %d requests, first with headers %v; want none", len(targetRequests), targetRequests[0])
	}
}

// isolateAWSEnvironment gives the AWS credential chain a fixed key pair and
// session token and no shared files or instance metadata, and makes
// endpoint's certificate the only one AWS_CA_BUNDLE trusts.
func isolateAWSEnvironment(t *testing.T, endpoint *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: endpoint.Certificate().Raw})
	if err := os.WriteFile(bundle, block, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("AWS_CA_BUNDLE", bundle)
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDFIXTURE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "fixture-session-token")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
}
