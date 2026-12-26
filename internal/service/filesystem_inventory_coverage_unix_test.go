// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
)

// requestInventory requests an inventory of the Filesystem work of
// record through the production backend, waits for it to settle, and
// returns it as read then: completed and in use.
func requestInventory(t *testing.T, record *listerRecord) map[string]any {
	t.Helper()
	settled := record.ListOnce(t)
	if settled["in_use"] != true {
		t.Fatalf("settled inventory = %v, want it in use", settled)
	}
	return settled
}

// settledCoverage is the coverage of a settled inventory's result.
func settledCoverage(settled map[string]any) any {
	return settled["result"].(map[string]any)["coverage"]
}

// keptFromInventory refreshes path from the inventory in use through
// refreshPath of the production backend, and returns the reason it kept
// what it had, or "" when it did not keep it.
func keptFromInventory(t *testing.T, ctx context.Context, harness refreshHarness, path string) string {
	t.Helper()
	status, body := harness.Refresh(t, ctx, harness.ID.String(), path, `{"source": "inventory"}`)
	if status != http.StatusOK {
		t.Fatalf("refresh of %q from the inventory = %d %v", path, status, body)
	}
	unchanged, _ := swathtest.At(body, "unchanged").([]any)
	if swathtest.At(body, "updated_count") != 0.0 || len(unchanged) != 1 {
		t.Fatalf("refresh of %q from the inventory = %v, want it kept", path, body)
	}
	reason, _ := swathtest.At(unchanged[0], "reason").(string)
	return reason
}

// wiredHarness is a refreshHarness of the Filesystem id at root, over the
// production backend of the record at home.
func wiredHarness(t *testing.T, home Home, id extid.StorageID, root string) refreshHarness {
	t.Helper()
	return refreshHarness{RefreshHarness: swathtest.WiredRefreshHarness(t, string(home), id, root, func() (server.Backend, func() error, error) {
		return OpenBackendWith(t.Context(), home, "test", testOptions())
	})}
}

// TestRequestedFilesystemInventoryOnOneDeviceLeftNothingOut requests an
// inventory of a tree on one device that the listing reads whole: it is
// kept to its root's filesystem, met no top of another mount and could
// read everything, so it is full, and a path registered after it began,
// at which it found nothing, keeps what it had because it was registered
// later.
func TestRequestedFilesystemInventoryOnOneDeviceLeftNothingOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	home := Home(filepath.Join(t.TempDir(), "home"))
	root := t.TempDir()
	record := openListerRecord(t, home, root)
	harness := wiredHarness(t, home, record.WorkID(t), root)
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "b.txt"), []byte("bbb"), 0o600); err != nil {
		t.Fatal(err)
	}

	settled := requestInventory(t, record)
	if coverage := settledCoverage(settled); coverage != "full" {
		t.Fatalf("coverage = %v, want full for a listing kept to one filesystem that met no other", coverage)
	}

	harness.Register(t, "later")
	if reason := keptFromInventory(t, ctx, harness, "later"); reason != "registered_later" {
		t.Fatalf("later kept for %q, want registered_later", reason)
	}
}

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
