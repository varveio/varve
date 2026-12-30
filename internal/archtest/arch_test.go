// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package archtest enforces repository-wide package import boundaries,
// named-interface assertions, and package map completeness.
package archtest

import (
	"fmt"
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

var (
	// storageAllowed lists every same-module package that internal/storage
	// (excluding its own subpackages) may import. Using an allowlist rather
	// than a denylist prevents new transport, adapter, or UI packages from
	// leaking into the core domain layer.
	storageAllowed = []string{
		modulePath + "/internal/apierr",
		modulePath + "/internal/extid",
		modulePath + "/internal/fileuri",
		modulePath + "/internal/mounts",
		modulePath + "/internal/objprice",
		modulePath + "/internal/observation",
		modulePath + "/internal/pathcond",
		modulePath + "/internal/quantity",
		modulePath + "/internal/storage",
		modulePath + "/internal/storagepath",
		modulePath + "/internal/usage",
	}

	// sqliteDriversAndGen lists SQLite driver modules and generated SQLite
	// query packages that may only be imported inside internal/sqlite.
	sqliteDriversAndGen = []string{
		"github.com/ncruces/go-sqlite3",
		"modernc.org/sqlite",
		"github.com/mattn/go-sqlite3",
		"zombiezen.com/go/sqlite",
		"crawshaw.io/sqlite",
		"github.com/mutecomm/go-sqlcipher",
		modulePath + "/internal/sqlite/sqlcgen",
		modulePath + "/internal/sqlite/childsqlc",
	}

	// sqlitePkgAllowed lists directories whose production Go files may import
	// internal/sqlite.
	sqlitePkgAllowed = []string{
		"internal/sqlite",
		"internal/service",
		"internal/swathtest",
		"cmd/varve",
	}

	// servicePkgAllowed lists directories whose production Go files may import
	// internal/service.
	servicePkgAllowed = []string{
		"internal/service",
		"cmd/varve",
	}

	seekparquetAllowed = []string{
		"internal/listingread",
		"internal/listingrun",
		"internal/swathremote",
		"internal/swathtest",
	}
)

const (
	sqlitePkg      = modulePath + "/internal/sqlite"
	servicePkg     = modulePath + "/internal/service"
	seekparquetPkg = "github.com/varveio/seekparquet/go"
)

func checkImportRule(relDir, imported string) string {
	if underDir(relDir, "internal/storage") && strings.HasPrefix(imported, modulePath+"/") {
		allowed := false
		for _, prefix := range storageAllowed {
			if matchesPkg(imported, prefix) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Sprintf("internal/storage must not import %s (not in storageAllowed)", imported)
		}
	}

	if !underDir(relDir, "internal/sqlite") {
		for _, prefix := range sqliteDriversAndGen {
			if matchesPkg(imported, prefix) {
				return fmt.Sprintf("only internal/sqlite may import %s", imported)
			}
		}
	}

	if matchesPkg(imported, sqlitePkg) && !underAnyDir(relDir, sqlitePkgAllowed) {
		return fmt.Sprintf("internal/sqlite may only be imported under %v (found in %s)", sqlitePkgAllowed, relDir)
	}

	if matchesPkg(imported, servicePkg) && !underAnyDir(relDir, servicePkgAllowed) {
		return fmt.Sprintf("internal/service may only be imported under %v (found in %s)", servicePkgAllowed, relDir)
	}

	if matchesPkg(imported, seekparquetPkg) && !underAnyDir(relDir, seekparquetAllowed) {
		return fmt.Sprintf("%s may only be imported under %v (found in %s)", imported, seekparquetAllowed, relDir)
	}

	return ""
}

// TestImportBoundaries enforces the package dependency rules documented in
// docs/internals/packages.md across all non-test Go files under internal/ and
// cmd/ (across all build tags).
func TestImportBoundaries(t *testing.T) {
	root := repoRoot(t)

	fset := token.NewFileSet()
	checked := 0
	for _, top := range []string{"internal", "cmd"} {
		dir := filepath.Join(root, top)
		walkProductionGoFiles(t, dir, func(path string) {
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
				if violation := checkImportRule(relDir, imported); violation != "" {
					t.Errorf("%s: %s", fset.Position(spec.Pos()), violation)
				}
			}
		})
	}

	if checked == 0 {
		t.Fatal("walked zero production Go files under internal/ and cmd/")
	}

	t.Run("rejects forbidden edges", func(t *testing.T) {
		for _, tc := range []struct {
			relDir   string
			imported string
			wantBad  bool
		}{
			{"internal/storage", modulePath + "/internal/apiv1", true},
			{"internal/storage", modulePath + "/internal/pathquery", true},
			{"internal/storage", modulePath + "/internal/swathremote", true},
			{"internal/storage", modulePath + "/internal/pathcond", false},
			{"internal/cli", modulePath + "/internal/sqlite", true},
			{"internal/cli", modulePath + "/internal/service", true},
			{"internal/explore", modulePath + "/internal/sqlite", true},
			{"internal/ui", modulePath + "/internal/service", true},
			{"cmd/varve", modulePath + "/internal/service", false},
			{"cmd/varve", modulePath + "/internal/sqlite", false},
			{"internal/service", "github.com/ncruces/go-sqlite3", true},
			{"internal/cli", "zombiezen.com/go/sqlite", true},
			{"internal/service", seekparquetPkg + "/reader", true},
			{"internal/listingread", seekparquetPkg + "/reader", false},
		} {
			got := checkImportRule(tc.relDir, tc.imported)
			if tc.wantBad && got == "" {
				t.Errorf("checkImportRule(%q, %q) = allowed, want violation", tc.relDir, tc.imported)
			}
			if !tc.wantBad && got != "" {
				t.Errorf("checkImportRule(%q, %q) = %q, want allowed", tc.relDir, tc.imported, got)
			}
		}
	})
}

// TestNoAnonymousInterfaceAssertions fails when any non-test Go file under
// internal/ or cmd/ performs an inline anonymous-interface type assertion
// (.(interface{...})) or type-switch case. Capabilities must be declared as
// named interfaces.
func TestNoAnonymousInterfaceAssertions(t *testing.T) {
	root := repoRoot(t)

	fset := token.NewFileSet()
	checked := 0
	for _, top := range []string{"internal", "cmd"} {
		walkProductionGoFiles(t, filepath.Join(root, top), func(path string) {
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
	}

	if checked == 0 {
		t.Fatal("walked zero production Go files under internal/ and cmd/")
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
