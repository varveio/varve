// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

func TestImportLocationComponents(t *testing.T) {
	base := t.TempDir()
	dataset := filepath.Join(base, "real", "dataset")
	if err := os.CopyFS(dataset, os.DirFS(swathFixture(t, gcsFixture))); err != nil {
		t.Fatal(err)
	}

	t.Run("plain", func(t *testing.T) {
		record := newWiredRecord(t)
		id := record.addGCSBucket(t, "fixture-gcs")
		status, answer := record.importing(t, id, map[string]any{"location": dataset})
		if status != http.StatusCreated || answer["created"] != true {
			t.Fatalf("plain import = %d %v", status, answer)
		}
	})

	t.Run("directory link", func(t *testing.T) {
		sel := filepath.Join(base, "sel")
		if err := os.Mkdir(sel, 0700); err != nil {
			t.Fatal(err)
		}
		testtemp.DirectoryLink(t, filepath.Join("..", "real"), filepath.Join(sel, "via"))

		record := newWiredRecord(t)
		id := record.addGCSBucket(t, "fixture-gcs")
		status, answer := record.importing(t, id, map[string]any{"location": filepath.Join(sel, "via", "dataset")})
		wantError(t, "intermediate directory link", status, answer, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"reason": "not_a_listing"})
		if page := record.inventories(t, ""); page["total"] != float64(0) {
			t.Fatalf("inventories after refusal = %v", page)
		}
	})
}
