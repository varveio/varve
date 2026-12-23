// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
)

// Publish between the lookup of the selected handle and that of its coverage.
type summaryVersionStore struct {
	*sqlite.Store
	beforeRecord func()
}

func (s *summaryVersionStore) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	if publish := s.beforeRecord; publish != nil {
		s.beforeRecord = nil
		publish()
	}
	return s.Store.GetInventoryRecord(ctx, id)
}

func TestPathPatternsRetriesPublication(t *testing.T) {
	for _, point := range []string{"before record", "before listing"} {
		t.Run(point, func(t *testing.T) {
			record := newVersionedRecord(t)
			store := &summaryVersionStore{Store: record.lister.store}
			h := record.handle(t)
			// The first version has only b.bin in data/ and a gap.
			if err := os.Remove(filepath.Join(record.work, "data", "a.txt")); err != nil {
				t.Fatal(err)
			}
			partial := swathtest.WriteInventoryVersion(t, h.Location, h.ManifestSHA256, record.work, "data/")
			totals := storage.InventoryTotals{ObjectCount: new(int64(3)), TotalBytes: new(int64(5017))}
			swathtest.PublishInventoryVersion(t, store.Store, record.id, *h.InventoryID, h.ManifestSHA256,
				partial.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", *h.ListingFinishedAt, partial.PublishedAt)
			record.write(t, "data/new.txt", 100)

			// Repair the gap under the same inventory ID while the request is in progress.
			var current string
			publish := func() { current = record.version(t) }
			var request explore.PatternsRequest
			if point == "before record" {
				store.beforeRecord = publish
			} else {
				request.Begin = func(ctx context.Context) (context.Context, func(), error) {
					publish()
					// The browser can reopen the newer listing when the old one is gone.
					if err := os.Remove(swathtest.VersionFile(t, h.Location, partial.ManifestSHA256)); err != nil {
						t.Fatal(err)
					}
					return ctx, func() {}, nil
				}
			}
			source := listingread.New(store.Store, listingread.Options{})
			t.Cleanup(func() { _ = source.Close() })
			service := teststorage.NewExplore(store, explore.Readers{Usages: source}, nil)
			answer, err := service.PathPatterns(t.Context(), record.id, "data", request)
			if err != nil {
				t.Fatal(err)
			}
			facts := answer.Inventory.Result
			if answer.Summary.Total.Count != 2 || facts.Coverage != storage.InventoryCoverageFull || facts.ManifestSHA256 != current {
				t.Fatalf("got %d files with %s coverage at %s, want 2 with full coverage at %s",
					answer.Summary.Total.Count, facts.Coverage, facts.ManifestSHA256, current)
			}
		})
	}
}
