// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build !embedui

package ui

import (
	"bytes"
	"io/fs"
	"testing"
)

// Without the embedui tag the binary must still serve a usable document that
// says the UI is missing, and it must carry exactly one nonce placeholder
// and one base path placeholder or serveIndex fails at request time.
func TestPlaceholderStandsInForTheBundle(t *testing.T) {
	assets, err := embeddedAssets()
	if err != nil {
		t.Fatal(err)
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(index, []byte("not built into this binary")) {
		t.Fatalf("placeholder does not explain the missing UI: %q", index)
	}
	if count := bytes.Count(index, []byte(cspNoncePlaceholder)); count != 1 {
		t.Fatalf("placeholder CSP nonce placeholder count = %d, want 1", count)
	}
	if count := bytes.Count(index, []byte(basePathPlaceholder)); count != 1 {
		t.Fatalf("placeholder base path placeholder count = %d, want 1", count)
	}

	entries, err := fs.ReadDir(assets, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == "assets" {
			t.Fatal("placeholder tree carries a built asset directory")
		}
	}
}
