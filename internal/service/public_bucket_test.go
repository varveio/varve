// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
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
		{"other partition", "cn-north-1", 301, []string{"us-east-1", "cn-north-1"}, ""},
		{"missing", "", 301, []string{"us-east-1"}, "S3 region discovery failed for s3://fixture-bucket: the option \"region\" names it."},
		{"invalid", "not-a-region", 301, []string{"us-east-1"}, "S3 region discovery failed for s3://fixture-bucket: the option \"region\" names it."},
		{"temporary redirect", "", 307, []string{"us-east-1"}, "s3://fixture-bucket could not be reached over the network. Check the connection and retry."},
		{"permanent redirect", "", 308, []string{"us-east-1"}, "s3://fixture-bucket could not be reached over the network. Check the connection and retry."},
		{"denied", "", 403, []string{"us-east-1"}, "anonymous listing of s3://fixture-bucket was denied. Check that the bucket allows public listing."},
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
					} else if tc.status == 403 {
						fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
					}
					return
				}
				fmt.Fprint(w, `<ListBucketResult><Contents><Key>prefix/a</Key><Size>4</Size><StorageClass>STANDARD</StorageClass></Contents><Contents><Key>prefix/b</Key><Size>5</Size><StorageClass>STANDARD</StorageClass></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
			}))
			defer provider.Close()
			h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				if !anon || !b.PublicEndpoint() || b.Endpoint() != "" {
					t.Fatal("unexpected transient binding")
				}
				opened = append(opened, b.Region())
				b = b.WithOption(storage.OptionEndpointURL, provider.URL).WithOption(storage.OptionPathStyle, "true")
				return swathsource.Open(ctx, swathsource.Request{Bucket: &b, Anonymous: anon})
			})
			read, err := h.Inventories.ResolvePublicBucket(t.Context(), "s3://fixture-bucket/prefix/", nil)
			if err != nil || read.StorageID() != nil {
				t.Fatalf("resolve: %+v, %v", read, err)
			}

			before := recordBytes(t, h.Database)
			usage, err := read.Usage(t.Context(), explore.UsageQuery{Depth: 1}, 0)
			if !reflect.DeepEqual(opened, tc.want) {
				t.Fatalf("opened regions %v, want %v", opened, tc.want)
			}
			if tc.message != "" {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Message() != tc.message || failure.Details()["storage_id"] != nil {
					t.Fatalf("error = %v, want %s", err, tc.message)
				}
			} else if err != nil || usage.Subtree.Files != 2 || usage.Subtree.SizeBytes != 9 {
				t.Fatalf("usage = %+v, %v", usage, err)
			} else if tc.region == "cn-north-1" {
				if usage.Pricing != nil || usage.Cost == nil || usage.Cost.MonthlyUSD != nil || usage.Cost.UnpricedObjects != 2 || usage.Cost.UnpricedBytes != 9 {
					t.Fatalf("other partition: pricing %+v, cost %+v", usage.Pricing, usage.Cost)
				}
			} else if usage.Pricing == nil || usage.Pricing.Region != tc.region || usage.Pricing.Assumed || usage.Cost == nil || usage.Cost.BillableBytes != 9 {
				t.Fatalf("usage = %+v, %v", usage, err)
			}
			if tc.name == "redirect" {
				opened = nil
				checkPublicEntryPages(t, h, "s3://fixture-bucket/prefix/", tc.region)
				if !reflect.DeepEqual(opened, []string{"us-east-1", tc.region, tc.region}) {
					t.Fatalf("paged regions %v", opened)
				}
			}
			if !reflect.DeepEqual(before, recordBytes(t, h.Database)) {
				t.Fatal("database or journal bytes changed")
			}
		})
	}
}

// Each page is a separate URI request with no explicit S3 region.
func checkPublicEntryPages(t *testing.T, h browseHarness, uri, region string) {
	t.Helper()
	request := explore.EntriesRequest{Limit: 1, Sort: explore.EntrySortName}
	var firstCursor string
	for _, name := range []string{"a", "b"} {
		read, err := h.Inventories.ResolvePublicBucket(t.Context(), uri, nil)
		if err != nil {
			t.Fatal(err)
		}
		page, err := read.Entries(t.Context(), request)
		if err != nil || len(page.Items) != 1 || string(page.Items[0].Name) != name ||
			page.Pricing == nil || page.Pricing.Region != region || page.Items[0].Cost == nil || page.Items[0].Cost.MonthlyUSD == nil {
			t.Fatalf("page for %s: %+v, %v", name, page, err)
		}
		if (page.NextCursor == nil) != (name == "b") {
			t.Fatalf("unexpected next cursor for %s", name)
		}
		if _, options := read.Options(); strings.HasPrefix(uri, "s3://") && options["region"] != region {
			t.Fatalf("page for %s: options %v, want the region %s", name, options, region)
		}
		if page.NextCursor != nil {
			firstCursor = *page.NextCursor
		}
		request.Cursor = page.NextCursor
	}

	// Editing both the placement and its price identity must not select a new
	// endpoint or price line.
	payload, err := base64.RawURLEncoding.DecodeString(firstCursor)
	if err != nil || !bytes.Contains(payload, []byte(region)) {
		t.Fatalf("cursor lacks placement %q: %v", region, err)
	}
	edited := bytes.ReplaceAll(payload, []byte(region), []byte("us-east-1"))
	request.Cursor = new(base64.RawURLEncoding.EncodeToString(edited))
	read, err := h.Inventories.ResolvePublicBucket(t.Context(), uri, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = read.Entries(t.Context(), request)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor {
		t.Fatalf("edited placement: %v", err)
	}
}

func TestPublicGCSPlacement(t *testing.T) {
	const uri = "gs://fixture-data/"
	for _, test := range []string{"paging", "metadata deadline"} {
		t.Run(test, func(t *testing.T) {
			h := newBrowseHarness(t)
			var lookups atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/storage/v1/b/fixture-data":
					n := lookups.Add(1)
					if test == "metadata deadline" {
						<-r.Context().Done()
					} else if n == 1 {
						fmt.Fprint(w, `{"location":"US-EAST4","locationType":"REGION"}`)
					} else {
						w.WriteHeader(http.StatusForbidden)
					}
				case "/storage/v1/b/fixture-data/o":
					fmt.Fprint(w, `{"kind":"storage#objects","items":[{"name":"a","bucket":"fixture-data","generation":"1","etag":"a","size":"4","updated":"2025-01-01T00:00:00Z","storageClass":"STANDARD"},{"name":"b","bucket":"fixture-data","generation":"2","etag":"b","size":"5","updated":"2025-01-01T00:00:00Z","storageClass":"STANDARD"}]}`)
				default:
					t.Errorf("unexpected GCS path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer provider.Close()
			h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				return source.Open(ctx, storage.BucketURI(b), source.Options{Endpoint: provider.URL + "/storage/v1/", Anonymous: anon})
			})
			if test == "paging" {
				checkPublicEntryPages(t, h, uri, "us-east4")
			} else {
				read, err := h.Inventories.ResolvePublicBucket(t.Context(), uri, nil)
				if err != nil {
					t.Fatal(err)
				}
				usage, err := read.Usage(t.Context(), explore.UsageQuery{}, time.Second)
				if err != nil || usage.Truncated || usage.Subtree.Files != 2 || usage.Pricing != nil || usage.Cost == nil || usage.Cost.UnpricedObjects != 2 {
					t.Fatalf("usage = %+v, %v", usage, err)
				}
			}
			if got := lookups.Load(); got != 1 {
				t.Fatalf("metadata lookups = %d, want 1", got)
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
		if r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/atlas/a") {
			w.Header().Set("Content-Length", "9")
			w.Header().Set("x-amz-storage-class", "STANDARD_IA")
			return
		}
		if r.URL.Query().Get("prefix") != "atlas/" {
			t.Errorf("provider prefix %q", r.URL.Query().Get("prefix"))
		}
		fmt.Fprint(w, `<ListBucketResult><Contents><Key>atlas/a</Key><Size>9</Size><StorageClass>STANDARD_IA</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
		if !anon || !b.PublicEndpoint() {
			t.Fatal("unexpected provider binding")
		}
		b = b.WithOption(storage.OptionEndpointURL, provider.URL).WithOption(storage.OptionPathStyle, "true")
		return swathsource.Open(ctx, swathsource.Request{Bucket: &b, Anonymous: anon})
	})
	backend := h.Backend
	backend.Explore = h.Inventories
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
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(handler)
		return client, func() error { return nil }, err
	}
	const uri = "s3://fixture-bucket/atlas/"
	for _, cmd := range []string{"du", "patterns", "ls"} {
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
			if _, ok := body["storage_id"]; ok || body["uri"] != uri || !reflect.DeepEqual(body["options"], map[string]any{"region": "eu-west-1"}) {
				t.Fatalf("%s identity: %s", cmd, &out)
			}
			if cmd == "du" {
				classes := body["classes"].([]any)
				cost := body["estimated_storage_cost"].(map[string]any)
				if len(classes) != 1 || classes[0].(map[string]any)["storage_class"] != "STANDARD_IA" ||
					cost["billable_bytes"] != float64(131072) || cost["objects_at_minimum"] != float64(1) ||
					cost["price_basis"] != "provider" || body["pricing"].(map[string]any)["region"] != "eu-west-1" {
					t.Fatalf("unexpected live classes or price: %s", &out)
				}
			}
			times := body
			if cmd == "ls" {
				times = body["listing"].(map[string]any)
			}
			if at, _ := times["observed_at"].(string); at == "" || times["current_through"] != at {
				t.Errorf("%s: observed_at %v and current_through %v, want one time", cmd, times["observed_at"], times["current_through"])
			}
			delete(body, "observed_at")
			delete(body, "current_through")
			if cmd == "ls" {
				delete(body["listing"].(map[string]any), "observed_at")
				delete(body["listing"].(map[string]any), "current_through")
				items := body["items"].([]any)
				if len(items) != 1 || items[0].(map[string]any)["estimated_storage_cost"].(map[string]any)["billable_bytes"] != float64(131072) {
					t.Fatalf("unexpected entry cost: %s", &out)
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

	// An exact lookup prices the object once, while its subtree stays empty.
	read, err := h.Inventories.ResolvePublicBucket(t.Context(), uri+"a", map[string]string{"region": "eu-west-1"})
	if err != nil {
		t.Fatal(err)
	}
	object, err := read.Usage(t.Context(), explore.UsageQuery{}, 0)
	if err != nil || object.Subtree.Files != 0 || object.ObjectsAtMinimum != 1 ||
		object.Cost == nil || object.Cost.BillableBytes != 131072 || len(object.Classes) != 1 {
		t.Fatalf("exact object usage %+v, %v", object, err)
	}
}

func TestPublicBucketGCSAndAzure(t *testing.T) {
	t.Setenv("AZURE_STORAGE_SAS_TOKEN", "sig=fixture")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "/missing/credential-fixture.json")
	for _, uri := range []string{"gs://fixture-data/atlas/", "gs://private-placement/atlas/", "az://acct/cont/d/", "az://acct/cont/atlas/"} {
		t.Run(uri, func(t *testing.T) {
			h := newBrowseHarness(t)
			fake := swathtest.FakeAzureAccount{RefuseInformation: uri == "az://acct/cont/atlas/", Listings: new(atomic.Int32)}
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
				switch r.URL.Path {
				case "/storage/v1/b/fixture-data":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"kind":"storage#bucket","name":"fixture-data","location":"US-EAST4","locationType":"REGION"}`)
					return
				case "/storage/v1/b/private-placement":
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if r.URL.Query().Get("prefix") != "atlas/" {
					t.Errorf("unexpected GCS prefix %q", r.URL.Query().Get("prefix"))
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"kind":"storage#objects","items":[{"name":"atlas/file","bucket":"fixture-data","generation":"1700000000000000","etag":"fixture","size":"9","updated":"2025-01-01T00:00:00Z","storageClass":"STANDARD"}]}`)
			}))
			defer provider.Close()
			h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				if !anon || !b.PublicEndpoint() || b.Endpoint() != "" {
					t.Fatal("unexpected transient binding")
				}
				location, options, err := b.Source(anon, "")
				if err != nil {
					t.Fatal(err)
				}
				options.Endpoint = provider.URL
				if b.Provider == storage.BucketProviderGCS {
					options.Endpoint += "/storage/v1/"
				}
				return source.Open(ctx, location, options)
			})
			read, err := h.Inventories.ResolvePublicBucket(t.Context(), uri, nil)
			if err != nil {
				t.Fatal(err)
			}
			usage, err := read.Usage(t.Context(), explore.UsageQuery{Depth: 1}, 0)
			if requests.Load() == 0 {
				t.Fatal("no provider requests")
			}
			if fake.RefuseInformation {
				var failure *apierr.Error
				if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageNotListable {
					t.Fatalf("namespace refusal %v", err)
				}
			} else if err != nil || usage.Cost == nil || usage.Subtree.Files != 1 {
				t.Fatalf("usage %+v, %v", usage, err)
			} else if strings.HasPrefix(uri, "gs://fixture-data") {
				if usage.Pricing == nil || usage.Pricing.Region != "us-east4" || usage.Pricing.Assumed || usage.Cost.BillableBytes != 9 {
					t.Fatalf("public GCS placement: %+v, %+v", usage.Pricing, usage.Cost)
				}
			} else if usage.Pricing != nil || usage.Cost.MonthlyUSD != nil || usage.Cost.UnpricedObjects != 1 {
				t.Fatalf("unknown placement: %+v, %+v", usage.Pricing, usage.Cost)
			}
		})
	}
}

func TestPublicBucketCLIErrors(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	h := newBrowseHarness(t)
	for _, tc := range []struct {
		name, uri, message string
		status             int
	}{
		{"missing", "s3://fixture-bucket/", "s3://fixture-bucket was not found. Check the bucket name.", 404},
		{"network", "s3://fixture-bucket/", "s3://fixture-bucket could not be reached over the network. Check the connection and retry.", 0},
		{"object denied", "s3://fixture-bucket/file", "anonymous access to s3://fixture-bucket/file was denied. Check that the object allows public reads.", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.status == 404 {
					fmt.Fprint(w, "<Error><Code>NoSuchBucket</Code></Error>")
				}
			}))
			defer provider.Close()
			h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
				if tc.status == 0 {
					return nil, listing.ErrUnavailable
				}
				b = b.WithOption(storage.OptionEndpointURL, provider.URL).WithOption(storage.OptionPathStyle, "true")
				return swathsource.Open(ctx, swathsource.Request{Bucket: &b, Anonymous: anon})
			})
			backend := h.Backend
			backend.Explore = h.Inventories
			connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
				client, err := apiclient.Local(NewAPIHandler(backend))
				return client, func() error { return nil }, err
			}
			var out, stderr bytes.Buffer
			root := cli.New(connect, nil, &out, &stderr, cli.BuildInfo{}, cli.Runners{})
			code := cli.Run(t.Context(), root, []string{"du", tc.uri, "--anonymous"})
			if code != 1 || stderr.String() != "error: "+tc.message+"\n" {
				t.Fatalf("exit %d, stderr %q, want %q", code, stderr.String(), tc.message)
			}
		})
	}
}

func recordBytes(t *testing.T, database string) map[string]string {
	t.Helper()
	data := map[string]string{}
	for _, suffix := range []string{"", "-wal", "-journal"} {
		contents, err := os.ReadFile(database + suffix)
		if suffix != "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data[suffix] = string(contents)
	}
	return data
}

// Exercise the CLI's normal read-only backend. The DNS stub observes S3
// endpoint selection and refuses Azure. Only the local GCS fixture can
// receive HTTP requests.
func TestPublicBucketCLIReadBackend(t *testing.T) {
	if !withoutProxy(t) {
		return
	}
	resolveNothing(t)
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("AWS_ENDPOINT_URL", "https://global.invalid")
	t.Setenv("AWS_ENDPOINT_URL_S3", "https://s3.invalid")
	t.Setenv("STORAGE_EMULATOR_HOST", "https://emulator.invalid")
	config := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(config, []byte("[default]\nendpoint_url = https://shared.invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Cleanup(swathsource.UseHostLookup(func(_ context.Context, host string) ([]string, error) {
		if host == "storage.googleapis.com" {
			return []string{"127.0.0.1"}, nil
		}
		return nil, &net.DNSError{Name: host, IsNotFound: true}
	}))
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "storage.googleapis.com" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected GCS request to %q, signed %v", r.Host, r.Header.Get("Authorization") != "")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"kind":"storage#objects","items":[{"name":"file","bucket":"fixture-data","generation":"1700000000000000","etag":"fixture","size":"9","updated":"2025-01-01T00:00:00Z","storageClass":"STANDARD"}]}`)
	}))
	defer provider.Close()
	transport := provider.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = "example.com" // httptest certificate
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "storage.googleapis.com:443" {
			return nil, fmt.Errorf("unexpected provider address %s", address)
		}
		return new(net.Dialer).DialContext(ctx, network, provider.Listener.Addr().String())
	}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() {
		http.DefaultTransport = previous
		transport.CloseIdleConnections()
	})

	home := Home(t.TempDir())
	t.Run("seed record", func(t *testing.T) {
		openV1RecordAt(t, home).SwathTestBucket(t, "already-recorded")
	})
	connect := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		backend, closeRecord, err := OpenReadBackend(ctx, home, "test")
		if err != nil {
			return nil, nil, err
		}
		client, err := apiclient.Local(NewAPIHandler(backend))
		return client, closeRecord, err
	}
	before := recordBytes(t, home.DatabasePath())
	for _, tc := range []struct{ uri, want string }{
		{"s3://fixture-data", "error: the host fixture-data.s3.us-east-1.amazonaws.com for s3://fixture-data was not found. Check the bucket name and AWS region.\n"},
		{"az://nosuchacct/cont", "error: the host nosuchacct.blob.core.windows.net for az://nosuchacct/cont was not found. Check the storage account name.\n"},
		{"gs://fixture-data", ""},
	} {
		var out, stderr bytes.Buffer
		root := cli.New(connect, nil, &out, &stderr, cli.BuildInfo{}, cli.Runners{})
		args := []string{"du", tc.uri, "--anonymous"}
		if tc.want == "" {
			args = append(args, "-o", "json")
		}
		code := cli.Run(t.Context(), root, args)
		if tc.want != "" {
			if code != 1 || stderr.String() != tc.want {
				t.Errorf("%s exit %d, stderr %q, want %q", tc.uri, code, stderr.String(), tc.want)
			}
		} else {
			var usage apiv1.URIUsage
			if code != 0 || stderr.Len() != 0 || json.Unmarshal(out.Bytes(), &usage) != nil || usage.Subtree.SizeBytes == nil || *usage.Subtree.SizeBytes != 9 || usage.StorageID != nil {
				t.Errorf("%s exit %d, out %s, stderr %q", tc.uri, code, &out, &stderr)
			}
		}
		after := recordBytes(t, home.DatabasePath())
		// SQLite can create an empty WAL when it opens a checkpointed
		// database for reading. It must not append even one frame.
		if _, hadWAL := before["-wal"]; !hadWAL && after["-wal"] == "" {
			delete(after, "-wal")
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("%s changed the record or journal bytes", tc.uri)
		}
	}
}

func TestRecordedPublicBucketHTTP(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "fixture-token")
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" || r.URL.Query().Has("X-Amz-Credential") {
			t.Error("URI read sent provider credentials")
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	defer provider.Close()
	record := openV1Record(t)
	add := func(slug, endpoint string) string {
		t.Helper()
		result, err := record.AddStorage(t.Context(), apiv1.CreateStorageRequest{
			Slug: &slug, URI: new("s3://fixture-bucket"), Options: &apiv1.OptionValues{"region": "us-east-1", "endpoint_url": endpoint, "path_style": true},
			LiveListing: new(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Storage.ID
	}
	id := add("archive", provider.URL)
	api := httptest.NewServer(responsecheck.Handler(t, NewAPIHandler(record.backend)))
	defer api.Close()
	const uri = "s3://fixture-bucket/"
	for _, route := range []string{"usage", "path-patterns", "entries"} {
		before := requests.Load()
		resp, err := api.Client().Get(api.URL + "/api/v1/public-bucket/" + route + "?uri=" + uri)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			StorageID string `json:"storage_id"`
			URI       string `json:"uri"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || body.StorageID != id || body.URI != uri || requests.Load() == before {
			t.Fatalf("%s returned %d %+v: %v, provider requests %d", route, resp.StatusCode, body, err, requests.Load()-before)
		}
	}
	client, err := apiclient.Remote(api.URL+"/api/v1", api.Client())
	if err != nil {
		t.Fatal(err)
	}
	refused := func(options *[]string, code apierr.Code, detail, value string) {
		t.Helper()
		before := requests.Load()
		_, err := client.GetPublicBucketUsageWithResponse(t.Context(), &apiv1.GetPublicBucketUsageParams{URI: uri, Option: options})
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != code || requests.Load() != before {
			t.Fatalf("URI request = %v, extra provider requests %d", err, requests.Load()-before)
		}
		if detail != "" && failure.Details()[detail] != value || detail == "" && !strings.Contains(failure.Message(), value) {
			t.Fatalf("unexpected refusal %v %+v", failure, failure.Details())
		}
	}
	refused(&[]string{"region=us-west-2"}, apierr.CodeInvalidRequest, "field", "option")
	_, err = record.UpdateStorage(t.Context(), id, apiv1.StoragePatch{LiveListing: wire.Of(false)})
	if err != nil {
		t.Fatal(err)
	}
	refused(nil, apierr.CodeInventoryRequired, "reason", "live_listing_off")
	add("another", "http://127.0.0.1:1")
	refused(nil, apierr.CodeInvalidRequest, "", "names 2 Buckets (another, archive)")
}

// TestPublicBucketAliasSecurity proves end-to-end that:
// (a) public-safe offline aliases (t3://bkt/logs/, tigris://bkt/logs/, and
// b2://bkt/logs/ --s3-region us-east-005) work anonymously through du, ls and
// patterns while preserving literal key bytes, sending zero credentials and
// mutating nothing in the record;
// (b) non-public, pending, or tainted alias requests (r2://bkt, bare b2://bkt,
// t3://bkt with endpoint_url=https://evil.example, and t3://bkt with
// profile=prod) are refused with zero provider listing requests.
func TestPublicBucketAliasSecurity(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-secret")
	t.Setenv("AWS_SESSION_TOKEN", "fixture-token")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "0123456789abcdef0123456789abcdef")

	h := newBrowseHarness(t)
	var providerRequests atomic.Int32
	var seenPrefixes []string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerRequests.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" || r.URL.Query().Has("X-Amz-Credential") {
			t.Error("provider received credentials on anonymous alias read")
		}
		prefix := r.URL.Query().Get("prefix")
		seenPrefixes = append(seenPrefixes, prefix)
		fmt.Fprintf(w, `<ListBucketResult><Contents><Key>%sa</Key><Size>11</Size><StorageClass>STANDARD</StorageClass><LastModified>2025-01-01T00:00:00Z</LastModified></Contents><IsTruncated>false</IsTruncated></ListBucketResult>`, prefix)
	}))
	defer provider.Close()

	var observedBindings []storage.BucketRecord
	h.SetOpenLive(func(ctx context.Context, b storage.BucketRecord, anon bool) (swathsource.Lister, error) {
		if !anon || !b.PublicEndpoint() {
			t.Fatalf("unexpected non-anonymous or non-public binding: anon=%t public=%t", anon, b.PublicEndpoint())
		}
		observedBindings = append(observedBindings, b)
		redirected := b.WithOption(storage.OptionEndpointURL, provider.URL).WithOption(storage.OptionPathStyle, "true")
		return swathsource.Open(ctx, swathsource.Request{Bucket: &redirected, Anonymous: anon})
	})

	backend := h.Backend
	backend.Explore = h.Inventories
	handler := responsecheck.Handler(t, NewAPIHandler(backend))
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		client, err := apiclient.Local(handler)
		return client, func() error { return nil }, err
	}
	before := recordBytes(t, h.Database)

	// (a) Public-safe aliases succeed end-to-end across du, ls, patterns.
	for _, tc := range []struct {
		name          string
		uri           string
		extraFlags    []string
		wantPrefix    string
		wantEndpoint  string
		wantRegion    string
		wantPathStyle string
	}{
		{
			name:          "t3",
			uri:           "t3://fixture-bucket/logs/",
			wantPrefix:    "logs/",
			wantEndpoint:  "https://t3.storage.dev",
			wantRegion:    "auto",
			wantPathStyle: "false",
		},
		{
			name:          "t3 literal key bytes preserved",
			uri:           "t3://fixture-bucket/a%2Fb/../c/",
			wantPrefix:    "a%2Fb/../c/",
			wantEndpoint:  "https://t3.storage.dev",
			wantRegion:    "auto",
			wantPathStyle: "false",
		},
		{
			name:          "tigris",
			uri:           "tigris://fixture-bucket/logs/",
			wantPrefix:    "logs/",
			wantEndpoint:  "https://t3.storage.dev",
			wantRegion:    "auto",
			wantPathStyle: "false",
		},
		{
			name:          "b2 with explicit region",
			uri:           "b2://fixture-bucket/logs/",
			extraFlags:    []string{"--s3-region", "us-east-005"},
			wantPrefix:    "logs/",
			wantEndpoint:  "https://s3.us-east-005.backblazeb2.com",
			wantRegion:    "us-east-005",
			wantPathStyle: "true",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, cmd := range []string{"du", "ls", "patterns"} {
				observedBindings = nil
				seenPrefixes = nil
				var out, stderr bytes.Buffer
				root := cli.New(connect, nil, &out, &stderr, cli.BuildInfo{}, cli.Runners{})
				args := append([]string{cmd, tc.uri, "--anonymous", "-o", "json"}, tc.extraFlags...)
				code := cli.Run(t.Context(), root, args)
				if code != 0 || stderr.Len() != 0 {
					t.Fatalf("%v: exit %d, stdout %s, stderr %s", args, code, &out, &stderr)
				}
				if len(observedBindings) != 1 {
					t.Fatalf("%s: observed %d bindings, want 1", cmd, len(observedBindings))
				}
				got := observedBindings[0]
				if got.Endpoint() != tc.wantEndpoint || got.Region() != tc.wantRegion || got.Options[storage.OptionPathStyle] != tc.wantPathStyle {
					t.Fatalf("%s: binding = (endpoint=%q region=%q path_style=%q), want (%q, %q, %q)",
						cmd, got.Endpoint(), got.Region(), got.Options[storage.OptionPathStyle],
						tc.wantEndpoint, tc.wantRegion, tc.wantPathStyle)
				}
				if !reflect.DeepEqual(seenPrefixes, []string{tc.wantPrefix}) {
					t.Fatalf("%s: provider saw prefixes %q, want [%q]", cmd, seenPrefixes, tc.wantPrefix)
				}
				var body map[string]any
				if err := json.Unmarshal(out.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body["uri"] != tc.uri {
					t.Fatalf("%s: response uri = %v, want %q", cmd, body["uri"], tc.uri)
				}
			}
		})
	}

	// (b) Non-public, pending, or option-tainted alias requests are refused
	// with zero provider listing requests (both via API and CLI).
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	requestsBeforeRefusals := providerRequests.Load()
	for _, tc := range []struct {
		name    string
		uri     string
		options *[]string
		field   string
	}{
		{"r2", "r2://fixture-bucket/logs/", nil, "uri"},
		{"bare b2", "b2://fixture-bucket/logs/", nil, "uri"},
		{"t3 custom endpoint", "t3://fixture-bucket/logs/", &[]string{"endpoint_url=https://evil.example"}, "options.endpoint_url"},
		{"t3 profile", "t3://fixture-bucket/logs/", &[]string{"profile=prod"}, "options.profile"},
	} {
		t.Run("refused API "+tc.name, func(t *testing.T) {
			_, err := client.GetPublicBucketUsageWithResponse(t.Context(), &apiv1.GetPublicBucketUsageParams{
				URI: tc.uri, Option: tc.options,
			})
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != tc.field {
				t.Fatalf("API %s = %v, want INVALID_REQUEST field %q", tc.name, err, tc.field)
			}
		})
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"du", "r2://fixture-bucket/logs/", "--anonymous"}, "cannot be read anonymously without adding it"},
		{[]string{"du", "b2://fixture-bucket/logs/", "--anonymous"}, "needs an explicit region"},
		{[]string{"ls", "r2://fixture-bucket/logs/", "--anonymous"}, "cannot be read anonymously without adding it"},
		{[]string{"patterns", "b2://fixture-bucket/logs/", "--anonymous"}, "needs an explicit region"},
	} {
		var out, stderr bytes.Buffer
		root := cli.New(connect, nil, &out, &stderr, cli.BuildInfo{}, cli.Runners{})
		if code := cli.Run(t.Context(), root, tc.args); code != 1 || !strings.Contains(stderr.String(), tc.want) {
			t.Fatalf("CLI %v = exit %d stderr %q, want exit 1 containing %q", tc.args, code, stderr.String(), tc.want)
		}
	}
	if providerRequests.Load() != requestsBeforeRefusals {
		t.Fatalf("refused alias requests triggered %d provider listing requests, want 0", providerRequests.Load()-requestsBeforeRefusals)
	}
	if !reflect.DeepEqual(before, recordBytes(t, h.Database)) {
		t.Fatal("anonymous alias reads changed the record or journal bytes")
	}
}
