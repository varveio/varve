// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

func TestPublicBucketRegionDiscovery(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	for _, tc := range []struct {
		name, region string
		status       int
		want         []string
		message      string
	}{
		{"redirect", "eu-west-1", 301, []string{"us-east-1", "eu-west-1"}, ""},
		{"missing", "", 301, []string{"us-east-1"}, "S3 region discovery failed. Retry with --s3-region REGION."},
		{"invalid", "not-a-region", 301, []string{"us-east-1"}, "S3 region discovery failed. Retry with --s3-region REGION."},
		{"denied", "", 403, []string{"us-east-1"}, "anonymous listing was denied, so check that this bucket allows public listing."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowseHarness(t)
			var opened []string
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" || r.URL.Query().Has("X-Amz-Credential") {
					t.Error("provider received credentials")
				}
				if r.URL.Query().Get("prefix") != "prefix/" {
					t.Errorf("unexpected prefix %q", r.URL.Query().Get("prefix"))
				}
				if len(opened) == 1 {
					w.Header().Set("X-Amz-Bucket-Region", tc.region)
					w.WriteHeader(tc.status)
					if tc.status == 301 {
						fmt.Fprint(w, "<Error><Code>PermanentRedirect</Code></Error>")
					} else {
						fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
					}
					return
				}
				fmt.Fprint(w, `<ListBucketResult><Contents><Key>prefix/file</Key><Size>9</Size><StorageClass>STANDARD</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
			}))
			defer provider.Close()
			h.source.openLive = func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				if !anon || !b.PublicEndpoint() || b.EndpointURL != nil {
					t.Fatal("unexpected transient binding")
				}
				opened = append(opened, *b.Region)
				b.EndpointURL, b.UsePathStyle = &provider.URL, new(true)
				return swathsource.Open(ctx, swathsource.Request{Bucket: &b, Anonymous: anon})
			}
			read, err := h.inventories.ResolvePublicBucket(t.Context(), "s3://fixture-bucket/prefix/", "")
			if err != nil || read.StorageID() != nil {
				t.Fatalf("resolve: %+v, %v", read, err)
			}
			snapshot := func() map[string]string {
				data := map[string]string{}
				for _, suffix := range []string{"", "-wal", "-journal"} {
					contents, err := os.ReadFile(h.database + suffix)
					if errors.Is(err, os.ErrNotExist) {
						continue
					}
					if err != nil {
						t.Fatal(err)
					}
					data[suffix] = string(bytes.Clone(contents))
				}
				return data
			}
			before := snapshot()
			usage, err := read.Usage(t.Context(), storage.UsageQuery{Depth: 1}, 0)
			if !reflect.DeepEqual(opened, tc.want) {
				t.Fatalf("opened regions %v, want %v", opened, tc.want)
			}
			if tc.message != "" {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Message() != tc.message || failure.Details()["storage_id"] != nil {
					t.Fatalf("error = %v, want %s", err, tc.message)
				}
			} else if err != nil || usage.Subtree.Files != 1 || usage.Subtree.SizeBytes != 9 {
				t.Fatalf("usage = %+v, %v", usage, err)
			}
			if !reflect.DeepEqual(before, snapshot()) {
				t.Fatal("database or journal bytes changed")
			}
		})
	}
}

// TestPublicBucketCommandParity runs the three commands through in-process
// and authenticated HTTP transports with the same record and provider.
func TestPublicBucketCommandParity(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	h := newBrowseHarness(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" {
			t.Error("provider received credentials")
		}
		if r.URL.Query().Get("prefix") != "atlas/" {
			t.Errorf("provider prefix %q", r.URL.Query().Get("prefix"))
		}
		fmt.Fprint(w, `<ListBucketResult><Contents><Key>atlas/a</Key><Size>9</Size><StorageClass>STANDARD</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	h.source.openLive = func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
		if !anon || !b.PublicEndpoint() {
			t.Fatal("unexpected provider binding")
		}
		b.EndpointURL, b.UsePathStyle = &provider.URL, new(true)
		return swathsource.Open(ctx, swathsource.Request{Bucket: &b, Anonymous: anon})
	}
	backend := h.record.backend
	backend.Service = h.inventories
	handler := responsecheck.Handler(t, NewAPIHandler(backend))
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-server-token" {
			t.Error("missing server token")
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte("fixture-server-token"), 0600); err != nil {
		t.Fatal(err)
	}
	connect := func(context.Context) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(handler)
		return client, func() error { return nil }, err
	}
	const uri = "s3://fixture-bucket/atlas/"
	for _, cmd := range []string{"du", "summary", "ls"} {
		var local map[string]any
		for _, served := range []bool{false, true} {
			var out, stderr bytes.Buffer
			root := cli.New(connect, nil, &out, &stderr, cli.BuildInfo{}, cli.Runners{})
			args := []string{cmd, uri, "--anonymous", "--s3-region", "eu-west-1", "-o", "json"}
			if served {
				args = append(args, "--endpoint", remote.URL, "--token-file", file)
			}
			code := cli.Run(t.Context(), root, args)
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("%v exit %d, stderr %s", args, code, &stderr)
			}
			var body map[string]any
			if err := json.Unmarshal(out.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body["storage_id"]; ok || body["uri"] != uri || body["s3_region"] != "eu-west-1" {
				t.Fatalf("%s identity: %s", cmd, &out)
			}
			if cmd == "du" {
				classes := body["classes"].([]any)
				if len(classes) != 1 || classes[0].(map[string]any)["storage_class"] != "STANDARD" || body["estimated_storage_cost"] != nil {
					t.Fatalf("unexpected live classes or price: %s", &out)
				}
			}
			delete(body, "observed_at")
			if cmd == "ls" {
				delete(body["listing"].(map[string]any), "observed_at")
				if len(body["items"].([]any)) != 1 {
					t.Fatal("missing entry")
				}
			} else if body["subtree"].(map[string]any)["size_bytes"] != float64(9) {
				t.Fatalf("%s totals %s", cmd, &out)
			}
			if !served {
				local = body
			} else if !reflect.DeepEqual(local, body) {
				t.Fatalf("%s local and HTTP results differ: %v vs %v", cmd, local, body)
			}
		}
	}
}

func TestPublicBucketGCSAndAzure(t *testing.T) {
	t.Setenv("AZURE_STORAGE_SAS_TOKEN", "sig=fixture")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/missing/credential-fixture.json")
	for _, uri := range []string{"gs://fixture-data/atlas/", "az://acct/cont/atlas/"} {
		t.Run(uri, func(t *testing.T) {
			h := newBrowseHarness(t)
			fake := fakeAzureAccount{hierarchical: true, listings: new(atomic.Int32)}
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("Authorization") != "" || r.URL.Query().Has("sig") {
					t.Error("provider received credentials")
				}
				if strings.HasPrefix(uri, "az://") {
					fake.ServeHTTP(w, r)
					return
				}
				if r.URL.Query().Get("prefix") != "atlas/" {
					t.Errorf("unexpected GCS prefix %q", r.URL.Query().Get("prefix"))
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"kind":"storage#objects","items":[{"name":"atlas/file","bucket":"fixture-data","generation":"1700000000000000","etag":"fixture","size":"9","updated":"2025-01-01T00:00:00Z","storageClass":"STANDARD"}]}`)
			}))
			defer provider.Close()
			h.source.openLive = func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				if !anon || !b.PublicEndpoint() || b.EndpointURL != nil {
					t.Fatal("unexpected transient binding")
				}
				location := storage.BucketURI(b)
				options := source.Options{Endpoint: provider.URL + "/storage/v1/"}
				if b.Provider == storage.BucketProviderAzure {
					location, options = swathsource.AzureSource(b.Namespace, b.Name)
					options.Endpoint = provider.URL
				}
				options.Anonymous = anon
				return source.Open(ctx, location, options)
			}
			read, err := h.inventories.ResolvePublicBucket(t.Context(), uri, "")
			if err != nil {
				t.Fatal(err)
			}
			usage, err := read.Usage(t.Context(), storage.UsageQuery{Depth: 1}, 0)
			if requests.Load() == 0 {
				t.Fatal("no provider requests")
			}
			if strings.HasPrefix(uri, "az://") {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotListable || fake.listings.Load() != 0 {
					t.Fatalf("namespace refusal %v, listings %d", err, fake.listings.Load())
				}
			} else if err != nil || usage.Subtree.SizeBytes != 9 {
				t.Fatalf("GCS usage %+v, %v", usage, err)
			}
		})
	}
}
