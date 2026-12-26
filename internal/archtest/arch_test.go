// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package archtest enforces repository-wide package import boundaries,
// named-interface assertions, and package map completeness.
package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/varveio/varve"

// TestImportBoundaries enforces the package dependency rules documented in
// docs/internals/packages.md across all non-test Go files under internal/.
func TestImportBoundaries(t *testing.T) {
	root := repoRoot(t)
	internalDir := filepath.Join(root, "internal")

	storageForbidden := []string{
		modulePath + "/internal/sqlite",
		modulePath + "/internal/service",
		modulePath + "/internal/compose",
		modulePath + "/internal/server",
		modulePath + "/internal/explore",
		modulePath + "/internal/listingread",
		modulePath + "/internal/cli",
		modulePath + "/internal/dropoff",
		modulePath + "/internal/listingrun",
	}

	sqliteOnly := []string{
		"github.com/ncruces/go-sqlite3",
		"modernc.org/sqlite",
		"github.com/mattn/go-sqlite3",
		modulePath + "/internal/sqlite/sqlcgen",
		modulePath + "/internal/sqlite/childsqlc",
	}

	const seekparquetPkg = "github.com/varveio/seekparquet/go"
	seekparquetAllowed := []string{
		"internal/listingread",
		"internal/listingrun",
		"internal/swathremote",
		"internal/swathtest",
	}

	fset := token.NewFileSet()
	checked := 0
	walkProductionGoFiles(t, internalDir, func(path string) {
		checked++
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		relDir := filepath.ToSlash(mustRel(t, root, filepath.Dir(path)))

		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", path, err)
			}
			pos := fset.Position(spec.Pos())

			if underDir(relDir, "internal/storage") {
				for _, prefix := range storageForbidden {
					if matchesPkg(imported, prefix) {
						t.Errorf("%s: internal/storage must not import %s", pos, imported)
					}
				}
			}

			if !underDir(relDir, "internal/sqlite") {
				for _, prefix := range sqliteOnly {
					if matchesPkg(imported, prefix) {
						t.Errorf("%s: only internal/sqlite may import %s", pos, imported)
					}
				}
			}

			if matchesPkg(imported, seekparquetPkg) && !underAnyDir(relDir, seekparquetAllowed) {
				t.Errorf("%s: %s may only be imported under %v (found in %s)", pos, imported, seekparquetAllowed, relDir)
			}
		}
	})

	if checked == 0 {
		t.Fatal("walked zero production Go files under internal/")
	}
}

// TestNoAnonymousInterfaceAssertions fails when any non-test Go file under
// internal/ performs an inline anonymous-interface type assertion
// (.(interface{...})). Capabilities must be declared as named interfaces.
func TestNoAnonymousInterfaceAssertions(t *testing.T) {
	root := repoRoot(t)
	internalDir := filepath.Join(root, "internal")

	fset := token.NewFileSet()
	checked := 0
	walkProductionGoFiles(t, internalDir, func(path string) {
		checked++
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.TypeAssertExpr:
				if _, anon := n.Type.(*ast.InterfaceType); anon {
					t.Errorf("%s: anonymous-interface type assertion; declare and assert a named interface instead", fset.Position(n.Pos()))
				}
			case *ast.TypeSwitchStmt:
				if n.Body == nil {
					return true
				}
				for _, stmt := range n.Body.List {
					clause, ok := stmt.(*ast.CaseClause)
					if !ok {
						continue
					}
					for _, expr := range clause.List {
						if _, anon := expr.(*ast.InterfaceType); anon {
							t.Errorf("%s: anonymous-interface type switch case; declare and assert a named interface instead", fset.Position(expr.Pos()))
						}
					}
				}
			}
			return true
		})
	})

	if checked == 0 {
		t.Fatal("walked zero production Go files under internal/")
	}
}

// TestPackageMapCompleteness fails if any top-level internal/<pkg> directory
// containing non-test Go files (or internal/archtest itself) is missing from
// docs/internals/packages.md.
func TestPackageMapCompleteness(t *testing.T) {
	root := repoRoot(t)
	packagesDocPath := filepath.Join(root, "docs", "internals", "packages.md")
	docBytes, err := os.ReadFile(packagesDocPath)
	if err != nil {
		t.Fatalf("read %s: %v", packagesDocPath, err)
	}
	doc := string(docBytes)

	internalDir := filepath.Join(root, "internal")
	entries, err := os.ReadDir(internalDir)
	if err != nil {
		t.Fatalf("read %s: %v", internalDir, err)
	}

	var required []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		pkgDir := filepath.Join(internalDir, name)
		if name == "archtest" || hasProductionGoFile(t, pkgDir) {
			required = append(required, "internal/"+name)
		}
	}
	slices.Sort(required)

	if len(required) == 0 {
		t.Fatal("found no packages under internal/")
	}

	for _, pkg := range required {
		pattern := regexp.MustCompile(`(?m)(?:^|[^a-zA-Z0-9_-])` + regexp.QuoteMeta(pkg) + `(?:[/)\x60\s]|$)`)
		if !pattern.MatchString(doc) {
			t.Errorf("%s is not documented in docs/internals/packages.md", pkg)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod at %s: %v", root, err)
	}
	return root
}

func walkProductionGoFiles(t *testing.T, dir string, visit func(path string)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if name != "." && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
			strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			return nil
		}
		visit(path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
}

func hasProductionGoFile(t *testing.T, dir string) bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") &&
			!strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "_") {
			return true
		}
	}
	return false
}

func mustRel(t *testing.T, base, target string) string {
	t.Helper()
	rel, err := filepath.Rel(base, target)
	if err != nil {
		t.Fatalf("rel(%s, %s): %v", base, target, err)
	}
	return rel
}

func matchesPkg(imported, prefix string) bool {
	return imported == prefix || strings.HasPrefix(imported, prefix+"/")
}

func underDir(relDir, prefix string) bool {
	return relDir == prefix || strings.HasPrefix(relDir, prefix+"/")
}

func underAnyDir(relDir string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if underDir(relDir, prefix) {
			return true
		}
	}
	return false
}
