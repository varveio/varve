// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestCanonicalImportLocation(t *testing.T) {
	root := t.TempDir()
	run := filepath.Join(root, "swath", "run")
	for location, want := range map[string]string{
		run + "/":                run,
		root + "//swath/./run":   run,
		"s3://inventories/run":   "s3://inventories/run/",
		"gs://inventories/run/":  "gs://inventories/run/",
		"s3://inventories":       "s3://inventories/",
		"s3://inventories/a%20b": "s3://inventories/a%20b/",
	} {
		got, err := storage.ImportLocation(location)
		if err != nil || got != want {
			t.Fatalf("%q = (%q, %v), want %q", location, got, err, want)
		}
	}
}
