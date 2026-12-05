// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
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
