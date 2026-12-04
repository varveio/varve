// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build embedui

package ui

import (
	"bytes"
	"io/fs"
	"path"
	"testing"
)

func TestEmbeddedBundleIsPresentWithoutSourceMaps(t *testing.T) {
	assets, err := embeddedAssets()
	if err != nil {
		t.Fatal(err)
	}
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	// The placeholder's title is "Varve UI not built", so only the built bundle matches.
	if !bytes.Contains(index, []byte("<title>Varve</title>")) {
		t.Fatalf("embedded index is not the built Varve UI: %q", index)
	}
	if err := fs.WalkDir(assets, ".", func(name string, _ fs.DirEntry, err error) error {
		if err == nil && path.Ext(name) == ".map" {
			t.Fatalf("source map embedded: %s", name)
		}

		return err
	}); err != nil {
		t.Fatal(err)
	}
}
