// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

func TestInventoryShowWaitReportsRefusedUse(t *testing.T) {
	ctx := t.Context()
	backend, closeRecord, err := service.OpenBackend(ctx, service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	handler := server.NewHandler(backend)
	client, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	added, err := client.AddStorageWithBodyWithResponse(ctx, "application/json", strings.NewReader(`{"slug":"work","kind":"bucket","protocol":"gcs","settings":{"bucket":"example-work"}}`))
	if err != nil || added.JSON201 == nil {
		t.Fatalf("add storage: %v, %+v", err, added)
	}
	id, err := extid.ParseStorageID(string(added.JSON201.Storage.ID))
	if err != nil {
		t.Fatal(err)
	}

	listing := extid.Payload{0xe3, 1}
	now := time.Now().UTC()
	if _, created, err := recordStore(t, backend).InsertPendingInventory(ctx, storage.PendingInventory{ID: listing, StorageID: id, RequestedAt: now}); err != nil || !created {
		t.Fatalf("pending: created %t, %v", created, err)
	}
	count := int64(1)
	settlement := storage.ListingSettlement{
		ID:         listing,
		StorageID:  id,
		Attempt:    1,
		Status:     storage.InventoryCompleted,
		FinishedAt: now,
		Result: &storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, FileCount: &count, SizeBytes: &count,
			ListingStartedAt: &now, ListingFinishedAt: now, ManifestSHA256: strings.Repeat("d", 64),
		},
		UseRefusal: &storage.InventoryError{
			Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": storage.UseRefusedUnreadable},
		},
	}
	if settled, _, err := recordStore(t, backend).SettleListing(ctx, settlement, "", nil); err != nil || !settled {
		t.Fatalf("settle: settled %t, %v", settled, err)
	}
	inventoryID := extid.NewInventoryID(listing).String()
	shown, err := client.GetInventoryWithResponse(ctx, inventoryID)
	if err != nil || shown.JSON200 == nil || shown.JSON200.UseError == nil || shown.JSON200.UseError.Message == "" {
		t.Fatalf("get inventory with use_error: %v, %+v", err, shown)
	}

	listener := httptest.NewServer(handler)
	t.Cleanup(listener.Close)
	t.Setenv("VARVE_OUTPUT", "")
	withoutWait := runAgainst(t, listener, "inventory", "show", inventoryID)
	if withoutWait.exit != 0 || withoutWait.stderr != "" || !strings.Contains(withoutWait.stdout, "Not in use because:  "+shown.JSON200.UseError.Message+"\n") {
		t.Fatalf("show: %+v", withoutWait)
	}
	want := withoutWait
	want.exit = 1
	runAgainst(t, listener, "inventory", "show", inventoryID, "--wait").check(t, want)
}

// TestInventoryShowResultSize checks that the Size line of inventory show
// is bare beside a truncated Files line, and "—" when the size is null.
func TestInventoryShowResultSize(t *testing.T) {
	size := int64(4096)
	for _, test := range []struct {
		name      string
		sizeBytes *int64
		want      string
	}{
		{"a size", &size, "4.0 KiB"},
		{"a null size", nil, "—"},
	} {
		result := &apiv1.InventoryResult{Coverage: apiv1.CoverageTruncated, FileCount: 310, SizeBytes: test.sizeBytes}
		got := map[string]string{}
		for _, line := range resultFields(result, false) {
			got[line.label] = line.value
		}
		if got["Files"] != "at least 310" || got["Size"] != test.want {
			t.Errorf("%s: Files %q, Size %q; want Files %q, Size %q", test.name, got["Files"], got["Size"], "at least 310", test.want)
		}
	}
}

func TestInventoryShowAccessArtifactAndResumeFacts(t *testing.T) {
	for _, test := range []struct {
		name     string
		members  string
		result   string
		access   string
		artifact string
		tail     string
	}{
		{
			name:     "recorded facts",
			members:  `,"anonymous":true,"stored_bytes":3145728,"resumable":true,"resume_reason":"checkpoint_available"`,
			result:   `"artifact_state":"available",`,
			access:   "Access:     anonymous\n",
			artifact: "Artifact:   available\n",
			tail:     "Resume:     checkpoint_available\nStored:     3.0 MiB\n",
		},
		{
			name:    "null facts",
			members: `,"anonymous":null,"stored_bytes":null,"resume_reason":null,"cancel_requested_at":null`,
			result:  `"artifact_state":null,`,
		},
		{
			name:    "measured zero and credentialed access",
			members: `,"anonymous":false,"stored_bytes":0`,
			tail:    "Stored:     0 B\n",
		},
		{name: "absent facts"},
	} {
		t.Run(test.name, func(t *testing.T) {
			item := strings.TrimSuffix(standInInUse, "}") + test.members + "}"
			item = strings.Replace(item, `"coverage":`, test.result+`"coverage":`, 1)
			server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(item)}, workByID: {ok(standInWork)}})

			runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{
				stdout: "ID:         " + standInInventoryID + "\n" +
					"Storage:    work\n" +
					"Ownership:  managed\n" +
					"Status:     completed\n" +
					"In use:     yes\n" +
					"Location:   /home/dana/.varveio/inventories/fs_d6jc2s8fctc5g3p2m7g0/" + standInInventoryID + "\n" +
					test.access +
					"Attempt:    1\n" +
					"Created:    2026-11-24 02:58 UTC\n" +
					"Ended:      2026-11-24 03:10 UTC\n" +
					"Coverage:   full\n" +
					"Files:      48,210\n" +
					"On disk:    —\n" +
					"Size:       1.2 TiB\n" +
					"Listed:     2026-11-24 02:58 UTC to 2026-11-24 03:10 UTC\n" +
					test.artifact + test.tail,
			})
		})
	}
}

func TestInventoryShowDatesStopRequest(t *testing.T) {
	item := strings.TrimSuffix(standInInUse, "}") + `,"cancel_requested_at":"2026-11-24T03:09:45Z"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(item)}, workByID: {ok(standInWork)}})

	got := runAgainst(t, server, "inventory", "show", standInInventoryID)
	want := "\nEnded:           2026-11-24 03:10 UTC\nStop requested:  2026-11-24 03:09 UTC\n"
	if !strings.Contains(got.stdout, want) {
		t.Errorf("show: missing adjacent lines %q in %q", want, got.stdout)
	}
	if got.exit != 0 || got.stderr != "" {
		t.Errorf("show: exit %d, stderr %q", got.exit, got.stderr)
	}
}

func TestInventoryCancelPrintsStopRequestInContractOrder(t *testing.T) {
	const cancelRoute = "POST /api/v1/inventories/" + standInInventoryID + "/cancel"
	item := `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","ownership":"managed","status":"canceled","in_use":false,"location":"/runs/a","attempt":1,"created_at":"2026-11-24T02:58:07Z","finished_at":"2026-11-24T03:10:04Z","cancel_requested_at":"2026-11-24T03:09:45Z","result":null,"error":null}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{cancelRoute: {ok(changedInventory(item, false))}, workByID: {ok(standInWork)}})

	runAgainst(t, server, "inventory", "cancel", standInInventoryID).check(t, commandRun{
		stdout: standInInventoryID + " is not active; nothing changed\n" +
			standInInventoryID + " canceled\n" +
			"ID:              " + standInInventoryID + "\n" +
			"Storage:         work\n" +
			"Ownership:       managed\n" +
			"Status:          canceled\n" +
			"In use:          no\n" +
			"Location:        /runs/a\n" +
			"Attempt:         1\n" +
			"Created:         2026-11-24 02:58 UTC\n" +
			"Ended:           2026-11-24 03:10 UTC\n" +
			"Stop requested:  2026-11-24 03:09 UTC\n",
	})
}

func TestInventoryImportPreservesTableReceipt(t *testing.T) {
	item := strings.Replace(standInExternal, `"coverage":`, `"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage":`, 1)
	item = strings.TrimSuffix(item, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z","stored_bytes":3145728}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{importInventoryRoute: {{201, started(item)}}, workByID: {ok(standInWork)}})

	runAgainst(t, server, "inventory", "import", "work", "/runs/a", "--no-use").check(t, commandRun{
		stdout: standInInventoryID + " completed (3 files, — on disk)\n" +
			"ID:         " + standInInventoryID + "\n" +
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

// The receipt of a listing of one folder prints its space on disk with the
// note of the folder's own entry, which the listing does not measure.
func TestInventoryImportNotesWhatOnDiskLeavesOut(t *testing.T) {
	item := strings.Replace(standInExternal, `"result": {"coverage": "full", "file_count": 3, "size_bytes": 12}`,
		`"scope_prefix": "lab", "result": {"artifact_state":"available","listing_started_at":"2026-11-19T13:00:00Z","listing_finished_at":"2026-11-19T13:50:00Z","coverage": "full", "file_count": 3, "size_bytes": 12, "allocated_bytes": 24576, "unsized_files": 0, "unmeasured_entries": 1}`, 1)
	item = strings.TrimSuffix(item, "}") + `,"created_at":"2026-11-19T14:00:00Z","finished_at":"2026-11-19T14:00:00Z"}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{importInventoryRoute: {{201, started(item)}}, workByID: {ok(standInWork)}})

	runAgainst(t, server, "inventory", "import", "work", "/runs/a", "--no-use").check(t, commandRun{
		stdout: standInInventoryID + " completed (3 files, 24.0 KiB on disk), of work:lab\n" +
			"ID:         " + standInInventoryID + "\n" +
			"Storage:    work\n" +
			"Prefix:     work:lab\n" +
			"Ownership:  external\n" +
			"Status:     completed\n" +
			"In use:     no\n" +
			"Location:   s3://example-inventories/work/\n" +
			"Created:    2026-11-19 14:00 UTC\n" +
			"Ended:      2026-11-19 14:00 UTC\n" +
			"Coverage:   full\n" +
			"Files:      3\n" +
			"On disk:    24.0 KiB\n" +
			"Size:       12 B\n" +
			"Listed:     2026-11-19 13:00 UTC to 2026-11-19 13:50 UTC\n",
		stderr: "note: 1 entry under work:lab has no recorded space on disk and is not in On disk\n",
	})
}

func TestInventoryShowInterruptedReasonBeforeResume(t *testing.T) {
	item := `{"id":"` + standInInventoryID + `","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","ownership":"managed","status":"interrupted","in_use":false,"location":"/runs/a","attempt":1,"created_at":"2026-11-24T02:58:07Z","finished_at":"2026-11-24T03:10:04Z","interruption_reason":"process_lost","resume_reason":"checkpoint_available","resumable":true}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{inventoryRoute: {ok(item)}, workByID: {ok(standInWork)}})

	runAgainst(t, server, "inventory", "show", standInInventoryID).check(t, commandRun{
		stdout: "ID:                   " + standInInventoryID + "\n" +
			"Storage:              work\n" +
			"Ownership:            managed\n" +
			"Status:               interrupted\n" +
			"In use:               no\n" +
			"Location:             /runs/a\n" +
			"Attempt:              1\n" +
			"Created:              2026-11-24 02:58 UTC\n" +
			"Ended:                2026-11-24 03:10 UTC\n" +
			"Interrupted because:  process_lost\n" +
			"Resume:               checkpoint_available\n",
	})
}

// recordStore is the record's own store, which service.OpenBackend
// composes backend over, for writes the API does not make.
func recordStore(t testing.TB, backend server.Backend) *sqlite.Store {
	t.Helper()
	store, ok := backend.Store.(*sqlite.Store)
	if !ok {
		t.Fatalf("backend reads %T, not the record's own store", backend.Store)
	}
	return store
}
