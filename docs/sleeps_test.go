// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package docs

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testSleeps is how many calls of time.Sleep each test file or test support
// file (internal/test* and internal/swathtest) makes, leaving out those
// written inside the function a synctest.Test runs, whose clock is fake. A
// sleep in a helper that such a function calls is counted.
// docs/internals/testing.md asks for barriers and injected clocks, not
// sleeps, to order events, so this list may only shrink: a file with more
// calls than its entry, or with calls and no entry, fails. When a file needs
// fewer, lower or delete its entry.
var testSleeps = map[string]int{
	"cmd/varve/listen_test.go":                        1,
	"internal/cli/inventory_tip_linux_test.go":        1,
	"internal/cli/live_read_linux_test.go":            1,
	"internal/listingread/inventory_browser_test.go":  1,
	"internal/server/fixtures_external_test.go":       1,
	"internal/server/fixtures_test.go":                1,
	"internal/server/refresh_machine_test.go":         2,
	"internal/server/summary_test.go":                 1,
	"internal/service/backend_inventories_test.go":    1,
	"internal/service/inventory_attempt_test.go":      1,
	"internal/service/inventory_lister_linux_test.go": 1,
	"internal/service/inventory_lister_test.go":       5,
	"internal/service/inventory_retention_test.go":    1,
	"internal/service/read_only_server_test.go":       1,
	"internal/service/refresh_path_test.go":           2,
	"internal/service/runtime_unix_test.go":           1,
	"internal/service/usage_memory_linux_test.go":     1,
	"internal/swathlist/child_linux_test.go":          1,
	"internal/swathlist/child_unix_test.go":           5,
	"internal/swathlist/child_windows_test.go":        1,
	"internal/swathtest/lister.go":                    1,
	"internal/swathtest/partial_folder_unix.go":       1,
	"internal/swathtest/record.go":                    1,
	"internal/usage/figures_ordered_test.go":          1,
}

// TestTestSleepsDoNotGrow counts the calls of time.Sleep in the test files
// and test support packages (internal/test* and internal/swathtest) of this
// module (acceptance is a module of its own), leaving out those inside the
// function a synctest.Test runs, and holds each file to its entry in
// testSleeps.
func TestTestSleepsDoNotGrow(t *testing.T) {
	files := token.NewFileSet()
	found := map[string]int{}
	for _, root := range []string{"../.github", "../cmd", "../docs", "../internal"} {
		err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			rel := strings.TrimPrefix(filepath.ToSlash(name), "../")
			if !shouldCountSleeps(rel) {
				return nil
			}
			file, err := parser.ParseFile(files, name, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch {
				case isCall(call, "synctest", "Test"):
					return false
				case isCall(call, "time", "Sleep"):
					found[rel]++
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, file := range slices.Sorted(maps.Keys(found)) {
		if found[file] > testSleeps[file] {
			t.Errorf("%s: calls of time.Sleep: %d, more than the %d testSleeps allows: order events with a channel or a barrier, and time with an injected clock or synctest", file, found[file], testSleeps[file])
		}
	}
	for _, file := range slices.Sorted(maps.Keys(testSleeps)) {
		if testSleeps[file] <= 0 || found[file] < testSleeps[file] {
			t.Errorf("%s: calls of time.Sleep: %d, fewer than its entry in testSleeps: lower or delete the entry", file, found[file])
		}
	}
}

// shouldCountSleeps reports whether rel, a module-relative slash path, is a
// test file or a Go file in a test support package (internal/test* or
// internal/swathtest).
func shouldCountSleeps(rel string) bool {
	if strings.HasSuffix(rel, "_test.go") {
		return true
	}
	if !strings.HasSuffix(rel, ".go") {
		return false
	}
	rest, ok := strings.CutPrefix(rel, "internal/")
	if !ok {
		return false
	}
	pkg, _, ok := strings.Cut(rest, "/")
	return ok && (pkg == "swathtest" || strings.HasPrefix(pkg, "test"))
}

// isCall reports whether call calls pkg.name.
func isCall(call *ast.CallExpr, pkg, name string) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && ident.Name == pkg
}
