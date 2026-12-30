// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// standInDisk is a machine's Filesystem and standInRemote an HDFS one, which
// has no machine.
const (
	standInDisk   = "fs_d6jc2s8fctc5g3p2m7g0"
	standInRemote = "fs_d6jc2s8fctc5g3p2m7gg"
)

// remoteStorage is getStorage's answer of standInRemote.
const remoteStorage = `{"id": "` + standInRemote + `", "slug": "hd", "kind": "filesystem", "protocol": "hdfs", "uri": "hdfs://hd", "filesystem": null}`

// figureItem is a registered file of the storage with ID id whose length is
// 1 B and whose space on disk is 4 KiB, or none for any but standInDisk's.
func figureItem(id string) string {
	allocated := "null"
	if id == standInDisk {
		allocated = "4096"
	}

	return `{"storage_id": "` + id + `", "path": "a", "registered_at": "2026-11-20T10:00:00Z", "tags": {}, ` +
		`"observation": {"kind": "file", "coverage": "full", "source": "live", "observed_at": "2026-11-20T10:00:00Z", ` +
		`"entry": {"size_bytes": 1, "allocated_bytes": ` + allocated + `, "last_modified_at": null}}}`
}

// TestFindFigureColumns checks the size columns of a list of registered
// paths: a Filesystem's list heads its space on disk ON DISK and, in wide,
// its length SIZE; a Bucket's heads its length SIZE and its space on disk
// ON DISK, and so does an HDFS Filesystem's, which records no space on disk;
// a list of both figures heads SIZE, each row's own figure under it, and
// prints the note, but in wide has every row's length under SIZE, its
// space on disk under ON DISK, — for a Bucket's, and no note. tsv keeps
// size_bytes and allocated_bytes.
func TestFindFigureColumns(t *testing.T) {
	const disk, bucket, remote = standInDisk, "bk_d6jc2u0fctc5g3p2m7hg", standInRemote
	const note = "note: Filesystem rows show space on disk. Bucket rows show size.\n"
	const remoteNote = "note: Rows of a machine's Filesystem show space on disk. The other rows show size.\n"
	for _, tc := range []struct {
		name   string
		ids    []string
		format string
		header string
		cells  []string
		note   string
	}{
		{"a Filesystem", []string{disk}, "table", "PATH KIND FILES ON DISK REFRESHED", []string{"file 1 4.0 KiB"}, ""},
		{"a Filesystem wide", []string{disk}, "wide", "FILES ON DISK REFRESHED SIZE MODIFIED", []string{"file 1 4.0 KiB", " ago 1 B —"}, ""},
		{"a Bucket wide", []string{bucket}, "wide", "FILES SIZE REFRESHED ON DISK MODIFIED", []string{"file 1 1 B", " ago — —"}, ""},
		{"HDFS", []string{remote}, "table", "PATH KIND FILES SIZE REFRESHED", []string{"hd:a file 1 1 B"}, ""},
		{"HDFS wide", []string{remote}, "wide", "FILES SIZE REFRESHED ON DISK MODIFIED", []string{"file 1 1 B", " ago — —"}, ""},
		{"HDFS and a Bucket", []string{remote, bucket}, "table", "PATH KIND FILES SIZE REFRESHED", []string{"hd:a file 1 1 B", bucket + ":a file 1 1 B"}, ""},
		{"HDFS and a machine's Filesystem", []string{disk, remote}, "table", "PATH KIND FILES SIZE REFRESHED", []string{"file 1 4.0 KiB", "hd:a file 1 1 B"}, remoteNote},
		{"HDFS and a machine's Filesystem wide", []string{disk, remote}, "wide", "FILES SIZE REFRESHED ON DISK MODIFIED", []string{disk + ":a file 1 1 B ", " ago 4.0 KiB — full", "hd:a file 1 1 B ", " ago — — full"}, ""},
		{"both", []string{disk, bucket}, "table", "PATH KIND FILES SIZE REFRESHED", []string{"file 1 4.0 KiB", "file 1 1 B"}, note},
		{"both wide", []string{disk, bucket}, "wide", "FILES SIZE REFRESHED ON DISK MODIFIED", []string{disk + ":a file 1 1 B ", " ago 4.0 KiB — full", bucket + ":a file 1 1 B ", " ago — — full"}, ""},
		{"both tsv", []string{disk, bucket}, "tsv", "storage_id path kind file_count size_bytes observed_at allocated_bytes", []string{"file 1 1 2026-11-20T10:00:00.000000000Z 4096", "file 1 1 2026-11-20T10:00:00.000000000Z \\N"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]string, len(tc.ids))
			for i, id := range tc.ids {
				items[i] = figureItem(id)
			}
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"POST /api/v1/paths/query":      {ok(`{"items": [` + strings.Join(items, ", ") + `], "total": 2, "next_cursor": null, "groups": {}}`)},
				"GET /api/v1/storage/" + remote: {ok(remoteStorage)},
			})

			got := runAgainst(t, server, "find", "-o", tc.format)
			out := strings.Join(strings.Fields(got.stdout), " ")
			if got.exit != exitDone || !strings.Contains(out, tc.header) || got.stderr != tc.note {
				t.Fatalf("exit %d, stdout %q, stderr %q; want the header %q and stderr %q", got.exit, got.stdout, got.stderr, tc.header, tc.note)
			}
			for _, cells := range tc.cells {
				if !strings.Contains(out, cells) {
					t.Errorf("stdout %q, want the cells %q", got.stdout, cells)
				}
			}
		})
	}
}

// TestRegisteredPathFiguresWithUnreadEntries checks the count and disk
// cells of a registered folder whose only shortfall is counted unread entries.
func TestRegisteredPathFiguresWithUnreadEntries(t *testing.T) {
	disk := apiv1.Storage{ID: standInDisk, Kind: apiv1.StorageKindFilesystem, Filesystem: &apiv1.FilesystemSettings{}}
	s := session{app: &app{host: thisHost()}, target: &resolved{storage: disk}}
	row := pathRow{
		storageID: standInDisk,
		observation: &apiv1.Observation{
			Kind:              apiv1.ObservedKindDirectory,
			Coverage:          apiv1.CoverageTruncated,
			UnreadEntriesOnly: new(int64(36)),
			Subtree:           &apiv1.SubtreeFacts{AllocatedBytes: new(int64(12288))},
		},
	}
	want := map[string]string{"FILES": "0", "ON DISK": "12.0 KiB"}
	for _, col := range s.registeredPathColumns(t.Context(), listFigures{disk: true}) {
		if expected, ok := want[col.header]; ok {
			if got := col.text(row); got != expected {
				t.Errorf("%s = %q, want %q", col.header, got, expected)
			}
			delete(want, col.header)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing columns: %v", want)
	}
}

// TestObservationFiguresOnDisk checks the lines and the receipt words of a
// Filesystem's observation: On disk: first, then Size:, and "on disk" in
// the brackets, with "—" for a space on disk that is not known; a Bucket's
// have Size: alone.
func TestObservationFiguresOnDisk(t *testing.T) {
	size, allocated := int64(1), int64(4096)
	for _, tc := range []struct {
		name      string
		disk      bool
		coverage  apiv1.Coverage
		allocated *int64
		lines     string
		summary   string
	}{
		{"a Filesystem", true, apiv1.CoverageFull, &allocated, "On disk: 4.0 KiB|Size: 1 B", "4.0 KiB on disk"},
		{"a lower bound", true, apiv1.CoverageTruncated, &allocated, "On disk: at least 4.0 KiB|Size: at least 1 B", "at least 4.0 KiB on disk"},
		{"no space on disk", true, apiv1.CoverageTruncated, nil, "On disk: —|Size: at least 1 B", "— on disk"},
		{"a Bucket", false, apiv1.CoverageFull, nil, "Size: 1 B", "1 B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observation := &apiv1.Observation{
				Kind:     apiv1.ObservedKindFile,
				Coverage: tc.coverage,
				Entry:    &apiv1.EntryFacts{SizeBytes: &size, AllocatedBytes: tc.allocated},
			}
			var lines []string
			for _, line := range observationFields(observation, tc.disk) {
				if line.label == "On disk" || line.label == "Size" {
					lines = append(lines, line.label+": "+line.value)
				}
			}
			if got := strings.Join(lines, "|"); got != tc.lines {
				t.Errorf("lines %q, want %q", got, tc.lines)
			}
			if got := observationSummary(observation, tc.disk); got != tc.summary {
				t.Errorf("summary %q, want %q", got, tc.summary)
			}
		})
	}

	folder := &apiv1.Observation{
		Kind:     apiv1.ObservedKindDirectory,
		Coverage: apiv1.CoverageTruncated,
		Subtree:  &apiv1.SubtreeFacts{FileCount: 3, SizeBytes: &size, AllocatedBytes: &allocated},
	}
	if got := observationSummary(folder, true); got != "at least 3 files, 4.0 KiB on disk" {
		t.Errorf("a folder's summary %q", got)
	}
}

// TestInventoryFiguresOnDisk checks an inventory's line and result lines:
// a Filesystem's listing gives its space on disk, "— on disk" when the
// result has none, and On disk: before Size:; a Bucket's gives its size.
func TestInventoryFiguresOnDisk(t *testing.T) {
	size, allocated := int64(5), int64(8192)
	for _, tc := range []struct {
		name      string
		storage   string
		disk      bool
		allocated *int64
		line      string
		lines     string
	}{
		{"a Filesystem", "fs_d6jc2s8fctc5g3p2m7g0", true, &allocated, "inv_d6jf8q0fctc5g3p2m7k0 completed (2 files, 8.0 KiB on disk)", "On disk: 8.0 KiB|Size: 5 B"},
		{"no space on disk", "fs_d6jc2s8fctc5g3p2m7g0", true, nil, "inv_d6jf8q0fctc5g3p2m7k0 completed (2 files, — on disk)", "On disk: —|Size: 5 B"},
		{"a Bucket", "bk_d6jc2u0fctc5g3p2m7hg", false, nil, "inv_d6jf8q0fctc5g3p2m7k0 completed (2 files, 5 B)", "Size: 5 B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inventory := apiv1.Inventory{
				ID:        "inv_d6jf8q0fctc5g3p2m7k0",
				StorageID: tc.storage,
				Status:    apiv1.InventoryStatusCompleted,
				Result:    &apiv1.InventoryResult{Coverage: apiv1.CoverageFull, FileCount: 2, SizeBytes: &size, AllocatedBytes: tc.allocated},
			}
			if got := inventoryLine(inventory, tc.disk); got != tc.line {
				t.Errorf("line %q, want %q", got, tc.line)
			}
			var lines []string
			for _, line := range resultFields(inventory.Result, tc.disk) {
				if line.label == "On disk" || line.label == "Size" {
					lines = append(lines, line.label+": "+line.value)
				}
			}
			if got := strings.Join(lines, "|"); got != tc.lines {
				t.Errorf("lines %q, want %q", got, tc.lines)
			}
		})
	}
}

// TestFrameFigure checks the figure of a frame of the waiting line: a
// Bucket's size once it is more than nothing, a Filesystem's space on disk,
// "0 B on disk" when that is known to be nothing and "— on disk" while it
// is not known, before the first progress as after it.
func TestFrameFigure(t *testing.T) {
	allocated, none := int64(8192), int64(0)
	for _, tc := range []struct {
		disk      bool
		progress  bool
		size      int64
		allocated *int64
		want      string
	}{
		{false, true, 2048, nil, "2.00 KiB"},
		{false, true, 0, nil, ""},
		{false, false, 0, nil, ""},
		{true, true, 2048, &allocated, "8.00 KiB on disk"},
		{true, true, 2048, nil, "— on disk"},
		{true, true, 0, &none, "0 B on disk"},
		{true, false, 0, nil, "— on disk"},
	} {
		var progress *apiv1.InventoryProgress
		if tc.progress {
			progress = &apiv1.InventoryProgress{EntryCount: 3, SizeBytes: tc.size, AllocatedBytes: tc.allocated}
		}
		if got := frameFigure(tc.disk, progress); got != tc.want {
			t.Errorf("on disk %t, progress %t, %d B: %q, want %q", tc.disk, tc.progress, tc.size, got, tc.want)
		}
	}
}

// TestInventoryListFigureColumns checks the size columns of inventory list
// with a Filesystem's listing of 5 B taking 8 KiB on disk and a Bucket's of
// 5 B: a table heads SIZE, each row's own figure under it, and prints the
// note; wide heads SIZE, every row's size under it, and then ON DISK, — for
// the Bucket's row, with no note; tsv keeps result.size_bytes alone.
func TestInventoryListFigureColumns(t *testing.T) {
	inventory := func(id, storage, allocated string) string {
		return `{"id": "` + id + `", "storage_id": "` + storage + `", "origin": "server", "files_kept": "in_record", "refreshable": true, "status": "completed", "in_use": true, ` +
			`"location": "/l", "created_at": "2026-11-24T02:58:07.000000000Z", "finished_at": "2026-11-24T03:10:04.000000000Z", ` +
			`"result": {"coverage": "full", "file_count": 2, "size_bytes": 5, "allocated_bytes": ` + allocated + `}, "error": null, "use_error": null}`
	}
	page := `{"items": [` + inventory("inv_d6jf8q0fctc5g3p2m7k0", "fs_d6jc2s8fctc5g3p2m7g0", "8192") + `, ` +
		inventory("inv_d6jf8q0fctc5g3p2m7kg", "bk_d6jc2u0fctc5g3p2m7hg", "null") + `], "next_cursor": null, "total": 2}`
	const note = "note: Filesystem rows show space on disk. Bucket rows show size.\n"
	for _, tc := range []struct {
		format string
		header string
		cells  []string
		note   string
	}{
		{"table", "FILES SIZE ENDED", []string{"yes 2 8.0 KiB", "yes 2 5 B"}, note},
		{"wide", "FILES SIZE ON DISK ENDED", []string{"yes 2 5 B 8.0 KiB", "yes 2 5 B —"}, ""},
		{"tsv", "result.file_count result.size_bytes finished_at", []string{"true 2 5 2026", "true 2 5 2026"}, ""},
	} {
		t.Run(tc.format, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{"GET /api/v1/inventories": {ok(page)}})

			got := runAgainst(t, server, "inventory", "list", "-o", tc.format)
			out := strings.Join(strings.Fields(got.stdout), " ")
			if got.exit != exitDone || !strings.Contains(out, tc.header) || got.stderr != tc.note {
				t.Fatalf("exit %d, stdout %q, stderr %q; want the header %q and stderr %q", got.exit, got.stdout, got.stderr, tc.header, tc.note)
			}
			for _, cells := range tc.cells {
				if !strings.Contains(out, cells) {
					t.Errorf("stdout %q, want the cells %q", got.stdout, cells)
				}
			}
		})
	}
}

// TestFieldAfterAngleBracketKept checks a Filesystem description with a path after <.
func TestFieldAfterAngleBracketKept(t *testing.T) {
	disk := testtemp.NewDisk(t)
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	work := `{"id": "` + id + `", "slug": "work", "kind": "filesystem", "filesystem": {"path": ` + strconv.Quote(disk.Path) + `, "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	description := "cutoff<" + filepath.Join(disk.Path, "a")
	row := `{"storage_id": "` + id + `", "path": "a", "description": ` + strconv.Quote(description) + `, "registered_at": "2026-11-24T03:10:00.000000000Z", "observation": null}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":       {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage":      {ok(`{"items": [` + work + `], "total": 1, "next_cursor": null}`)},
		"POST /api/v1/paths/query": {ok(`{"items": [` + row + `], "total": 1, "next_cursor": null, "groups": {}}`)},
	})

	got := runAgainst(t, server, "find", disk.Address.String()+"/a", "-o", "wide")
	if got.exit != 0 || !strings.Contains(got.stdout, description) {
		t.Errorf("find = %+v, want exit 0, the description %q", got, description)
	}
}
