// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

func TestMachineAnalysisCombinesVisiblePanels(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	disk, root := record.InventoryFilesystem(t)
	box := filepath.Join(root, "box")
	lateRoot := filepath.Join(box, "b")
	earlyFinish := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -8)
	boundary := earlyFinish.AddDate(0, 0, -30)
	rawName := "raw\xff.lateh"
	if storagepath.NativeWindows {
		// NTFS stores Unicode names.
		rawName = "rawÿ.lateh"
	}
	early := map[string]int{"a/shared.join": 90, "b/shadow": 10000, "c/zero": 0}
	late := map[string]int{"shared.join": 990, rawName: 1000}
	for i, letter := range "abcdefgh" {
		early[fmt.Sprintf("a/old%c.early%c", letter, letter)] = 100
		if i < 7 {
			late[fmt.Sprintf("new%c.late%c", letter, letter)] = 1000
		}
	}
	for i := range 100 {
		early[fmt.Sprintf("a/zero-%03d", i)] = 0
	}

	importAt := func(id, place string, files map[string]int, modified, finish time.Time) {
		t.Helper()
		swathtest.WriteMachineFiles(t, place, files)
		for name := range files {
			if err := os.Chtimes(filepath.Join(place, name), modified, modified); err != nil {
				t.Fatal(err)
			}
		}

		dataset := filepath.Join(t.TempDir(), "listing")
		if _, err := command.List(t.Context(), command.ListOptions{
			Source: place, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
		}); err != nil {
			t.Fatal(err)
		}
		swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
			coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
			coverage["listing_started_at"] = finish.Add(-time.Minute)
			coverage["listing_finished_at"] = finish
		})
		if err := record.ImportInUse(t.Context(), id, dataset); err != nil {
			t.Fatal(err)
		}
	}
	rootFiles := make(map[string]int, len(early))
	for name, size := range early {
		rootFiles["box/"+name] = size
	}
	importAt(disk.ID, root, rootFiles, boundary.AddDate(0, 0, 1), earlyFinish)
	volume := record.AddFilesystem(t, lateRoot)
	if err := os.Remove(filepath.Join(lateRoot, "shadow")); err != nil {
		t.Fatal(err)
	}
	importAt(volume.ID, lateRoot, late, boundary, earlyFinish.AddDate(0, 0, 8))

	omittedPath := filepath.Join(box, "unlisted")
	if err := os.Mkdir(omittedPath, 0o700); err != nil {
		t.Fatal(err)
	}
	omitted := record.AddFilesystem(t, omittedPath)
	for _, row := range []struct{ id, key, value string }{
		{disk.ID, "box/a", "early"}, {disk.ID, "box/c", "zero"}, {volume.ID, "", "late"},
	} {
		patch := apiv1.PathPatch{Tags: wire.Of(map[string]*string{"project": &row.value})}
		if row.value == "early" {
			patch.Description = wire.Of("Inherited by the files in a")
		}
		if _, err := record.UpdatePath(t.Context(), row.id, row.key, patch); err != nil {
			t.Fatal(err)
		}
	}

	read := func(scope string, query ...string) (*apiv1.MachineUsage, []byte) {
		t.Helper()
		params := apiv1.GetMachineUsageParams{Path: &scope, Include: &swathtest.EveryPart, Resolution: new(apiv1.GetMachineUsageParamsResolution("day"))}
		if len(query) > 0 {
			params.Query = &query[0]
		}
		response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, disk).MachineID, &params)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine analysis at %q: %v, %v", scope, response, err)
		}
		return response.JSON200, response.Body
	}

	got, fullBody := read(root)
	if got.PanelPath == nil || *got.PanelPath != swathtest.FixtureMachineScope(t, box) || got.Path != swathtest.FixtureMachineScope(t, root) ||
		len(got.Children) != 1 || got.Direct.FileCount == nil || *got.Direct.FileCount != 0 {
		t.Fatalf("want requested tree at %q and collapsed panels at %q, got scope %v and tree %+v", root, box, got.PanelPath, got)
	}
	swathtest.MachineChild(t, got.Children, swathtest.FixtureMachineScope(t, box))
	if got.MedianBytes == nil || *got.MedianBytes != 0 || got.LargestOnePercentSizeBytes == nil || *got.LargestOnePercentSizeBytes != 1000 ||
		*got.Unfiltered.FileCount != 119 || *got.Subtree.SizeBytes != 9880 || got.Space != nil {
		t.Fatalf("combined estimates and totals = %s", fullBody)
	}
	if got.Types.Top[0].Label != "join" || len(got.Types.Top) != 8 ||
		*(*got.SizeBands)[0].Subtree.FileCount != 101 {
		t.Fatalf("global rollup and zero band = %+v, %+v", got.Types, *got.SizeBands)
	}
	if got.Timeline.Resolution != "day" || len(got.Timeline.Bins) != 31 ||
		!got.Timeline.Bins[0].Start.Equal(boundary) || *got.Timeline.Bins[0].Subtree.FileCount != 9 ||
		*got.Timeline.Bins[1].Subtree.FileCount != 110 ||
		*(*got.Ages)[1].Subtree.FileCount != 110 || *(*got.Ages)[2].Subtree.FileCount != 9 {
		t.Fatalf("common-reference ages or timeline = %+v, %+v", *got.Ages, got.Timeline)
	}
	files := *got.LargestFiles
	if len(files) != 10 || files[0].Path == nil || *files[0].Path != swathtest.FixtureMachineScope(t, filepath.Join(lateRoot, "newa.latea")) {
		t.Fatalf("largest files did not keep the absolute byte order: %+v", files)
	}
	lastTied := files[7]
	if storagepath.NativeWindows {
		if lastTied.Path == nil || *lastTied.Path != swathtest.FixtureMachineScope(t, filepath.Join(lateRoot, rawName)) || lastTied.RawKey != nil {
			t.Fatalf("largest files did not keep the Unicode address: %+v", lastTied)
		}
	} else if lastTied.Path != nil || lastTied.RawKey == nil || string(*lastTied.RawKey) != filepath.Join(lateRoot, rawName) {
		t.Fatalf("largest files did not keep the raw address: %+v", lastTied)
	}
	if *got.Described.FileCount != 109 || *got.Inspection.ManySmallFiles[0].Path != swathtest.FixtureMachineScope(t, filepath.Join(box, "a")) ||
		*got.Inspection.NoRecentWrites[0].Path != swathtest.FixtureMachineScope(t, lateRoot) || *got.Inspection.NoDescription[0].Path != swathtest.FixtureMachineScope(t, lateRoot) ||
		(*got.Hints)[swathtest.FixtureMachineScope(t, lateRoot)] != "late" {
		t.Fatalf("machine inspection, description, or hints = %+v, %+v, %+v", got.Inspection, got.Described, got.Hints)
	}
	if len(got.UncountedFilesystems) != 1 || got.UncountedFilesystems[0].StorageID != omitted.ID {
		t.Fatalf("omissions = %+v", got.UncountedFilesystems)
	}

	filtered, _ := read(root, "project:late")
	if *filtered.Subtree.FileCount != 9 || *filtered.Unfiltered.FileCount != 119 ||
		!reflect.DeepEqual(filtered.Inputs, got.Inputs) || !reflect.DeepEqual(filtered.Kinds, got.Kinds) ||
		filtered.ObservedFrom.StorageID != disk.ID || !filtered.ObservedAt.Equal(earlyFinish) ||
		*(*filtered.Ages)[2].Subtree.FileCount != 9 || filtered.Kind == nil || *filtered.Kind != apiv1.EntryKindDirectory {
		t.Fatalf("newer-only filter lost totals, unfiltered input facts or common reference: %+v", filtered)
	}

	file, _ := read(filepath.Join(lateRoot, "newa.latea"), "project:absent")
	if file.Kind == nil || *file.Kind != apiv1.EntryKindFile ||
		file.Entry == nil || *file.Entry.SizeBytes != 1000 ||
		file.ObservedFrom.StorageID != volume.ID {
		t.Fatalf("filtered file lost the owning inventory or exact entry: %+v", file)
	}

	_, body := read(root, "project:absent")
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["median_bytes"]) != "null" || string(fields["largest_one_percent_size_bytes"]) != "null" {
		t.Fatalf("empty selection estimates = %s and %s, want explicit nulls", fields["median_bytes"], fields["largest_one_percent_size_bytes"])
	}
}

// TestMachineUsageQueryKeepsFilesDatedAfterTheOldestListing reads modified
// of a file dated after the oldest listing's end, which a machine's report
// takes as its reference, as the file's own time.
func TestMachineUsageQueryKeepsFilesDatedAfterTheOldestListing(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	parent := t.TempDir()
	// The fixture's files were modified on 18 November.
	earlyFinish := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	lateFinish := earlyFinish.AddDate(0, 0, 8)
	early := importMachineListing(t, record, parent, "early", earlyFinish, earlyFinish, false)
	importMachineListing(t, record, parent, "late", lateFinish, lateFinish, false)

	scope := storagepath.NativeMachinePath(parent)
	for _, query := range []string{"modified:*", "modified:>=2026-11-18", "(modified:* OR file_size:<0)"} {
		response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, early).MachineID, &apiv1.GetMachineUsageParams{Path: &scope, Query: &query})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("%s: machine usage report = %+v, %v", query, response, err)
		}
		if got := response.JSON200.Subtree.FileCount; got == nil || *got != 12 {
			t.Errorf("%s: want the 12 files of both listings: %s", query, response.Body)
		}
	}
}

func TestMachineUsageIncludesPartialInventoryWithNoRows(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	finish := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	filesystem := importMachineListing(t, record, t.TempDir(), "partial", finish, finish, true)
	path := storagepath.NativeMachinePath(swathtest.FilesystemSettings(t, filesystem).Path) + "/missing"
	response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, filesystem).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("partial usage report = %+v, %v", response, err)
	}
	got := response.JSON200
	if got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 || got.Kind != nil || got.Coverage != apiv1.CoverageTruncated || got.UnreadEntries != 2 ||
		len(got.Inputs) != 1 || !got.ObservedAt.Equal(finish) || got.ObservedFrom.InventoryID != got.Inputs[0].InventoryID {
		t.Fatalf("partial usage report = %s", response.Body)
	}
}

// TestMachineUsageTakesTheMachinesOwnPaths reads a folder of another machine
// by each spelling that machine has for it, on whatever system the server
// runs (api/v1/spec/api/schemas/FilesystemSettings.md, Placing a machine's
// path). The storagepath tests hold the forms.
func TestMachineUsageTakesTheMachinesOwnPaths(t *testing.T) {
	fixture := newCommitFixture(t)
	handler := fixture.record.Handler
	for _, disk := range []struct{ machine, slug, path string }{
		{"pc", "drive", `D:\data`},
		{"laptop", "share", `\\nas\lab`},
		{"rig", "work", "/mnt/work"},
	} {
		added := mustCall(t, handler, http.MethodPost, "/api/v1/machines", `{"slug": "`+disk.machine+`"}`, http.StatusCreated)
		id := added["machine"].(map[string]any)["id"].(string)
		mustCall(t, handler, http.MethodPost, "/api/v1/storage", `{"kind": "filesystem", "slug": "`+disk.slug+`", "settings": {"path": `+strconv.Quote(disk.path)+`, "machine_id": "`+id+`"}}`, http.StatusCreated)
		// The disk's listing, as its own machine writes it: a/f and b.
		listing := fixture.list(t)
		swathtest.EditManifest(t, listing, func(manifest map[string]any) {
			swathtest.Extension(manifest)["source"].(map[string]any)["uri"] = disk.path
		})
		committed(t, handler, fixture.drop(t, disk.slug, "upload", "client", listing), nil, true)
	}

	for _, test := range []struct {
		machine, path string
		files         float64 // 0 for a path refused
	}{
		{"pc", `D:\data`, 2},
		{"pc", `d:/data/a`, 1},
		{"pc", "/D:/data/a", 1},
		{"pc", "D:data", 0},
		{"laptop", `\\NAS\Lab\a`, 1},
		{"rig", "/mnt/work/a", 1},
		{"rig", `D:\data`, 0},
	} {
		t.Run(test.machine+" "+test.path, func(t *testing.T) {
			target := "/api/v1/machines/" + test.machine + "/usage?path=" + url.QueryEscape(test.path)
			status, answer := call(t.Context(), t, handler, http.MethodGet, target, "", "")
			if test.files == 0 {
				wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_PATH", map[string]any{"path": test.path})
				return
			}
			subtree, _ := answer["subtree"].(map[string]any)
			if status != http.StatusOK || subtree["file_count"] != test.files {
				t.Errorf("getMachineUsage = %d %v, want %v files", status, answer, test.files)
			}
		})
	}
}

func importMachineListing(t *testing.T, record *v1Record, parent, name string, finish, published time.Time, partial bool) apiv1.Storage {
	t.Helper()
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	filesystem := record.AddFilesystem(t, path)
	dataset := swathtest.OneFilesystemListing(t, path)
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		extension := swathtest.Extension(manifest)
		extension["published_at"] = published
		coverage := extension["coverage"].(map[string]any)
		coverage["listing_started_at"] = finish.Add(-time.Minute)
		coverage["listing_finished_at"] = finish
		if partial {
			coverage["complete"] = false
			coverage["unreadable"] = 2
		}
	})
	if err := record.ImportInUse(t.Context(), filesystem.ID, dataset); err != nil {
		t.Fatal(err)
	}

	return filesystem
}
