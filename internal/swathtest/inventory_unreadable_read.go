// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// DamageInventoryKeyPage overwrites the start of the first key data page
// of the first part of the dataset at location, keeping the part's length,
// footer and manifest, so a read of that page fails.
func DamageInventoryKeyPage(t *testing.T, location string) {
	t.Helper()
	part, err := os.OpenFile(filepath.Join(location, "data", "part-00000.parquet"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// This fixture's first key data page starts after the four-byte magic.
	// Keep the part length, footer and manifest intact.
	const keyPageOffset = 4
	_, writeErr := part.WriteAt(make([]byte, 16), keyPageOffset)
	if err := errors.Join(writeErr, part.Close()); err != nil {
		t.Fatal(err)
	}
}
