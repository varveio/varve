// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package service

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"golang.org/x/sys/unix"
)

// TestRequireFullPublishesAFolderWhoseOnlyExtraIsANestedMount refreshes,
// with require_full, a folder that is not registered and holds a nested
// mount: the mount is counted as one, is no shortfall, and the read is
// published, full, into the inventory in use, and the registered folder
// above reads full. The test is skipped where the host cannot mount.
func TestRequireFullPublishesAFolderWhoseOnlyExtraIsANestedMount(t *testing.T) {
	work := t.TempDir()
	mountPoint := filepath.Join(work, "data", "sub", "mount")
	if err := os.MkdirAll(mountPoint, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "data", "sub", "h.txt"), make([]byte, 5), 0o644); err != nil {
		t.Fatal(err)
	}
	record := openListerRecord(t, Home(filepath.Join(t.TempDir(), "home")), work)
	if status, body := record.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path":"data","refresh":false}`); status != http.StatusCreated {
		t.Fatalf("register data: %d %v", status, body)
	}
	listed := record.ListOnce(t)
	folder := partialFolder{PartialFolderRecord: swathtest.PartialFolderRecord{ListerRecord: record.ListerRecord, Inventory: listed["id"].(string)}}
	digest := folder.result(t)["manifest_digest"]

	if err := unix.Mount("tmpfs", mountPoint, "tmpfs", 0, "size=1m"); err != nil {
		t.Skipf("test host cannot create a nested mount: %v", err)
	}
	t.Cleanup(func() {
		if err := unix.Unmount(mountPoint, 0); err != nil {
			t.Errorf("unmount nested fixture: %v", err)
		}
	})
	if err := os.WriteFile(filepath.Join(mountPoint, "below"), []byte("not reached"), 0o644); err != nil {
		t.Fatal(err)
	}

	status, raw, answer := folder.refresh(t, "data/sub", `{"require_full":true}`)
	if status != http.StatusOK {
		t.Fatalf("refresh: %d %s, want the read published", status, raw)
	}
	swathtest.AssertUnreadCoverage(t, answer, "full", 0)
	if exclusions := answer["exclusions"].(map[string]any); exclusions["nested_mount"] != float64(1) {
		t.Fatalf("answer = %s, want one nested mount", raw)
	}
	if got := folder.result(t)["manifest_digest"]; got == digest {
		t.Fatalf("manifest digest = %v, want a new version", got)
	}
	swathtest.AssertUnreadCoverage(t, folder.Observation(t, "data"), "full", 0)
	swathtest.AssertUnreadCoverage(t, folder.result(t), "full", 0)
}
