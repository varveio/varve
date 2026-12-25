// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	swath "github.com/varveio/swath/source"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// TestR2BucketIsReadLive reads a prefix of a Bucket at a Cloudflare R2
// endpoint live, as du and summary do, with no inventory in use. Swath
// lists it folder by folder, as it lists R2 (S3Compat r2), from a loopback
// store standing in for the endpoint, and both reads count every key under
// the prefix and none beside it.
func TestR2BucketIsReadLive(t *testing.T) {
	const endpoint = "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"
	ctx := t.Context()
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	provider := testobjectstore.New(t, "lake")
	for key, size := range map[string]int64{"logs/2026/a.log": 5, "logs/2026/b.log": 7, "logs/x": 3, "logs.txt": 11, "other/y": 13} {
		provider.Put(key, size, "STANDARD")
	}
	record := composeOver(store, store, thisMachine(), localfs.NewSource("test"), home, "test", newCursorSecret(), listingread.Options{OpenLive: func(ctx context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		if bucket.EndpointURL == nil || *bucket.EndpointURL != endpoint {
			t.Errorf("a lister was opened at %v, want %s", bucket.EndpointURL, endpoint)
		}
		return swath.Open(ctx, "s3://"+bucket.Name, swath.Options{Endpoint: provider.URL, Anonymous: true, S3: swath.S3Options{Region: "auto", PathStyle: true, Compat: "r2"}})
	}})

	serve := wiredServer(t, record.backend())
	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "archive", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "lake", "region": "auto", "endpoint_url": "`+endpoint+`", "path_style": true}, "live_listing": true}`)
	if status != http.StatusCreated {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	id, err := extid.ParseStorageID(swathtest.At(created, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}

	usage, err := record.explore.SummarizeLive(ctx, id, "logs/", explore.UsageQuery{}, time.Minute, false)
	if err != nil || usage.Subtree.Files != 3 || usage.Subtree.SizeBytes != 15 || usage.Truncated {
		t.Errorf("live usage of logs/ = %+v, %v; want 3 files of 15 bytes", usage.Subtree, err)
	}

	layouts, _, err := record.explore.LivePathPatterns(ctx, id, "logs/", time.Minute, false)
	if err != nil || layouts.Total.Count != 3 || layouts.Total.Size != 15 {
		t.Errorf("live patterns of logs/ = %+v, %v; want 3 files of 15 bytes", layouts.Total, err)
	}
}
