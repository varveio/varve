// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestAListingOfSystemFilesAloneKeepsAnUnreadableOne puts no listing of system
// files alone in the place of one that cannot be read, which may list others.
func TestAListingOfSystemFilesAloneKeepsAnUnreadableOne(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	system := filepath.Join(work, "System Volume Information")
	if err := os.Mkdir(system, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(system, "IndexerVolumeGuid"), make([]byte, 76), 0o644); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(home), work)
	list := func() map[string]any {
		t.Helper()
		_, answer := record.Create(t, "")
		return record.WaitFor(t, answer["inventory"].(map[string]any)["id"].(string), "completed", "failed")
	}

	if first := list(); first["in_use"] != true {
		t.Fatalf("the first listing = %v, want it in use", first)
	}
	if second := list(); second["in_use"] != true {
		t.Fatalf("a second listing of system files alone = %v, want it in use", second)
	}
	manifests, err := filepath.Glob(filepath.Join(home, "inventories", "*", "*", "manifest.json"))
	if err != nil || len(manifests) == 0 {
		t.Fatalf("manifests = %q, %v", manifests, err)
	}
	for _, manifest := range manifests {
		if err := os.WriteFile(manifest, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	third := list()
	if third["status"] != "completed" || third["in_use"] != false || swathtest.At(third, "use_error.details.reason") != "empty_listing" {
		t.Errorf("a listing beside one that cannot be read = %v, want it completed and not in use, empty_listing", third)
	}
}
