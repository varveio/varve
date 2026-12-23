// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "testing"

// BucketPrefixDataset is a copy of the GCSObjects dataset whose manifest
// names prefix as its scope and uri as its source, with no parts when
// empty.
func BucketPrefixDataset(t *testing.T, prefix, uri string, empty bool) string {
	t.Helper()
	dataset := Copy(t, Dataset(t, GCSObjects))
	if empty {
		KeepParts(t, dataset, 0)
	}
	EditManifest(t, dataset, func(manifest map[string]any) {
		swath := Extension(manifest)
		swath["scope"] = map[string]any{"kind": "prefix", "prefix": prefix}
		swath["source"].(map[string]any)["uri"] = uri
	})
	return dataset
}
