// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package docs

import (
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// cliRecordImports are the test files under internal/cli that import
// internal/sqlite or internal/service. docs/internals/testing.md asks CLI
// tests to run against a stand-in server rather than opening a record, so
// this list may only shrink: a new file that imports either package fails,
// and a listed file that stops importing both must be deleted from the list.
// Unlike internal/cli/record_reach_test.go, which bounds files that reach a
// record through helpers, this ratchet ensures no file acquires direct
// internal/sqlite or internal/service imports unnoticed.
var cliRecordImports = []string{
	"internal/cli/client_bucket_test.go",
	"internal/cli/client_machine_edit_test.go",
	"internal/cli/client_machine_steps_test.go",
	"internal/cli/client_refresh_inventory_test.go",
	"internal/cli/client_refresh_test.go",
	"internal/cli/disk_spelling_test.go",
	"internal/cli/du_linux_test.go",
	"internal/cli/du_test.go",
	"internal/cli/du_unix_test.go",
	"internal/cli/errortext_test.go",
	"internal/cli/failure_test.go",
	"internal/cli/first_run_step_test.go",
	"internal/cli/fixture_test.go",
	"internal/cli/inventory_create_test.go",
	"internal/cli/inventory_unix_test.go",
	"internal/cli/s3_vendor_test.go",
	"internal/cli/send_listing_test.go",
	"internal/cli/status_test.go",
	"internal/cli/summary_test.go",
}

// TestCLITestsDoNotGrowRecordImports checks the imports of every test file
// under internal/cli and holds those importing internal/sqlite or
// internal/service to cliRecordImports.
func TestCLITestsDoNotGrowRecordImports(t *testing.T) {
	files := token.NewFileSet()
	found := map[string]bool{}
	err := filepath.WalkDir("../internal/cli", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(name, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(files, name, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(filepath.ToSlash(name), "../")
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if imported == "github.com/varveio/varve/internal/sqlite" || imported == "github.com/varveio/varve/internal/service" {
				found[rel] = true
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	allowed := map[string]bool{}
	for _, file := range cliRecordImports {
		allowed[file] = true
	}
	for _, file := range slices.Sorted(maps.Keys(found)) {
		if !allowed[file] {
			t.Errorf("%s imports internal/sqlite or internal/service: test the command line against the stand-in server instead (docs/internals/testing.md)", file)
		}
	}
	for _, file := range cliRecordImports {
		if !found[file] {
			t.Errorf("%s no longer imports internal/sqlite or internal/service: delete its entry in cliRecordImports", file)
		}
	}
}
