// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package service

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestReadOfAnInventoryWhoseFileIsNotRegular reads the inventory in use
// when its manifest or its files of entries are symbolic links, named
// pipes or sockets (testReadOfAnInventoryWhoseFileIsReplaced).
func TestReadOfAnInventoryWhoseFileIsNotRegular(t *testing.T) {
	// A socket's address is relative to the working directory, so that it
	// stays within a socket path's length.
	socket := func(t *testing.T, path string) error {
		t.Chdir(filepath.Dir(path))
		listener, err := net.Listen("unix", filepath.Base(path))
		if err == nil {
			t.Cleanup(func() { _ = listener.Close() })
		}
		return err
	}
	testReadOfAnInventoryWhoseFileIsReplaced(t, []fileReplacement{
		{"link", func(_ *testing.T, path string) error { return os.Symlink(filepath.Base(path)+".real", path) }},
		{"named pipe", func(_ *testing.T, path string) error { return syscall.Mkfifo(path, 0o600) }},
		{"socket", socket},
	})
}

func TestInventoryInUseRefusesUnreadableManifest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}

	record := openV1Record(t)
	disk, root := record.InventoryFilesystem(t)
	location := swathtest.OneFilesystemListing(t, root)
	imported, err := record.ImportListing(t.Context(), disk.ID, swathtest.Import{Location: location})
	if err != nil {
		t.Fatal(err)
	}
	if !imported.Inventory.InUse {
		t.Fatalf("inventory was not put in use: %+v", imported.Inventory.UseError)
	}

	serve := wiredServer(t, record.backend)
	base := "/api/v1/storage/" + disk.ID + "/"
	routes := []string{"entries", "path-patterns", "usage", "usage?include=tags&include=timeline"}
	for _, route := range routes {
		if status, body := serve(http.MethodGet, base+route, ""); status != http.StatusOK {
			t.Fatalf("read %s before permission change = %d %v, want 200", route, status, body)
		}
	}

	// The server reads its copy, and no more the folder it came from.
	kept := *imported.Inventory.Location
	if kept == location {
		t.Fatalf("the inventory is at %s, want a copy of it", kept)
	}
	testtemp.Unreadable(t, filepath.Join(kept, "manifest.json"))

	want := map[string]any{
		"storage_id":   disk.ID,
		"inventory_id": imported.Inventory.ID,
		"reason":       "unreadable",
	}
	for _, route := range routes {
		t.Run(route, func(t *testing.T) {
			status, body := serve(http.MethodGet, base+route, "")
			failure, _ := body["error"].(map[string]any)
			if status != http.StatusConflict || failure["code"] != "INVENTORY_NOT_USABLE" || !reflect.DeepEqual(failure["details"], want) {
				t.Fatalf("response = %d %v, want 409 INVENTORY_NOT_USABLE with details %v", status, failure, want)
			}
		})
	}
}
