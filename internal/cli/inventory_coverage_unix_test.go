// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestInventoryCompletedCoverageText(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}

	root := testtemp.ResolvedDir(t)
	locked := filepath.Join(root, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"visible", "locked/hidden"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o700); err != nil {
			t.Error(err)
		}
	})

	// The root, the unread directory and the visible file each hold their
	// own blocks; the unread directory's contents are not counted.
	var allocated int64
	for _, path := range []string{root, locked, filepath.Join(root, "visible")} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		allocated += int64(info.Sys().(*syscall.Stat_t).Blocks) * 512
	}
	onDisk := formatBytes(allocated)

	home, backend, listener, storageID := openWorkInventoryRecord(t, root)

	const note = "note: 1 entry could not be read\n"
	created := runAgainst(t, listener, "inventory", "create", "work")
	id, _, _ := strings.Cut(created.stdout, " ")
	if !strings.HasPrefix(id, "inv_") {
		t.Fatalf("create receipt: %+v", created)
	}
	t.Run("create receipt", func(t *testing.T) {
		created.check(t, commandRun{
			stdout: id + " completed (1 file, " + onDisk + " on disk), in use\n",
			stderr: note + "note: work keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit work --inventory-retention all\n",
		})
	})
	t.Run("show", func(t *testing.T) {
		// The listing records the root's own blocks: On disk leaves
		// nothing out.
		shown := runAgainst(t, listener, "inventory", "show", id)
		assertInventoryCoverageText(t, shown, "1", "5 B", note)
	})

	t.Run("resume receipt", func(t *testing.T) {
		// Seed only the abandoned attempt. Resume must actually list the tree
		// and settle its own result before the CLI can print the receipt.
		now := time.Now()
		payload, err := extid.NewPayload(now, strings.NewReader(strings.Repeat("x", 16)))
		if err != nil {
			t.Fatal(err)
		}
		id := extid.NewInventoryID(payload).String()
		folder := filepath.Join(home.InventoriesDirectory(), storageID.String(), id)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		pending := storage.PendingInventory{ID: payload, StorageID: storageID, RequestedAt: now}
		if _, inserted, err := recordStore(t, backend).InsertPendingInventory(t.Context(), pending); err != nil || !inserted {
			t.Fatalf("record the abandoned attempt: inserted %t, %v", inserted, err)
		}

		runAgainst(t, listener, "inventory", "resume", id).check(t, commandRun{
			stdout: "Resumed " + id + "\n" + id + " completed (1 file, " + onDisk + " on disk), in use\n",
			stderr: note,
		})
	})

	t.Run("unread and filtered", func(t *testing.T) {
		location := filepath.Join(testtemp.ResolvedDir(t), "listing")
		if code := swath.Main(t.Context(), "test", []string{"list", root, "-o", location, "--exclude", "absent"}, io.Discard, io.Discard); code != 3 {
			t.Fatalf("filtered listing exit = %d, want partial listing exit 3", code)
		}
		filtered := runAgainst(t, listener, "inventory", "import", "work", location, "--no-use", "-o", "json")
		var receipt struct {
			Inventory struct {
				ID string
			}
		}
		if err := json.Unmarshal([]byte(filtered.stdout), &receipt); err != nil || filtered.exit != 0 || receipt.Inventory.ID == "" {
			t.Fatalf("import filtered listing: %+v, decode error: %v", filtered, err)
		}

		// A filtered listing records no space on disk for the root: On
		// disk is the known part, and the note says what it leaves out.
		// The pattern excludes nothing, so the listing counts the visible
		// file and its known part is a figure on any disk; on tmpfs a
		// folder takes no blocks, and a sum of folders alone would be
		// unknown.
		shown := runAgainst(t, listener, "inventory", "show", receipt.Inventory.ID)
		assertInventoryCoverageText(t, shown, "at least 1", "5 B", "note: 1 entry under work: has no recorded space on disk and is not in On disk\n")
	})
}

func assertInventoryCoverageText(t *testing.T, shown commandRun, files, size, stderr string) {
	t.Helper()
	if shown.exit != 0 || shown.stderr != stderr {
		t.Errorf("show exit = %d, stderr = %q, want exit 0 and stderr %q", shown.exit, shown.stderr, stderr)
	}
	fields := make(map[string]string)
	for _, line := range strings.Split(shown.stdout, "\n") {
		key, value, _ := strings.Cut(line, ":")
		fields[key] = strings.TrimSpace(value)
	}
	for key, want := range map[string]string{"Status": "completed", "Coverage": "truncated", "Files": files, "Size": size} {
		if fields[key] != want {
			t.Errorf("show %s = %q, want %q", key, fields[key], want)
		}
	}
}

// openWorkInventoryRecord opens a record and serves its registered work Filesystem.
func openWorkInventoryRecord(t *testing.T, root string) (service.Home, server.Backend, *httptest.Server, extid.StorageID) {
	t.Helper()
	t.Setenv("VARVE_OUTPUT", "")
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}))

	home := service.Home(t.TempDir())
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	handler := service.NewAPIHandler(backend)
	listener := httptest.NewServer(handler)
	t.Cleanup(listener.Close)

	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"kind":"filesystem","slug":"work","settings":{"path":%q}}`, root)
	added, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil || added.JSON201 == nil {
		t.Fatalf("add work: %v, %+v", err, added)
	}
	storageID, err := extid.ParseStorageID(added.JSON201.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}

	return home, backend, listener, storageID
}
