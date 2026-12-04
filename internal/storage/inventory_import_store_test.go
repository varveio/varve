// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A folder outside the store that the disk identifies as one of Varve's
// managed listings, as a bind mount of that listing's folder is, is in
// Varve's store: so is any folder below it. Here the disk's answer is
// stood in for, so the test needs no mount rights.
func TestAnAliasOfAManagedListingIsInVarvesStore(t *testing.T) {
	store := filepath.Join(t.TempDir(), "inventories")
	managed := filepath.Join(store, "bk_listing", "inv_listing")
	if err := os.MkdirAll(managed, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "mounted")
	if err := os.Mkdir(alias, 0o700); err != nil {
		t.Fatal(err)
	}
	stat := func(path string) (fs.FileInfo, error) {
		if path == alias {
			return os.Stat(managed)
		}
		return os.Stat(path)
	}

	for _, path := range []string{alias, filepath.Join(alias, "data")} {
		if !aliasOfStore(store, path, stat) {
			t.Errorf("aliasOfStore(%q) = false, want true", path)
		}
	}
	if aliasOfStore(store, filepath.Dir(alias), stat) {
		t.Errorf("aliasOfStore(%q) = true for a folder above the alias", filepath.Dir(alias))
	}
}
