// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/explore"
)

// TestBucketNamePageReportsACountingFailure sizes a page whose prefix has
// an object at its own key, and whose count of rows fails at once, long
// before the time to size ends: the page fails with the count's error,
// and is not answered with the prefix unsized as if its time had ended.
func TestBucketNamePageReportsACountingFailure(t *testing.T) {
	source := &listingSource{sizeRows: sizeRowLimit, sizeTime: time.Minute, sizeBatch: sizeBatchRows}
	failure := errors.New("the key pages of a part cannot be read")
	rows := func(context.Context, [][]byte) ([]int64, error) { return nil, failure }
	entries := []listing.Entry{{Key: []byte("s4/"), Kind: listing.KindPrefix}}
	objects := map[string]*listing.Entry{"s4/": {Key: []byte("s4/")}}

	_, _, unsized, err := source.boundedSummaries(t.Context(), t.Context(), nil, rows, explore.BucketChildrenRequest{BoundedSums: true}, entries, objects)
	if !errors.Is(err, failure) {
		t.Errorf("sizing = unsized %v, error %v, want the count's error", unsized, err)
	}
}
