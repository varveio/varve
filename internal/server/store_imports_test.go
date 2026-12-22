// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/varveio/varve"

// TestServerReachesNoSQLite keeps the HTTP layer over the record's
// interfaces (server.Store), not over the local record: no production
// file of internal/server, nor of any package of this module it imports
// directly or through others, imports internal/sqlite or one of the
// SQLite drivers listed below. Files of every build tag are read, unless
// no build includes them (buildable); test files are not, so the
// server's tests may still build their fixtures over internal/sqlite.
// Packages of other modules are not read, so a driver one of them
// imports passes, as does an unlisted driver.
func TestServerReachesNoSQLite(t *testing.T) {
	forbidden := func(path string) bool {
		for _, prefix := range []string{
			modulePath + "/internal/sqlite",
			"modernc.org/sqlite",
			"github.com/mattn/go-sqlite3",
			"github.com/ncruces/go-sqlite3",
		} {
			if path == prefix || strings.HasPrefix(path, prefix+"/") {
				return true
			}
		}
		return false
	}

	root := filepath.Join("..", "..")
	files := token.NewFileSet()
	seen := map[string]bool{}
	// via is, for each package reached, the package that imports it.
	via := map[string]string{}
	queue := []string{modulePath + "/internal/server"}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if seen[pkg] {
			continue
		}
		seen[pkg] = true

		dir := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(pkg, modulePath)))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
				strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
				continue
			}
			file, err := parser.ParseFile(files, filepath.Join(dir, name), nil, parser.ImportsOnly|parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			if built, err := buildable(file); err != nil {
				t.Fatalf("%s: %v", files.Position(file.Package), err)
			} else if !built {
				continue
			}
			for _, spec := range file.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if forbidden(imported) {
					chain := pkg
					for from := via[pkg]; from != ""; from = via[from] {
						chain = from + " -> " + chain
					}
					t.Errorf("%s imports %s (%s)", files.Position(spec.Pos()), imported, chain)
					continue
				}
				if (imported == modulePath || strings.HasPrefix(imported, modulePath+"/")) && !seen[imported] {
					if _, found := via[imported]; !found {
						via[imported] = pkg
					}
					queue = append(queue, imported)
				}
			}
		}
	}

	// The walk must have left internal/server, or it read nothing.
	if !seen[modulePath+"/internal/storage"] {
		t.Fatalf("the walk did not reach internal/storage: %v", seen)
	}
	if !seen[modulePath+"/internal/explore"] {
		t.Fatalf("the walk did not reach internal/explore: %v", seen)
	}
}

// buildable reports whether some build could include file: it has no
// //go:build line, or its constraint holds for some set of tags that does
// not hold ignore. Tags that no one build can hold together, such as two
// operating systems, are not told apart.
func buildable(file *ast.File) (bool, error) {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, comment := range group.List {
			if !constraint.IsGoBuild(comment.Text) {
				continue
			}
			expr, err := constraint.Parse(comment.Text)
			if err != nil {
				return false, err
			}
			return satisfiable(expr), nil
		}
	}
	return true, nil
}

// satisfiable reports whether expr holds for some set of its tags other
// than ignore.
func satisfiable(expr constraint.Expr) bool {
	var tags []string
	expr.Eval(func(tag string) bool {
		if tag != "ignore" {
			tags = append(tags, tag)
		}
		return false
	})
	for set := 0; set < 1<<len(tags); set++ {
		holds := func(tag string) bool {
			for index, name := range tags {
				if name == tag && set&(1<<index) != 0 {
					return true
				}
			}
			return false
		}
		if expr.Eval(holds) {
			return true
		}
	}
	return false
}
