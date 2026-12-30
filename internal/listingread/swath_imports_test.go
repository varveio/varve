// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// swathSurface is every swath package varve may import: the listing
// library's source.Open with every addressable provider linked through
// source/all, the local provider, the reader and objfile packages varve
// already reads datasets through, the du tally that sums a refresh's walk,
// the adaptive view du draws on a terminal (du/tree), the refresh a folder
// refresh writes a version of an inventory with (refresh), and the
// command line built into varve
// (varve swath, and an inventory's listing child). Varve opens a Bucket by
// address, never through a provider package's own Open. Varve's own
// listing code shrinks against this fixed surface; widening it is a
// decision, not a side effect of an import.
var swathSurface = map[string]bool{
	"github.com/varveio/swath/source":           true,
	"github.com/varveio/swath/source/all":       true,
	"github.com/varveio/swath/source/local":     true,
	"github.com/varveio/swath/refresh":          true,
	"github.com/varveio/swath/reader":           true,
	"github.com/varveio/swath/reader/du":        true,
	"github.com/varveio/swath/reader/du/tree":   true,
	"github.com/varveio/swath/reader/listing":   true,
	"github.com/varveio/swath/reader/view":      true,
	"github.com/varveio/swath/objfile":          true,
	"github.com/varveio/swath/objfile/remote":   true,
	"github.com/varveio/swath/objfile/spsource": true,
	"github.com/varveio/swath/command":          true,
	"github.com/varveio/swath/report":           true,
}

// TestSwathImportSurface fails when any Go file in the module imports a
// swath package outside swathSurface.
func TestSwathImportSurface(t *testing.T) {
	walkModuleImports(t, func(path string, imports []string) error {
		for _, imported := range imports {
			isSwath := imported == "github.com/varveio/swath" || strings.HasPrefix(imported, "github.com/varveio/swath/")
			if strings.HasSuffix(filepath.ToSlash(path), "/internal/swathremote/anonymous.go") {
				switch imported {
				case "github.com/varveio/swath/objfile/s3", "github.com/varveio/swath/objfile/gcs", "github.com/varveio/swath/objfile/azblob":
					continue // Dataset range readers for unsigned clients only.
				}
			}
			if isSwath && !swathSurface[imported] {
				t.Errorf("%s imports %s, outside the pinned swath surface", path, imported)
			}
		}
		return nil
	})
}

// TestNoInventoryFolderNames fails when any Go file in the module names a
// folder swath keeps inside an inventory's folder: swath alone names and
// writes the files there (refresh.Prepare) and resolves a version
// to its manifest (reader.OpenSnapshot).
func TestNoInventoryFolderNames(t *testing.T) {
	names := []string{"manifests" + "/", "patches" + "/"}
	walkModuleImports(t, func(path string, _ []string) error {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, name := range names {
			if strings.Contains(string(content), name) {
				t.Errorf("%s names %q, a folder of swath's in an inventory's folder", path, name)
			}
		}
		return nil
	})
}
