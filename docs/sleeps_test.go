// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package docs

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testSleeps is how many calls of time.Sleep the tests of each package
// directory make, leaving out those written inside the function a
// synctest.Test runs, whose clock is fake. A sleep in a helper that such a
// function calls is counted.
// docs/internals/testing.md asks for barriers and injected clocks, not
// sleeps, to order events, so this list may only shrink: a directory with
// more calls than its entry, or with calls and no entry, fails. When a
// directory needs fewer, lower or delete its entry.
var testSleeps = map[string]int{
	"cmd/varve":            3,
	"internal/cli":         2,
	"internal/listingread": 1,
	"internal/server":      5,
	"internal/service":     14,
	"internal/swathlist":   6,
	"internal/usage":       1,
}

// TestTestSleepsDoNotGrow counts the calls of time.Sleep in the test
// files of this module (acceptance is a module of its own), leaving out
// those inside the function a synctest.Test runs, and holds each package
// directory to its entry in testSleeps.
func TestTestSleepsDoNotGrow(t *testing.T) {
	files := token.NewFileSet()
	found := map[string]int{}
	for _, root := range []string{"../.github", "../cmd", "../docs", "../internal"} {
		err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(name, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(files, name, nil, 0)
			if err != nil {
				return err
			}
			dir := path.Dir(strings.TrimPrefix(filepath.ToSlash(name), "../"))
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch {
				case isCall(call, "synctest", "Test"):
					return false
				case isCall(call, "time", "Sleep"):
					found[dir]++
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, dir := range slices.Sorted(maps.Keys(found)) {
		if found[dir] > testSleeps[dir] {
			t.Errorf("%s: calls of time.Sleep: %d, more than the %d testSleeps allows: order events with a channel or a barrier, and time with an injected clock or synctest", dir, found[dir], testSleeps[dir])
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(testSleeps)) {
		if found[dir] < testSleeps[dir] {
			t.Errorf("%s: calls of time.Sleep: %d, fewer than its entry in testSleeps: lower the entry to %d", dir, found[dir], found[dir])
		}
	}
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
