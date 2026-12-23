// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// listedFilters is the coverage.filters the manifest in folder records.
func listedFilters(t *testing.T, folder string) []string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(folder, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Extensions struct {
			Swath struct {
				Coverage struct {
					Filters []struct {
						Filter string `json:"filter"`
					} `json:"filters"`
				} `json:"coverage"`
			} `json:"swath"`
		} `json:"extensions"`
	}
	if err := json.Unmarshal(content, &manifest); err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, filter := range manifest.Extensions.Swath.Coverage.Filters {
		names = append(names, filter.Filter)
	}
	return names
}

// TestManagedListingKeptToOneFilesystemThatMetNoOtherIsFull lists a tree
// on one device, with the record's home outside it, through the lister of
// the production backend: swath keeps the listing to its root's
// filesystem, it reads every entry and meets the top of no other mount, so
// it settles full.
func TestManagedListingKeptToOneFilesystemThatMetNoOtherIsFull(t *testing.T) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "data", "sub", "b.txt"), []byte("bbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), work)

	ended := record.ListOnce(t)
	if filters := listedFilters(t, ended["location"].(string)); len(filters) != 1 || filters[0] != "one_file_system" {
		t.Fatalf("the listing's filters = %v, want one_file_system alone", filters)
	}
	if coverage := ended["result"].(map[string]any)["coverage"]; coverage != "full" {
		t.Fatalf("coverage = %v, want full", coverage)
	}
}
