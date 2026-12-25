// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// refreshPaths refreshes each registered path of a Filesystem, with the
// registered paths under it, from source, and answers the refreshes in
// order. A refresh that fails fails the test.
func refreshPaths(ctx context.Context, t *testing.T, selected *v1Record, id extid.StorageID, request storage.PathRefreshRequest, paths ...string) []storage.PathRefreshResult {
	t.Helper()

	results := make([]storage.PathRefreshResult, 0, len(paths))
	for _, path := range paths {
		result, err := selected.backend.Refresher.RefreshPath(ctx, id, path, request)
		if err != nil {
			t.Fatalf("refresh %q = %v", path, err)
		}
		results = append(results, result)
	}
	return results
}
