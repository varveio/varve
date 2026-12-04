// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// TestFilesystemRefreshAdmitsLinksListing checks saved links-tier figures for local and remote Filesystems.
func TestFilesystemRefreshAdmitsLinksListing(t *testing.T) {
	root := t.TempDir()
	listing := refreshableDatasetAt(t, localFixture, root)
	// The fixture already contains device, allocation and link facts.
	// Label that collection with the tier used by a Windows producer.
	editManifest(t, listing, func(manifest map[string]any) {
		swathExtension(manifest)["collected"].(map[string]any)["metadata"] = "links"
	})

	for _, machine := range []string{"local", "remote"} {
		t.Run(machine, func(t *testing.T) {
			record := openV1Record(t)
			id := storageIDOf(t, record.addFilesystem(t, root))
			if machine == "remote" {
				db, err := sql.Open("sqlite", record.home.DatabasePath())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				moveToMachine(t, db, id.Payload, "laptop")
			}
			ctx := t.Context()
			if _, err := record.register(ctx, id.String(), apiv1.CreatePathRequest{Path: "dir", Refresh: new(false)}); err != nil {
				t.Fatal(err)
			}
			seedGroupInventory(t, record.backend, id, listing)

			refreshPaths(ctx, t, record, id, from(storage.EntrySourceInventory), "dir")
			got := observationOf(t, record, id, "dir")
			if got == nil || got.Source != storage.ObservationSourceInventory || got.Stats == nil || got.Stats.Count != 2 || got.Stats.Bytes != 2*4096 {
				t.Fatalf("refreshed dir = %+v, want inventory figures for two files using 8192 bytes", got)
			}
		})
	}
}
