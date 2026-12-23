// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"strings"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// TestUsageOfAListingWithoutLinkCountsDependsOnItsTier reads one Windows
// file whose row records its length and space on disk but no link count
// or device. At the links tier swath opened it and failed, as for a locked
// file: the usage report leaves it out and counts it. At the stat tier
// Windows records no link count for any file, so the report is refused as
// one the inventory cannot serve, and says why.
func TestUsageOfAListingWithoutLinkCountsDependsOnItsTier(t *testing.T) {
	file := listing.Entry{Key: []byte("pagefile.sys"), Kind: listing.KindFile, Size: new(int64(1 << 30)), AllocatedBytes: new(int64(1 << 30))}
	readable := listing.Entry{Key: []byte("readme.txt"), Kind: listing.KindFile, Size: new(int64(5)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))}
	inventory := reversedInventory{entries: []listing.Entry{file, readable}}
	request := usage.Request{FilesystemMeasures: true, Components: true}

	for _, tier := range []string{"links", "stat"} {
		metadata := reader.Metadata{Collected: &reader.Collected{Metadata: new(tier)}}
		objects, err := usageObjects(t.Context(), inventory, metadata, true)
		if err != nil {
			t.Fatal(err)
		}
		result, err := usage.Compute(t.Context(), usage.Run{Objects: objects}, request)
		if tier == "links" {
			if err != nil || result.UncountedEntries != 1 || result.Total.Objects != 1 || result.Total.Bytes != 5 {
				t.Errorf("links tier = (%+v, %d uncounted, %v), want readme.txt alone and the locked file counted apart", result.Total, result.UncountedEntries, err)
			}
			continue
		}
		refusal := usageCause(err)
		if !swathtest.HasCode(refusal, apierr.CodeNotImplemented) || !strings.Contains(refusal.Error(), "link counts") {
			t.Errorf("stat tier = %v, want NOT_IMPLEMENTED naming the missing link counts", refusal)
		}
	}
}
