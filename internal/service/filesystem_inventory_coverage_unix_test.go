// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"context"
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
