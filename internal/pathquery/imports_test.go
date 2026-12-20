// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoRepositoryImports fails when pathquery or pathcond, their tests
// included, depends on a repository or what wires one, directly or
// through another package of the module, so that a product with its own
// repository can read queries without linking Varve's. It reads the
// imports of every file, whatever its build tags.
func TestNoRepositoryImports(t *testing.T) {
	const module = "github.com/varveio/varve/"
	forbidden := map[string]bool{
		"internal/storage": true,
		"internal/sqlite":  true,
		"internal/service": true,
		"internal/server":  true,
	}
	root := filepath.Join("..", "..")
	files := token.NewFileSet()

	type step struct {
		dir   string
		tests bool
		via   []string
	}
	seen := map[string]bool{}
	queue := []step{{dir: "internal/pathquery", tests: true}, {dir: "internal/pathcond", tests: true}}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current.dir] {
			continue
		}
		seen[current.dir] = true

		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(current.dir)))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || (!current.tests && strings.HasSuffix(name, "_test.go")) {
				continue
			}
			path := filepath.Join(root, filepath.FromSlash(current.dir), name)
			file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range file.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				dir, inModule := strings.CutPrefix(imported, module)
				if !inModule {
					continue
				}
				via := append(append([]string{}, current.via...), current.dir)
				if forbidden[dir] {
					t.Errorf("%s imports %s, through %s", files.Position(spec.Pos()), imported, strings.Join(via, " -> "))
					continue
				}
				queue = append(queue, step{dir: dir, via: via})
			}
		}
	}
}
