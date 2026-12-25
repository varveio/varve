// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// recordReaching are the test files of this package that reach a record:
// they import internal/sqlite or internal/service, or build a record with
// a fixture (newTestRecord, openRecord, recordSession, newMachineRecord). The command
// line's tests run against a stand-in server and check the request sent
// and the text printed (docs/internals/testing.md); a record belongs only
// in a test of the local client path, or of a rule its owner layer does
// not test yet. The list may only shrink: a file that stops reaching the
// record leaves it, and a new one needs a reason the stand-in cannot give.
var recordReaching = []string{
	"client_bucket_test.go",              // client reads: a Bucket the client measures is begun and completed on a record
	"client_machine_add_test.go",         // client machine: a folder added, registered and measured by the client is what the record then holds
	"client_machine_edit_test.go",        // client machine: the machine VARVE_MACHINE names is created and found again on a record
	"client_machine_far_test.go",         // client machine: the step is made from the record's refusal to read a third machine's disk, which a stand-in would invent
	"client_machine_place_test.go",       // client machine: a path of this computer is placed and registered by the record's Filesystems of the machine named
	"client_machine_read_test.go",        // client machine: the client's reads of the named machine's disks are written into the record
	"client_machine_requests_test.go",    // client machine: half its runs call the record in this process; the rest are one session whose later requests carry IDs earlier ones made
	"client_machine_spell_linux_test.go", // client machine: the path registered is the one the disk checked spells
	"client_machine_steps_test.go",       // client machine: each step printed is followed, and the record holds only what it says
	"client_refresh_inventory_test.go",   // client reads: client path refreshes publish observations only and note when the inventory in use was not updated
	"client_refresh_test.go",             // client reads: a refresh begun on a record, measured by the client and completed
	"disk_spelling_test.go",              // local client: the disk's spelling is read only with no server
	"du_linux_test.go",                   // belongs in internal/service: largest times after a prefix refresh, anonymous and live Bucket classes
	"du_test.go",                         // belongs in internal/service: TestDuAnswersFromTheRecord
	"du_unix_test.go",                    // belongs in internal/service: a live read of an unreadable folder
	"errortext_test.go",                  // every hint of a usage read runs against the record that printed it
	"failure_test.go",                    // local client: a record that cannot be opened
	"find_test.go",                       // belongs in internal/pathquery and internal/sqlite: size bounds on a truncated folder
	"first_run_step_test.go",             // local client: the step to add a disk exists only with no server
	"fixture_test.go",                    // the fixture builder: testRecord, openRecord, recordSession
	"inventory_create_test.go",           // belongs in internal/service: a names-tier listing is refused as unreadable
	"inventory_unix_test.go",             // belongs in internal/service: resume and cancel of a listing
	"register_test.go",                   // belongs in internal/server or internal/sqlite: a non-ASCII description kept
	"s3_vendor_test.go",                  // belongs in internal/swathlist: complete listings at S3-compatible vendors
	"send_listing_test.go",               // client reads: a listing sent by drop-off is committed to a record, and a commit made again finds it there
	"status_test.go",                     // belongs in internal/server: which examples status selects
	"storage_add_test.go",                // belongs in internal/storage: no location lookup for an Azure container
	"summary_test.go",                    // belongs in internal/server: a summary's round trip through HTTP
}

// TestRecordReachingFilesDoNotGrow holds the test files that reach a
// record to recordReaching. It reads every test file, whatever its build
// constraints.
func TestRecordReachingFilesDoNotGrow(t *testing.T) {
	names, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	builders := map[string]bool{"newTestRecord": true, "openRecord": true, "recordSession": true, "newMachineRecord": true}
	files := token.NewFileSet()
	found := map[string]bool{}
	for _, name := range names {
		file, err := parser.ParseFile(files, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if path == "github.com/varveio/varve/internal/sqlite" || path == "github.com/varveio/varve/internal/service" {
				found[name] = true
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			if call, ok := node.(*ast.CallExpr); ok {
				if ident, ok := call.Fun.(*ast.Ident); ok && builders[ident.Name] {
					found[name] = true
				}
			}
			return true
		})
	}

	listed := map[string]bool{}
	for _, name := range recordReaching {
		listed[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if !listed[name] {
			t.Errorf("%s reaches a record: test the command line against the stand-in server (serveRoutes), or say in recordReaching why it needs the record", name)
		}
	}
	for _, name := range recordReaching {
		if !found[name] {
			t.Errorf("%s no longer reaches a record: delete its entry in recordReaching", name)
		}
	}
}
