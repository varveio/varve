// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "testing"

// OneFilesystemListing is a listing of root made elsewhere and kept to one
// filesystem, so that it can feed a refresh.
func OneFilesystemListing(t *testing.T, root string) string {
	t.Helper()
	listing := LocalAt(t, LocalEntries, root)
	EditManifest(t, listing, func(manifest map[string]any) {
		Extension(manifest)["coverage"].(map[string]any)["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
	})
	return listing
}
