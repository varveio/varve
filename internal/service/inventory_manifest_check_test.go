// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// manifestChecks is a record with a remote listing of 450 key prefixes in
// use, whose store counts the metadata requests that check its manifest.
type manifestChecks struct {
	backend server.Backend
	remote  *swathtest.FakeS3
	client  *apiv1.ClientWithResponses
	id      extid.StorageID
}

func newManifestChecks(t *testing.T) manifestChecks {
	t.Helper()
	sizes := map[string]int64{}
	for index := range 450 {
		sizes[fmt.Sprintf("d%03d/o", index)] = int64(index)
	}
	remote := swathtest.ServeS3(t, swathtest.KeyListing(t, sizes))
	home := Home(t.TempDir())
	backend, closeBackend, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeBackend() })
	record := v1Over(t, backend, home)
	id := swathtest.StorageIDOf(t, record.SwathTestBucket(t, "fixture-bucket"))
	if _, err := attachBucketHandle(t.Context(), home.DatabasePath(), id, "s3://datasets/run/"); err != nil {
		t.Fatal(err)
	}
	return manifestChecks{backend: backend, remote: remote, client: record.Client, id: id}
}

// heads is how many metadata requests read makes.
func (checks manifestChecks) heads(read func()) int {
	before := checks.remote.HeadCount()
	read()
	return checks.remote.HeadCount() - before
}

func (checks manifestChecks) page(t *testing.T, params apiv1.ListEntriesParams) (*apiv1.ListEntriesResponse, error) {
	t.Helper()
	return checks.client.ListEntriesWithResponse(t.Context(), checks.id.String(), &params)
}

// Each client request checks the manifest of the listing in use once,
// however many reads it makes of it. The same reads outside a request each
// check it.
func TestARequestChecksTheManifestOnce(t *testing.T) {
	checks := newManifestChecks(t)
	root, inside, bySize, limit := "", "d001/", apiv1.EntrySortSize, 10
	list := func(params apiv1.ListEntriesParams) func() {
		return func() {
			if _, err := checks.page(t, params); err != nil {
				t.Fatal(err)
			}
		}
	}
	usage := func() {
		_, err := checks.client.GetUsageWithResponse(t.Context(), checks.id.String(), &apiv1.GetUsageParams{Path: &root})
		if err != nil {
			t.Fatal(err)
		}
	}
	list(apiv1.ListEntriesParams{Path: &root, Limit: &limit})()

	for _, read := range []struct {
		name            string
		request         func()
		outside         func(context.Context) error
		requestChecks   int
		uncheckedChecks int
	}{
		{"a page by name", list(apiv1.ListEntriesParams{Path: &root, Limit: &limit}), func(ctx context.Context) error {
			_, err := checks.backend.Explore.ListEntries(ctx, checks.id, root, explore.EntriesRequest{Limit: limit})
			return err
		}, 1, 1},
		// The names are one read, and each 200 of the prefixes' sums another.
		{"a level read for a sort", list(apiv1.ListEntriesParams{Path: &root, Sort: &bySize, Limit: &limit}), func(ctx context.Context) error {
			_, err := checks.backend.Explore.ListEntries(ctx, checks.id, root, explore.EntriesRequest{Limit: limit, Sort: explore.EntrySortSize})
			return err
		}, 1, 4},
		// How many rows it reads is one read, and the report another.
		{"usage", usage, func(ctx context.Context) error {
			_, err := checks.backend.Explore.Summarize(ctx, checks.id, root, explore.UsageQuery{Depth: 1})
			return err
		}, 1, 2},
	} {
		// Another level takes the place of the one held for a sort.
		displace := list(apiv1.ListEntriesParams{Path: &inside, Sort: &bySize, Limit: &limit})
		displace()
		if got := checks.heads(read.request); got != read.requestChecks {
			t.Errorf("%s made %d metadata requests in a client request, want %d", read.name, got, read.requestChecks)
		}
		displace()
		if got := checks.heads(func() {
			if err := read.outside(t.Context()); err != nil {
				t.Fatal(err)
			}
		}); got != read.uncheckedChecks {
			t.Errorf("%s made %d metadata requests outside one, want %d", read.name, got, read.uncheckedChecks)
		}
	}
}

// A request that has checked the manifest finishes on the version it
// started with once the manifest is replaced or gone. The next request is
// refused, a page that continues a level already held included.
func TestAReplacedManifestIsRefusedFromTheNextRequest(t *testing.T) {
	for _, change := range []struct {
		name string
		make func(*swathtest.FakeS3)
	}{
		{"replaced", func(remote *swathtest.FakeS3) { remote.Replace("manifest.json", nil, `"replacement"`) }},
		{"removed", func(remote *swathtest.FakeS3) { remote.Remove("manifest.json") }},
	} {
		t.Run(change.name, func(t *testing.T) {
			checks := newManifestChecks(t)
			root, bySize, limit := "", apiv1.EntrySortSize, 10
			first, err := checks.page(t, apiv1.ListEntriesParams{Path: &root, Sort: &bySize, Limit: &limit})
			if err != nil || first.JSON200.NextCursor == nil {
				t.Fatalf("first page = %+v, %v", first, err)
			}

			request, end := storage.WithInventoryRequest(t.Context())
			read := func(path string) error {
				_, err := checks.backend.Explore.ListEntries(request, checks.id, path, explore.EntriesRequest{Limit: limit})
				return err
			}
			if err := read("d001/"); err != nil {
				t.Fatal(err)
			}
			change.make(checks.remote)
			if err := read("d002/"); err != nil {
				t.Errorf("read of a request begun before = %v, want it to finish", err)
			}
			end()
			swathtest.AssertUnusableInventory(t, read("d002/"))

			for name, params := range map[string]apiv1.ListEntriesParams{
				"next request":       {Path: &root, Limit: &limit},
				"continuation":       {Path: &root, Sort: &bySize, Limit: &limit, Cursor: first.JSON200.NextCursor},
				"level already held": {Path: &root, Sort: &bySize, Limit: &limit},
			} {
				_, err := checks.page(t, params)
				var refusal *apierr.Error
				if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeInventoryNotUsable {
					t.Errorf("%s = %v, want INVENTORY_NOT_USABLE", name, err)
				}
			}
		})
	}
}

// A part replaced during a request is refused by the read that fetches it:
// the request's check of the manifest does not stand for its parts.
func TestARequestStillPinsEachPart(t *testing.T) {
	remote := swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	home := Home(t.TempDir())
	backend, closeBackend, err := OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeBackend() }()
	id := swathtest.StorageIDOf(t, v1Over(t, backend, home).SwathTestBucket(t, "fixture-bucket"))
	if _, err := attachBucketHandle(t.Context(), home.DatabasePath(), id, "s3://datasets/run/"); err != nil {
		t.Fatal(err)
	}

	request, end := storage.WithInventoryRequest(t.Context())
	defer end()
	if _, err := backend.Explore.ListEntries(request, id, "a/", explore.EntriesRequest{Limit: 1}); err != nil {
		t.Fatal(err)
	}
	remote.Replace("data/part-00001.parquet", nil, `"replacement"`)
	_, err = backend.Explore.ListEntries(request, id, "", explore.EntriesRequest{Limit: 1000})
	swathtest.AssertUnusableInventory(t, err)
}
