// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestAzureContainerReadLive reads an Azure container with live listing on
// through the backend the command line composes, its provider a fake
// lister: listEntries lists a level live, a registration's first
// observation and refreshPath read a path live, and a level or a walk that
// swath's lister does not answer (listing.ErrUnsupported) is
// STORAGE_NOT_LISTABLE with nothing published, never an empty or partial
// answer. Each lister is opened for the container by its storage account,
// and the record holds none of the credentials the environment has.
func TestAzureContainerReadLive(t *testing.T) {
	t.Setenv("AZURE_STORAGE_KEY", swathtest.AzureSecret)
	t.Setenv("AZURE_STORAGE_SAS_TOKEN", "sv=2026-01-01&sig="+swathtest.AzureSecret)
	ctx := t.Context()
	_, home := openInventoryTestRecord(t)
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := composeRecord(store, home, "test", nil)

	size := int64(5)
	var opened []storage.BucketRecord
	listingread.SetOpenLiveForTest(record.Reads, nil, func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		opened = append(opened, bucket)
		return swathtest.PageLister{Answer: func(request listing.PageRequest) (listing.Page, error) {
			if string(request.Prefix) == "deep/" {
				return listing.Page{}, refusedFor(listing.ErrUnorderedLevel, fmt.Errorf("%w: Azure Blob container \"images\" lists the level of \"deep/\" in an order that is not byte order", listing.ErrUnsupported))
			}
			return swathtest.CompletedPage("",
				listing.Entry{Key: []byte("a.jpg"), Kind: listing.KindObject, Size: &size},
				listing.Entry{Key: []byte("shots/"), Kind: listing.KindPrefix},
			), nil
		}}, nil
	})
	walk := &walkLister{batches: []listing.WalkBatch{{Entries: []listing.Entry{
		{Key: []byte("shots/2026/x.jpg"), Kind: listing.KindObject, Size: &size},
	}}}}
	listingread.SetResolverOpenLiveForTest(record.Resolver, func(_ context.Context, bucket storage.BucketRecord, _ bool) (swathsource.Lister, error) {
		opened = append(opened, bucket)
		return walk, nil
	})
	serve := wiredServer(t, record.backend())

	status, created := serve(http.MethodPost, "/api/v1/storage", `{"slug": "media", "uri": "az://mediastore/images", "live_listing": true}`)
	if status != http.StatusCreated || swathtest.At(created, "storage.live_listing") != true {
		t.Fatalf("addStorage = %d %v", status, created)
	}
	id := swathtest.At(created, "storage.id").(string)

	status, entries := serve(http.MethodGet, "/api/v1/storage/media/entries?source=live", "")
	if status != http.StatusOK || swathtest.At(entries, "listing.source") != "live" || len(swathtest.At(entries, "items").([]any)) != 2 {
		t.Fatalf("listEntries live = %d %v", status, entries)
	}

	status, registered := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "shots/"}`)
	if status != http.StatusCreated || swathtest.At(registered, "refresh.outcome") != "succeeded" || swathtest.At(registered, "refresh.source") != "live" || swathtest.At(registered, "registration.observation.subtree.size_bytes") != 5.0 {
		t.Fatalf("registerPath = %d %v", status, registered)
	}

	size = 7
	walk.batches[0].Entries = append(walk.batches[0].Entries, listing.Entry{Key: []byte("shots/2026/y.jpg"), Kind: listing.KindObject, Size: &size})
	status, refreshed := serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/", `{}`)
	if status != http.StatusOK || swathtest.At(refreshed, "source") != "live" || swathtest.At(refreshed, "registration.observation.subtree.size_bytes") != 14.0 {
		t.Fatalf("refreshPath = %d %v", status, refreshed)
	}

	wantNotListable := func(name string, status int, answer map[string]any) {
		t.Helper()
		if status != http.StatusConflict || swathtest.At(answer, "error.code") != "STORAGE_NOT_LISTABLE" || swathtest.At(answer, "error.details.protocol") != "azure_blob" || swathtest.At(answer, "error.details.storage_id") != id {
			t.Fatalf("%s = %d %v, want STORAGE_NOT_LISTABLE", name, status, answer)
		}
		if message := swathtest.At(answer, "error.message").(string); !strings.Contains(message, "media") || strings.Contains(message, "not byte order") || strings.Contains(message, "hierarchical namespace (") {
			t.Fatalf("%s message = %q, want the storage named and no lister's words", name, message)
		}
	}
	status, answer := serve(http.MethodGet, "/api/v1/storage/media/entries?source=live&path=deep/", "")
	wantNotListable("listEntries of a level swath does not answer", status, answer)

	walk.batches, walk.walkErr = nil, refusedFor(listing.ErrNotFlat, fmt.Errorf("%w: Azure Blob: account mediastore has a hierarchical namespace (Get Account Information); only flat accounts are listed", listing.ErrUnsupported))
	status, answer = serve(http.MethodPost, "/api/v1/storage/media/path/refresh?path=shots/", `{}`)
	wantNotListable("refreshPath of a hierarchical namespace", status, answer)
	status, path := serve(http.MethodGet, "/api/v1/storage/media/path?path="+url.QueryEscape("shots/"), "")
	if status != http.StatusOK || swathtest.At(path, "observation.subtree.size_bytes") != 14.0 {
		t.Fatalf("after the refusal the path reads %d %v, want the refresh before it", status, path)
	}

	status, receipt := serve(http.MethodPost, "/api/v1/storage/media/paths", `{"path": "clips/"}`)
	if status != http.StatusCreated || swathtest.At(receipt, "refresh.outcome") != "failed" || swathtest.At(receipt, "refresh.error.code") != "STORAGE_NOT_LISTABLE" || swathtest.At(receipt, "registration.observation") != nil {
		t.Fatalf("registerPath of a hierarchical namespace = %d %v", status, receipt)
	}

	if len(opened) == 0 {
		t.Fatal("no lister was opened")
	}
	for _, bucket := range opened {
		if bucket.Provider != storage.BucketProviderAzure || bucket.Namespace != "mediastore" || bucket.Name != "images" {
			t.Fatalf("a lister was opened for %+v, want mediastore's container images", bucket)
		}
	}
	status, shown := serve(http.MethodGet, "/api/v1/storage/media", "")
	if status != http.StatusOK || swathtest.At(shown, "live_listing") != true || strings.Contains(fmt.Sprint(shown), swathtest.AzureSecret) {
		t.Fatalf("getStorage = %d %v", status, shown)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	recordFiles, err := filepath.Glob(home.DatabasePath() + "*")
	if err != nil || len(recordFiles) == 0 {
		t.Fatalf("record files = %v, %v", recordFiles, err)
	}
	for _, name := range recordFiles {
		content, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(content, []byte(swathtest.AzureSecret)) {
			t.Fatalf("%s holds the environment's Azure credential", name)
		}
	}
}

// refusedFor is err marked with reason, as swath marks a refusal of a live
// source (listing.ErrNotFlat, listing.ErrUnorderedLevel): it matches both,
// with err's message.
func refusedFor(reason, err error) error {
	return refusal{err, reason}
}

type refusal struct {
	error
	reason error
}

func (err refusal) Unwrap() []error {
	return []error{err.error, err.reason}
}
