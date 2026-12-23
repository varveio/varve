// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"path/filepath"
	"testing"
)

// A dataset whose location is gone, or holds no manifest, is still the
// missing dataset its handle's errors name.
func TestOpenDatasetMissing(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	empty := t.TempDir()
	for name, location := range map[string]string{"gone": gone, "no manifest": empty} {
		listing, err := openDataset(t.Context(), location, nil, nil, DatasetReads{})
		if !errors.Is(err, errDatasetMissing) {
			_ = listing.Close()
			t.Errorf("%s: openDataset = %v, want errDatasetMissing", name, err)
		}
	}
}
