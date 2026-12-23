// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoLegacyReaderImports fails when any Go file in the module imports the
// deleted Java-era reader, varve's deleted SeekParquet scan (swathscan), or
// parquet-go directly: varve reads swath datasets through swath's listing
// (Page, Lookup, Summarize and Walk), opened by the swath reader module.
// Outside tests, only swathstore (a dataset's object source) and local
// (opening a dataset and naming a feature the reader does not read) import
// SeekParquet. It also fails when swathstore again decodes pin snapshots as
// JSON or parses Content-Range: pins and the range guarantee are objfile's.
func TestNoLegacyReaderImports(t *testing.T) {
	forbidden := func(path string) bool {
		return path == "github.com/varveio/varve/internal/swath" ||
			strings.HasPrefix(path, "github.com/varveio/varve/internal/swath/") ||
			path == "github.com/varveio/varve/internal/swathscan" ||
			strings.HasPrefix(path, "github.com/parquet-go/parquet-go")
	}
	seekParquetImporters := map[string]bool{"swathremote": true, "service": true, "listingread": true, "listingrun": true, "swathtest": true}

	walkModuleImports(t, func(path string, imports []string) error {
		if filepath.Base(filepath.Dir(path)) == "swathremote" && !strings.HasSuffix(path, "_test.go") {
			source, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if strings.Contains(string(source), `"encoding/json"`) || strings.Contains(string(source), "Content-Range") {
				t.Errorf("%s re-implements objfile's snapshots or range checks", path)
			}
		}
		for _, imported := range imports {
			if forbidden(imported) {
				t.Errorf("%s imports %s", path, imported)
			}
			seekParquet := strings.HasPrefix(imported, "github.com/varveio/seekparquet/")
			if seekParquet && !strings.HasSuffix(path, "_test.go") && !seekParquetImporters[filepath.Base(filepath.Dir(path))] {
				t.Errorf("%s imports %s; read datasets through swath's listing", path, imported)
			}
		}
		return nil
	})
}

// walkModuleImports calls visit with the import paths of every Go file in
// the module, tests included, outside .git and node_modules.
func walkModuleImports(t *testing.T, visit func(path string, imports []string) error) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}

	files := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == ".git" || entry.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}

		parsed, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		imports, err := importPaths(parsed)
		if err != nil {
			return err
		}
		return visit(path, imports)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// importPaths is the unquoted path of each of parsed's imports.
func importPaths(parsed *ast.File) ([]string, error) {
	imports := make([]string, 0, len(parsed.Imports))
	for _, spec := range parsed.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		imports = append(imports, imported)
	}
	return imports, nil
}
