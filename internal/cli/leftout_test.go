// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestGroupRowsLeftOutNote prints one note for the rows of find --group-by
// whose sizes leave something out (api/v1/spec/cli/output-coverage.md#report-what-a-printed-size-leaves-out, Text for
// people): with table the rows of SIZE alone, and with wide those of
// ALLOCATED too, where a path in a Bucket that adds no space on disk makes
// it "entries or paths". tsv has the counts as columns and no note.
func TestGroupRowsLeftOutNote(t *testing.T) {
	body := `{"items":[],"total":3,"next_cursor":null,"groups":{"owner":{
		"basis":"subtree","overlaps":false,"storages":[],"total_values":2,"values":[
			{"value":"dana","path_count":2,"file_count":2,"size_bytes":6,"allocated_bytes":4096,
			 "unsized_files":1,"unmeasured_entries":0,"size_unknown_count":0,"allocation_unknown_count":1},
			{"value":"lee","path_count":1,"file_count":1,"size_bytes":4,"allocated_bytes":4096,
			 "unsized_files":0,"unmeasured_entries":0,"size_unknown_count":0,"allocation_unknown_count":0}
		]}}}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {ok(body), ok(body), ok(body)},
	})

	for format, want := range map[string]string{
		"table": "note: 1 row has files with no recorded length, which SIZE leaves out\n",
		"wide":  "note: 1 row has files with no recorded length, which SIZE leaves out, and 1 row has entries or paths with no recorded space on disk, which ALLOCATED leaves out\n",
		"tsv":   "",
	} {
		got := runAgainst(t, server, "find", "--group-by", "owner", "-o", format)
		if got.exit != exitDone || got.stderr != want {
			t.Errorf("-o %s: exit %d, stderr %q, want %q", format, got.exit, got.stderr, want)
		}
		if format == "tsv" && !strings.HasSuffix(strings.SplitN(got.stdout, "\n", 3)[1], "\t1\t0\t0\t1") {
			t.Errorf("-o tsv: first row %q, want the four counts last", got.stdout)
		}
	}
}

// TestShowLeftOutNote prints, for one measurement, the note of du with
// Size and On disk: one note where both leave something out, and the
// entries alone where the measurement has no space on disk, whose On disk
// is then unknown.
func TestShowLeftOutNote(t *testing.T) {
	path := `{"storage_id":"` + tsvPathID + `","path":"atlas","registered_at":"` + tsvPathTime + `","registration_source":"user","tags":{},"attributes":{},
		"observation":{"observed_at":"` + tsvPathTime + `","source":"live","inventory_id":null,"kind":"directory","coverage":"full","entry":null,
		"subtree":{"file_count":1204,"size_bytes":52143817216,"allocated_bytes":52144021504,"unsized_files":3,"unmeasured_entries":1,"last_modified_at":null},
		"exclusions":{"permission_denied":0,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}}}`
	both := map[string][]standInAnswer{
		"GET /api/v1/storage/archive":  {ok(standInArchive)},
		"GET " + tsvPathBase + "/path": {ok(path)},
	}

	work := filesystemFixture("/mnt/work", new("work"))
	unallocated := filesystemRoutes(t, work)
	unallocated["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
	unallocated["GET /api/v1/storage/"+work.ID+"/path"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, observedWorkFolder("atlas", apiv1.SubtreeFacts{
		FileCount: 1, SizeBytes: new(int64(12)), UnmeasuredEntries: 2,
	}))}

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		target string
		note   string
		onDisk string
	}{
		{"size and on disk", both, "archive:atlas",
			"note: 3 files under archive:atlas have no recorded length and are not in Size, and 1 entry has no recorded space on disk and is not in On disk\n", ""},
		{"no space on disk", unallocated, "work:atlas",
			"note: 2 entries under work:atlas have no recorded space on disk and are not in On disk\n", "—"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, tc.routes)
			got := runAgainst(t, server, "show", tc.target)
			if got.exit != exitDone || got.stderr != tc.note {
				t.Fatalf("exit %d, stdout %q, stderr %q, want %q", got.exit, got.stdout, got.stderr, tc.note)
			}
			if tc.onDisk == "" {
				return
			}
			_, after, found := strings.Cut(got.stdout, "On disk:")
			line, _, _ := strings.Cut(after, "\n")
			if !found || strings.TrimSpace(line) != tc.onDisk {
				t.Errorf("stdout %q, want On disk %s", got.stdout, tc.onDisk)
			}
		})
	}
}

// TestPathRowsLeftOutNote names, for rows of registered paths, the column
// each figure is printed under (api/v1/spec/cli/output-coverage.md#report-what-a-printed-size-leaves-out, Text for
// people): a Filesystem's space on disk under ON DISK, or under SIZE in a
// table of both kinds, and a size under SIZE only where a row's size is
// printed.
func TestPathRowsLeftOutNote(t *testing.T) {
	const fs = "fs_d6jc2s8fctc5g3p2m7g0"
	const bk = "bk_d6jc2u0fctc5g3p2m7hg"
	work := `{"id": "` + fs + `", "slug": "work", "kind": "filesystem", "filesystem": {"path": "/srv/work", "machine_id": "mch_d6jc2rofctc5g3p2m7f0"}}`
	row := func(id, path string, unmeasured int) string {
		return `{"storage_id": "` + id + `", "path": "` + path + `", "registered_at": "2026-11-24T03:10:00.000000000Z", "tags": {},
			"observation": {"observed_at": "2026-11-24T03:10:00.000000000Z", "source": "live", "inventory_id": null, "kind": "directory", "coverage": "full", "entry": null,
			"subtree": {"file_count": 2, "size_bytes": 4, "allocated_bytes": 4096, "unsized_files": 1, "unmeasured_entries": ` + strconv.Itoa(unmeasured) + `, "last_modified_at": null},
			"exclusions": {"permission_denied": 0, "nested_mount": 0, "symlink": 0, "over_budget": 0, "io_error": 0}}}`
	}
	answer := func(rows ...string) standInAnswer {
		return ok(`{"items": [` + strings.Join(rows, ",") + `], "total": ` + strconv.Itoa(len(rows)) + `, "next_cursor": null, "groups": {}}`)
	}
	disk := answer(row(fs, "a", 1))
	both := answer(row(fs, "a", 1), row(bk, "b", 0))
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/record":       {ok(`{"own_machine": ` + standInMachine + `}`)},
		"GET /api/v1/storage":      {ok(`{"items": [` + work + `, ` + standInArchive + `], "total": 2, "next_cursor": null}`)},
		"POST /api/v1/paths/query": {disk, disk, both, both},
	})

	for _, c := range []struct{ format, want string }{
		{"table", "note: 1 row has entries with no recorded space on disk, which ON DISK leaves out\n"},
		{"wide", "note: 1 row has files with no recorded length, which SIZE leaves out, and 1 row has entries with no recorded space on disk, which ON DISK leaves out\n"},
		{"table", "note: " + mixedFigures + "\nnote: 1 row has files with no recorded length, which SIZE leaves out, and 1 row has entries with no recorded space on disk, which SIZE leaves out\n"},
		{"wide", "note: 2 rows have files with no recorded length, which SIZE leaves out, and 1 row has entries with no recorded space on disk, which ON DISK leaves out\n"},
	} {
		got := runAgainst(t, server, "find", "-o", c.format)
		if got.exit != exitDone || got.stderr != c.want {
			t.Errorf("-o %s: exit %d, stderr %q, want %q", c.format, got.exit, got.stderr, c.want)
		}
	}
}

func observedWorkFolder(path string, subtree apiv1.SubtreeFacts) apiv1.Path {
	at := fixtureRegisteredAt()
	return apiv1.Path{
		Path: path, StorageID: fixtureFilesystemID, RegisteredAt: at,
		Attributes: apiv1.Attributes{}, Tags: apiv1.Tags{}, EffectiveTags: apiv1.EffectiveTags{},
		Observation: &apiv1.Observation{
			ObservedAt: at, Kind: apiv1.ObservedKindDirectory, Source: apiv1.SourceLive,
			Coverage: apiv1.CoverageFull, Subtree: &subtree, Exclusions: &apiv1.Exclusions{},
		},
	}
}

// TestProjectedRowsLeftOutNote checks that notes describe the size columns
// selected for human output.
func TestProjectedRowsLeftOutNote(t *testing.T) {
	work := filesystemFixture("/mnt/work", new("work"))
	child := observedWorkFolder("parent/child", apiv1.SubtreeFacts{
		FileCount: 2, SizeBytes: new(int64(4)), AllocatedBytes: new(int64(4096)),
		UnsizedFiles: 1, UnmeasuredEntries: 2,
	})

	routes := filesystemRoutes(t, work)
	routes["POST /api/v1/paths/query"] = []standInAnswer{filesystemQueryRows(t)}
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
	routes["GET /api/v1/storage/"+work.ID+"/paths"] = []standInAnswer{
		fixtureAnswer(t, http.StatusOK, apiv1.PathPage{Items: []apiv1.Path{child}, Total: 1}),
	}
	routes["GET /api/v1/storage/"+work.ID+"/entries"] = []standInAnswer{
		fixtureAnswer(t, http.StatusOK, apiv1.EntryPage{
			Items: []apiv1.Entry{{
				DisplayName: "child", Path: &child.Path, Kind: apiv1.EntryKindDirectory, Subtree: child.Observation.Subtree,
			}},
			Listing: apiv1.EntryListing{
				Coverage: apiv1.CoverageFull, Source: apiv1.SourceInventory, ObservedAt: child.RegisteredAt,
			},
			Total: new(int64(1)), Warnings: []apiv1.EntryWarning{},
		}),
	}
	server, _ := serveRoutes(t, routes)

	for _, args := range [][]string{{"paths", "work:parent", "--nearest"}, {"ls", "work:parent"}} {
		t.Run(args[0], func(t *testing.T) {
			for _, tc := range []struct{ field, header, cell, note string }{
				{"unmeasured_entries", "UNMEASURED", "2", ""},
				{"size_bytes", "ON DISK", "4.0 KiB", "note: 1 row has entries with no recorded space on disk, which ON DISK leaves out\n"},
				{"allocated_bytes", "SIZE", "4 B", "note: 1 row has files with no recorded length, which SIZE leaves out\n"},
			} {
				t.Run(tc.field, func(t *testing.T) {
					got := runAgainst(t, server, append(append([]string{}, args...), "--fields", tc.field)...)
					if got.exit != exitDone || got.stderr != tc.note {
						t.Fatalf("exit %d, stderr %q, want %q", got.exit, got.stderr, tc.note)
					}
					lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
					if len(lines) < 2 || strings.TrimSpace(lines[len(lines)-2]) != tc.header || strings.TrimSpace(lines[len(lines)-1]) != tc.cell {
						t.Errorf("stdout %q, want a %s column with %s", got.stdout, tc.header, tc.cell)
					}
				})
			}
		})
	}
}
