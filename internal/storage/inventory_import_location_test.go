// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// TestInvalidInventoryNamesOrdinaryPath names a location whose "@" is part
// of an ordinary filename, as the command line sends ./missing@2026 or
// /missing@2026, and still names a location that may carry a query or a
// credential as "the location".
func TestInvalidInventoryNamesOrdinaryPath(t *testing.T) {
	importer := &InventoryImporter{store: anyStorage{}, listings: notAListing{}}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}

	root := t.TempDir()
	volumeRoot := filepath.VolumeName(root) + string(filepath.Separator)
	missing := filepath.Join(volumeRoot, "missing@2026")
	scratch := filepath.Join(root, "scratch")
	scratchMissing := filepath.Join(scratch, "missing@2026")
	for given, want := range map[string]string{
		scratchMissing:               "no listing that Varve can read is at " + scratchMissing,
		scratch + "/./missing@2026/": "no listing that Varve can read is at " + scratchMissing,
		filepath.Join(root, "listings", "work?sig=DEMO_TOKEN"): "no listing that Varve can read is at the location",
		missing:                          "no listing that Varve can read is at " + missing,
		"//user:DEMO_TOKEN@host/listing": "no listing that Varve can read is at the location",
		"s3://listings/work@DEMO_TOKEN/": "no listing that Varve can read is at the location",
		"s3://listings/work/":            "no listing that Varve can read is at s3://listings/work/",
	} {
		_, _, err := importer.Import(t.Context(), id, InventoryImportRequest{Location: given})
		refused := refusal(t, err)
		if refused.Message() != want {
			t.Errorf("%s: message %q, want %q", given, refused.Message(), want)
		}
		if strings.Contains(refused.Message(), "DEMO_TOKEN") {
			t.Errorf("%s: message %q echoes the secret", given, refused.Message())
		}
	}
}
