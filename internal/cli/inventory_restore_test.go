// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const (
	inventoriesRoute     = "GET /api/v1/inventories"
	emptyInventoryPage   = `{"items":[],"next_cursor":null,"total":0}`
	useInventoryRoute    = "PATCH /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0"
	inventoryReceipt     = `"inventory_use":{"location":"s3://example/listing?sig=PRIVATE","manifest_digest":"sha256:9b","published_at":"2026-11-19T14:00:00Z","put_in_use_at":"2026-11-20T14:00:00Z"}`
	importInventoryRoute = "POST /api/v1/storage/work/inventories/import"
)

func TestInventoryUsePrintsReceipt(t *testing.T) {
	storage := strings.TrimSuffix(standInWork, "}") + "," + inventoryReceipt + "}"
	server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(standInNotUsed)}, useInventoryRoute: {ok(storage)}})
	runAgainst(t, server, "inventory", "use", standInInventoryID).check(t, commandRun{
		stdout: "Using " + standInInventoryID + " for work\n" +
			"Inventory location:   s3://example/listing?sig=PRIVATE\n" +
			"Inventory digest:     sha256:9b\n" +
			"Inventory published:  2026-11-19 14:00 UTC\n" +
			"In use since:         2026-11-20 14:00 UTC\n",
	})
}

func TestInventoryShowUsesContractFields(t *testing.T) {
	item := strings.Replace(standInInUse, `"coverage":`, `"artifact_state":"available","coverage":`, 1)
	item = strings.Replace(item, `"fs_d6jc2s8fctc5g3p2m7g0"`, `"bk_d6jc2u0fctc5g3p2m7hg"`, 1)
	item = strings.TrimSuffix(item, "}") + `,"anonymous":true,"stored_bytes":3145728,"scope_prefix":"atlas/runs","resumable":true,"resume_reason":"checkpoint_available","cancel_requested_at":"2026-11-24T03:10:00Z"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		inventoryRoute: {ok(item)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)},
	})

	runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{
		stdout: "ID:              " + standInInventoryID + "\n" +
			"Storage:         archive\n" +
			"Prefix:          archive:atlas/runs\n" +
			"Ownership:       managed\n" +
			"Status:          completed\n" +
			"In use:          yes\n" +
			"Location:        /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/" + standInInventoryID + "\n" +
			"Access:          anonymous\n" +
			"Attempt:         1\n" +
			"Created:         2026-11-24 02:58 UTC\n" +
			"Ended:           2026-11-24 03:10 UTC\n" +
			"Stop requested:  2026-11-24 03:10 UTC\n" +
			"Coverage:        full\n" +
			"Files:           48,210\n" +
			"Size:            1.2 TiB\n" +
			"Listed:          2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
			"Artifact:        available\n" +
			"Resume:          checkpoint_available\n" +
			"Stored:          3.0 MiB\n",
	})

	var want bytes.Buffer
	if err := json.Indent(&want, []byte(item), "", "  "); err != nil {
		t.Fatal(err)
	}
	runAgainst(t, server, "inventory", "show", standInInventoryID, "-o", "json").check(t, commandRun{stdout: want.String() + "\n"})
}

// An import of a whole Bucket whose lengths are not summed yet has a null
// size and a null count of unsized files: inventory show prints the size
// as unknown with no note of files without a length, and TSV prints \N.
func TestInventoryShowOfLengthsNotSummed(t *testing.T) {
	item := strings.Replace(standInInUse, `"fs_d6jc2s8fctc5g3p2m7g0"`, `"bk_d6jc2u0fctc5g3p2m7hg"`, 1)
	item = strings.Replace(item, `"size_bytes": 1318554959872, "allocated_bytes": null, "unsized_files": 0,`, `"size_bytes": null, "allocated_bytes": null, "unsized_files": null,`, 1)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		inventoryRoute: {ok(item)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)},
	})

	shown := runAgainst(t, server, "inventory", "show", standInInventoryID)
	if shown.exit != 0 || shown.stderr != "" || !strings.Contains(shown.stdout, "\nSize:       —\n") {
		t.Errorf("inventory show = %+v, want the size unknown and no note", shown)
	}
	listed := runAgainst(t, server, "inventory", "show", standInInventoryID, "-o", "tsv", "--no-header")
	if !strings.HasSuffix(listed.stdout, "\t\\N\t0\n") {
		t.Errorf("inventory show -o tsv = %q, want unsized_files \\N", listed.stdout)
	}
}

func TestInventoryImportPrintsDetailedReceipt(t *testing.T) {
	item := strings.Replace(standInExternal, `"coverage":`, `"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage":`, 1)
	item = strings.TrimSuffix(item, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{importInventoryRoute: {{201, started(item)}}, workByID: {ok(standInWork)}})
	runAgainst(t, server, "inventory", "import", "work", "/runs/a", "--no-use").check(t, commandRun{
		stdout: "inv_d6jf8q0fctc5g3p2m7k0 completed (3 files, — on disk)\n" +
			"ID:         inv_d6jf8q0fctc5g3p2m7k0\n" +
			"Storage:    work\n" +
			"Ownership:  external\n" +
			"Status:     completed\n" +
			"In use:     no\n" +
			"Location:   s3://example-inventories/work/\n" +
			"Created:    2026-11-19 14:00 UTC\n" +
			"Ended:      2026-11-19 14:00 UTC\n" +
			"Coverage:   full\n" +
			"Files:      3\n" +
			"On disk:    —\n" +
			"Size:       12 B\n" +
			"Listed:     2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n",
	})
}

func TestEmptyInventoryListHints(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{inventoriesRoute: {ok(emptyInventoryPage)}})
	for _, format := range []string{"table", "wide"} {
		runAgainst(t, server, "inventory", "list", "work", "-o", format).check(t, commandRun{
			stderr: "note: no inventories\n  to request one: varve inventory create work\n  to import one: varve inventory import work LOCATION\n",
		})
	}
}
