// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

func TestMachineUsageCombinesItsFilesystems(t *testing.T) {
	t.Run("saved root allocation", checkMachineSavedRootAllocation)

	record, _ := openInventoryTestRecord(t)
	rootStorage, root := record.inventoryFilesystem(t)
	rootID := rootStorage.ID
	writeMachineFiles(t, root, map[string]int{"a.txt": 2000, "linked": 7000, "workspaces": 100, "other/o": 1000, "none/n": 500})
	for _, directory := range []string{"deep", "empty", "a %20b"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(root, "linked"), filepath.Join(root, "spare")); err != nil {
		t.Fatal(err)
	}
	otherID := record.addFilesystem(t, filepath.Join(root, "other")).ID
	unlistedID := record.addFilesystem(t, filepath.Join(root, "none")).ID
	record.listInventory(t, rootID)

	if err := os.Remove(filepath.Join(root, "workspaces")); err != nil {
		t.Fatal(err)
	}
	writeMachineFiles(t, root, map[string]int{"workspaces/p/x": 5000, "other/o": 9000, "deep/team/t": 300})
	if err := os.Rename(filepath.Join(root, "spare"), filepath.Join(root, "workspaces/q")); err != nil {
		t.Fatal(err)
	}
	volumeID := record.addFilesystem(t, filepath.Join(root, "workspaces")).ID
	teamID := record.addFilesystem(t, filepath.Join(root, "deep/team")).ID
	emptyID := record.addFilesystem(t, filepath.Join(root, "empty")).ID
	for _, id := range []string{volumeID, otherID, teamID, emptyID} {
		record.listInventory(t, id)
	}
	for _, row := range []struct{ id, path, key, value string }{
		{rootID, "", "owner", "root"}, {volumeID, "p", "project", "alpha"},
	} {
		tags := map[string]*string{row.key: &row.value}
		if _, err := record.updatePath(t.Context(), row.id, row.path, apiv1.PathPatch{Tags: wire.Of(tags)}); err != nil {
			t.Fatal(err)
		}
	}

	standalone := func(id string) apiv1.PathUsage {
		t.Helper()
		result, err := record.usage(t.Context(), id, apiv1.GetUsageParams{})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	whole, volume, other, team, empty := standalone(rootID), standalone(volumeID), standalone(otherID), standalone(teamID), standalone(emptyID)
	machine := filesystemSettings(t, rootStorage).MachineID
	scopeRoot := fixtureMachineScope(t, root)

	read := func(relative string) apiv1.MachineUsage {
		t.Helper()
		scope := filepath.Join(root, relative)
		response, err := record.client.GetMachineUsageWithResponse(t.Context(), machine, &apiv1.GetMachineUsageParams{Path: &scope, Sort: new(apiv1.UsageSortFiles)})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine usage report of %q = %+v, %v", scope, response, err)
		}
		wantPath := path.Join(scopeRoot, relative)
		if response.JSON200.MachineID != machine || response.JSON200.Path != wantPath {
			t.Fatalf("identity = %s %q, want %s %q", response.JSON200.MachineID, response.JSON200.Path, machine, wantPath)
		}
		return *response.JSON200
	}
	combined := read("")
	for _, check := range []struct {
		got   apiv1.Measure
		files int64
	}{{whole.Subtree, 5}, {volume.Subtree, 2}, {other.Subtree, 1}, {team.Subtree, 1}, {empty.Subtree, 0}} {
		if check.got.FileCount == nil {
			t.Fatalf("standalone count is null, want %d", check.files)
		}
		if *check.got.FileCount != check.files {
			t.Fatalf("standalone count = %d, want %d", *check.got.FileCount, check.files)
		}
	}
	oldOther := machineChild(t, whole.Children, "other")
	staleUsage, err := record.usage(t.Context(), rootID, apiv1.GetUsageParams{Path: new("workspaces")})
	if err != nil {
		t.Fatal(err)
	}
	stale := staleUsage.Entry
	if stale == nil || stale.SizeBytes == nil {
		t.Fatal("root listing lost the stale workspaces file")
	}
	wantBytes := *whole.Subtree.SizeBytes - *stale.SizeBytes - *oldOther.Subtree.SizeBytes + *volume.Subtree.SizeBytes + *other.Subtree.SizeBytes + *team.Subtree.SizeBytes
	oldEmpty := machineChild(t, whole.Children, "empty")
	wantUnmeasured := whole.Subtree.UnmeasuredEntries - oldOther.Subtree.UnmeasuredEntries - oldEmpty.Subtree.UnmeasuredEntries +
		volume.Subtree.UnmeasuredEntries + other.Subtree.UnmeasuredEntries + team.Subtree.UnmeasuredEntries + empty.Subtree.UnmeasuredEntries
	if stale.AllocatedBytes == nil {
		wantUnmeasured--
	}
	if combined.Subtree.FileCount == nil || *combined.Subtree.FileCount != 7 || *combined.Subtree.SizeBytes != wantBytes ||
		combined.Subtree.AllocatedBytes == nil || combined.Subtree.UnmeasuredEntries != wantUnmeasured {
		t.Fatalf("combined subtree = %s, want 7 files, %d bytes and %d unmeasured entries", asJSON(t, combined.Subtree), wantBytes, wantUnmeasured)
	}
	for place, own := range map[string]apiv1.Measure{"workspaces": volume.Subtree, "other": other.Subtree, "empty": empty.Subtree} {
		path := scopeRoot + "/" + place
		checkMachineMeasure(t, machineChild(t, combined.Children, path).Subtree, own)
		checkMachineRootOwner(t, combined.Registered, path, own)
	}
	if *machineChild(t, combined.Children, scopeRoot+"/other").Subtree.SizeBytes == *oldOther.Subtree.SizeBytes {
		t.Fatal("other retained the root listing's stale size")
	}
	checkMachineMeasure(t, machineRegistered(t, combined.Registered, path.Join(scopeRoot, "workspaces")).Subtree, machineRegistered(t, volume.Registered, "").Subtree)

	wantOmission := apiv1.UncountedFilesystem{StorageID: unlistedID, Path: scopeRoot + "/none", Reason: apiv1.UncountedFilesystemReasonNoInventory}
	if combined.Coverage != apiv1.CoverageFull || len(combined.UncountedFilesystems) != 1 || combined.UncountedFilesystems[0] != wantOmission {
		t.Fatalf("coverage %s, omissions %+v, want full with %+v", combined.Coverage, combined.UncountedFilesystems, wantOmission)
	}

	checkMachineReference(t, combined, rootID, whole)
	inside := read("workspaces/p")
	if !whole.ObservedAt.Before(volume.ObservedAt.Time) {
		t.Fatal("fixture must list the root before the volume")
	}
	checkMachineReference(t, inside, volumeID, volume)
	above := read("deep")
	checkMachineReference(t, above, teamID, team)
	if above.Subtree.FileCount == nil {
		t.Fatal("deep file count is null, want one")
	}
	if *above.Subtree.FileCount != 1 {
		t.Fatalf("deep has %d files, want one", *above.Subtree.FileCount)
	}

	atEmpty := read("empty")
	checkMachineReference(t, atEmpty, emptyID, empty)
	checkMachineMeasure(t, atEmpty.Subtree, empty.Subtree)
	checkMachineRootOwner(t, atEmpty.Registered, scopeRoot+"/empty", empty.Subtree)
	decoded := read("a %20b")
	if decoded.Kind == nil || *decoded.Kind != apiv1.EntryKindDirectory {
		t.Fatalf("decoded folder kind = %v, want directory", decoded.Kind)
	}

	largest, err := record.client.GetMachineUsageWithResponse(t.Context(), machine, &apiv1.GetMachineUsageParams{
		Path: &root, Depth: new(0), View: new(apiv1.UsageViewLargest),
	})
	if err != nil || largest.JSON200 == nil {
		t.Fatalf("largest usage report = %+v, %v", largest, err)
	}
	if len(largest.JSON200.Children) != 0 || largest.JSON200.Largest == nil ||
		len(*largest.JSON200.Largest) < 2 || (*largest.JSON200.Largest)[0].Path != scopeRoot ||
		(*largest.JSON200.Largest)[1].Path != path.Join(scopeRoot, "workspaces") {
		t.Fatalf("largest usage report at depth zero = %s", largest.Body)
	}

	// Tag and kind panels are machine analysis data. Check the same
	// mounted tally directly to check its per-mount registration boundaries.
	source := newListingSource(record.backend.Store)
	t.Cleanup(func() { _ = source.Close() })
	var mounts []storage.UsageMount
	for _, id := range []string{rootID, teamID, emptyID, unlistedID, otherID, volumeID} {
		filesystem, err := record.getStorage(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		place := fixtureMachineScope(t, filesystemSettings(t, filesystem).Path)
		mounts = append(mounts, machineTestMount(t, record, filesystem, strings.TrimPrefix(place, "/")))
	}
	counted, err := source.MachineUsage(t.Context(), mounts, usage.Request{
		Scope: strings.TrimPrefix(scopeRoot, "/") + "/", Components: true, FilesystemMeasures: true, Parts: usage.AllParts,
	}, func(key string) string { return "/" + key })
	if err != nil {
		t.Fatal(err)
	}
	// Five parent directories minus two replaced rows, plus four synthetic
	// roots and the p directory found inside the workspaces volume.
	var directories int64
	for _, group := range counted.Result.Kinds {
		if group.Label == "dir" {
			directories = group.Objects
		}
	}
	if directories != 8 {
		t.Fatalf("directories = %d, want 8", directories)
	}
	tags := make(map[string]usage.TagBreakdown)
	for _, tag := range counted.Result.Tags {
		tags[tag.Key] = tag
	}
	if project := tags["project"]; len(project.Values) != 1 || project.Values[0].Label != "alpha" || project.Values[0].Objects != 1 {
		t.Fatalf("project tag %+v, want p/x as alpha", project)
	}
	if owner := tags["owner"]; len(owner.Values) != 1 || owner.Values[0].Objects != 3 || owner.None.Objects != 4 {
		t.Fatalf("owner tag %+v, want 3 root files and 4 without owner across the mounts", owner)
	}
}

func checkMachineSavedRootAllocation(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	disk, root := record.inventoryFilesystem(t)
	mountPath := filepath.Join(root, "mount")
	if err := os.Mkdir(mountPath, 0o700); err != nil {
		t.Fatal(err)
	}
	mount := record.addFilesystem(t, mountPath)
	importListingWithRootAllocation(t, record, disk.ID, root, new(int64(4096)))
	importListingWithRootAllocation(t, record, mount.ID, mountPath, new(int64(8192)))

	read := func(path string) apiv1.MachineUsage {
		t.Helper()
		response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, disk).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine usage report of %q = %+v, %v", path, response, err)
		}
		return *response.JSON200
	}
	combined, mounted := read(root), read(mountPath)
	for _, check := range []struct {
		label string
		got   apiv1.Measure
		bytes int64
	}{
		{"both roots", combined.Subtree, 12288},
		{"root owner", machineRegistered(t, combined.Registered, fixtureMachineScope(t, root)).Own, 4096},
		{"mount child", machineChild(t, combined.Children, fixtureMachineScope(t, mountPath)).Subtree, 8192},
		{"mount scoped", mounted.Subtree, 8192},
	} {
		if check.got.AllocatedBytes == nil || *check.got.AllocatedBytes != check.bytes || check.got.UnmeasuredEntries != 0 {
			t.Errorf("%s = %s, want %d allocated bytes and no unmeasured entries", check.label, asJSON(t, check.got), check.bytes)
		}
	}
}

func fixtureMachineScope(t *testing.T, native string) string {
	t.Helper()
	scope, ok := storagepath.MachineScopePath(native)
	if !ok {
		t.Fatalf("fixture path %q is not an absolute machine path", native)
	}
	return scope
}

func TestMachineAnalysisCombinesVisiblePanels(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	disk, root := record.inventoryFilesystem(t)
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
		writeMachineFiles(t, place, files)
		for name := range files {
			if err := os.Chtimes(filepath.Join(place, name), modified, modified); err != nil {
				t.Fatal(err)
			}
		}

		dataset := filepath.Join(t.TempDir(), "listing")
		if _, err := command.List(t.Context(), command.ListOptions{
			Source: place, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true,
		}); err != nil {
			t.Fatal(err)
		}
		editManifest(t, dataset, func(manifest map[string]any) {
			coverage := swathExtension(manifest)["coverage"].(map[string]any)
			coverage["listing_started_at"] = finish.Add(-time.Minute)
			coverage["listing_finished_at"] = finish
		})
		if err := record.importInUse(t.Context(), id, dataset); err != nil {
			t.Fatal(err)
		}
	}
	rootFiles := make(map[string]int, len(early))
	for name, size := range early {
		rootFiles["box/"+name] = size
	}
	importAt(disk.ID, root, rootFiles, boundary.AddDate(0, 0, 1), earlyFinish)
	volume := record.addFilesystem(t, lateRoot)
	if err := os.Remove(filepath.Join(lateRoot, "shadow")); err != nil {
		t.Fatal(err)
	}
	importAt(volume.ID, lateRoot, late, boundary, earlyFinish.AddDate(0, 0, 8))

	omittedPath := filepath.Join(box, "unlisted")
	if err := os.Mkdir(omittedPath, 0o700); err != nil {
		t.Fatal(err)
	}
	omitted := record.addFilesystem(t, omittedPath)
	for _, row := range []struct{ id, key, value string }{
		{disk.ID, "box/a", "early"}, {disk.ID, "box/c", "zero"}, {volume.ID, "", "late"},
	} {
		patch := apiv1.PathPatch{Tags: wire.Of(map[string]*string{"project": &row.value})}
		if row.value == "early" {
			patch.Description = wire.Of("Inherited by the files in a")
		}
		if _, err := record.updatePath(t.Context(), row.id, row.key, patch); err != nil {
			t.Fatal(err)
		}
	}

	read := func(scope string, query ...string) (*apiv1.MachineUsage, []byte) {
		t.Helper()
		params := apiv1.GetMachineUsageParams{Path: &scope, Include: &everyPart, Resolution: new(apiv1.GetMachineUsageParamsResolution("day"))}
		if len(query) > 0 {
			params.Query = &query[0]
		}
		response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, disk).MachineID, &params)
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine analysis at %q: %v, %v", scope, response, err)
		}
		return response.JSON200, response.Body
	}

	got, fullBody := read(root)
	if got.PanelPath == nil || *got.PanelPath != fixtureMachineScope(t, box) || got.Path != fixtureMachineScope(t, root) ||
		len(got.Children) != 1 || got.Direct.FileCount == nil || *got.Direct.FileCount != 0 {
		t.Fatalf("want requested tree at %q and collapsed panels at %q, got scope %v and tree %+v", root, box, got.PanelPath, got)
	}
	machineChild(t, got.Children, fixtureMachineScope(t, box))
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
	if len(files) != 10 || files[0].Path == nil || *files[0].Path != fixtureMachineScope(t, filepath.Join(lateRoot, "newa.latea")) {
		t.Fatalf("largest files did not keep the absolute byte order: %+v", files)
	}
	lastTied := files[7]
	if storagepath.NativeWindows {
		if lastTied.Path == nil || *lastTied.Path != fixtureMachineScope(t, filepath.Join(lateRoot, rawName)) || lastTied.RawKey != nil {
			t.Fatalf("largest files did not keep the Unicode address: %+v", lastTied)
		}
	} else if lastTied.Path != nil || lastTied.RawKey == nil || string(*lastTied.RawKey) != filepath.Join(lateRoot, rawName) {
		t.Fatalf("largest files did not keep the raw address: %+v", lastTied)
	}
	if *got.Described.FileCount != 109 || *got.Inspection.ManySmallFiles[0].Path != fixtureMachineScope(t, filepath.Join(box, "a")) ||
		*got.Inspection.NoRecentWrites[0].Path != fixtureMachineScope(t, lateRoot) || *got.Inspection.NoDescription[0].Path != fixtureMachineScope(t, lateRoot) ||
		(*got.Hints)[fixtureMachineScope(t, lateRoot)] != "late" {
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

func writeMachineFiles(t *testing.T, root string, files map[string]int) {
	t.Helper()
	for file, size := range files {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			if !utf8.ValidString(file) && errors.Is(err, syscall.EILSEQ) {
				t.Skipf("filesystem refused the non-UTF-8 fixture name: %v", err)
			}
			t.Fatal(err)
		}
	}
}

func checkMachineReference(t *testing.T, got apiv1.MachineUsage, storage string, want apiv1.PathUsage) {
	t.Helper()
	if got.ObservedFrom.StorageID != storage || want.InventoryID == nil || got.ObservedFrom.InventoryID != *want.InventoryID || !got.ObservedAt.Equal(want.ObservedAt.Time) {
		t.Fatalf("reference = %+v at %v, want %s/%v at %v", got.ObservedFrom, got.ObservedAt, storage, want.InventoryID, want.ObservedAt)
	}
}

func checkMachineMeasure(t *testing.T, got, want apiv1.Measure) {
	t.Helper()
	if got.FileCount == nil || want.FileCount == nil || *got.FileCount != *want.FileCount || got.SizeBytes == nil || want.SizeBytes == nil || *got.SizeBytes != *want.SizeBytes {
		t.Fatalf("count or length differs: %+v vs %+v", got, want)
	}
	if (got.AllocatedBytes == nil) != (want.AllocatedBytes == nil) || got.AllocatedBytes != nil && *got.AllocatedBytes != *want.AllocatedBytes {
		t.Fatalf("allocation differs: %+v vs %+v", got, want)
	}
}

func machineChild(t *testing.T, rows []apiv1.UsageChild, path string) apiv1.UsageChild {
	t.Helper()
	for _, row := range rows {
		if row.Path != nil && *row.Path == path {
			return row
		}
	}
	t.Fatalf("no child %q in %+v", path, rows)
	return apiv1.UsageChild{}
}

func checkMachineRootOwner(t *testing.T, rows []apiv1.UsageRegisteredPath, path string, want apiv1.Measure) {
	t.Helper()
	if *want.FileCount != 0 || want.AllocatedBytes == nil || *want.AllocatedBytes != 0 || want.UnmeasuredEntries != 0 {
		checkMachineMeasure(t, machineRegistered(t, rows, path).Subtree, want)
		return
	}
	for _, row := range rows {
		if row.Path == path {
			t.Fatalf("unexpected registration %q for a root with zero files and zero allocation", path)
		}
	}
}

func machineRegistered(t *testing.T, rows []apiv1.UsageRegisteredPath, path string) apiv1.UsageRegisteredPath {
	t.Helper()
	for _, row := range rows {
		if row.Path == path {
			return row
		}
	}
	t.Fatalf("no registration %q in %+v", path, rows)
	return apiv1.UsageRegisteredPath{}
}

func TestMachineUsageUsesOldestListingFinish(t *testing.T) {
	record, _ := openInventoryTestRecord(t)
	parent := t.TempDir()
	earlyFinish := time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC)
	lateFinish := earlyFinish.AddDate(0, 0, 8)
	early := importMachineListing(t, record, parent, "early", earlyFinish, lateFinish.Add(time.Hour), false)
	late := importMachineListing(t, record, parent, "late", lateFinish, lateFinish, false)

	scope := storagepath.NativeMachinePath(parent)
	response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, early).MachineID, &apiv1.GetMachineUsageParams{Path: &scope})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("combined usage report = %+v, %v", response, err)
	}
	got := response.JSON200
	if got.ObservedFrom.StorageID != early.ID || !got.ObservedAt.Equal(earlyFinish) ||
		len(got.Inputs) != 2 || got.ObservedFrom.InventoryID != got.Inputs[0].InventoryID {
		t.Fatalf("reference %+v at %v with inputs %+v, want the inventory of %s at %v", got.ObservedFrom, got.ObservedAt, got.Inputs, early.ID, earlyFinish)
	}

	source := newListingSource(record.backend.Store)
	t.Cleanup(func() { _ = source.Close() })
	mounts := []storage.UsageMount{
		machineTestMount(t, record, early, "a"),
		machineTestMount(t, record, late, "b"),
	}
	read, err := source.MachineUsage(t.Context(), mounts, usage.Request{Components: true, FilesystemMeasures: true, Parts: usage.AllParts}, func(key string) string { return "/" + key })
	if err != nil {
		t.Fatal(err)
	}
	if read.Reference != 0 || len(read.Result.Ages) < 2 || read.Result.Ages[0].Label != "0-7 days" || read.Result.Ages[0].Objects != 12 || read.Result.Ages[1].Objects != 0 {
		t.Fatalf("reference %d and ages %+v, want A and 12 files younger than seven days", read.Reference, read.Result.Ages)
	}

	// The synthetic mount rows alone supply no provenance. Even if neither
	// selected inventory yields a row, both are eligible for the fallback.
	empty := usage.Scanner(emptyMachineScanner{})
	mounted := []usage.Mount{{Path: "a/", Objects: empty}, {Path: "b/", Objects: empty}}
	result, contributors, ref, err := source.computeMounted(t.Context(), mounted, nil, mounts, []int{0, 1}, usage.Request{Components: true, FilesystemMeasures: true}, func(key string) string { return "/" + key })
	if err != nil || result.Scoped.Objects != 0 || len(contributors) != 2 || ref != 0 {
		t.Fatalf("empty scope: files %d, contributors %v, reference %d, error %v", result.Scoped.Objects, contributors, ref, err)
	}
	if *mounts[ref].Handle.InventoryID != *mounts[0].Handle.InventoryID || !mounts[ref].Handle.ListingFinishedAt.Equal(earlyFinish) {
		t.Fatalf("empty scope picked %+v", mounts[ref].Handle)
	}

	// An older listing with only a synthetic root must not set the
	// reference for the files read from B.
	lease, err := source.openMountListing(t.Context(), mounts[1])
	if err != nil {
		t.Fatal(err)
	}
	defer lease.close()
	mounted[1].Objects = lease.run.Objects
	result, contributors, ref, err = source.computeMounted(t.Context(), mounted, []usageListing{lease}, mounts, []int{0, 1}, usage.Request{Components: true, FilesystemMeasures: true, Parts: usage.AllParts}, func(key string) string { return "/" + key })
	if err != nil || len(contributors) != 1 || ref != 1 || len(result.Ages) < 2 || result.Ages[1].Label != "7-30 days" || result.Ages[1].Objects != 6 || result.Ages[0].Objects != 0 {
		t.Fatalf("reference %d, contributors %v, ages %+v, error %v", ref, contributors, result.Ages, err)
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
		response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, early).MachineID, &apiv1.GetMachineUsageParams{Path: &scope, Query: &query})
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
	path := storagepath.NativeMachinePath(filesystemSettings(t, filesystem).Path) + "/missing"
	response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, filesystem).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("partial usage report = %+v, %v", response, err)
	}
	got := response.JSON200
	if got.Subtree.FileCount == nil || *got.Subtree.FileCount != 0 || got.Kind != nil || got.Coverage != apiv1.CoverageTruncated || got.UnreadEntries != 2 ||
		len(got.Inputs) != 1 || !got.ObservedAt.Equal(finish) || got.ObservedFrom.InventoryID != got.Inputs[0].InventoryID {
		t.Fatalf("partial usage report = %s", response.Body)
	}
}

func TestMachineUsageOfListingOfOnePrefixIsTruncated(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	disk := record.addFilesystem(t, root)
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "file"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	imported, err := record.importInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil {
		t.Fatal(err)
	}
	listed := imported.Inventory
	if !listed.InUse || listed.ScopePrefix == nil || *listed.ScopePrefix != "lab" || listed.Result == nil || listed.Result.Coverage != apiv1.CoverageFull {
		t.Fatalf("imported inventory = %+v, want a full listing of lab in use", listed)
	}

	path := filesystemSettings(t, disk).Path
	response, err := record.client.GetMachineUsageWithResponse(t.Context(), filesystemSettings(t, disk).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("machine usage report = %+v, %v", response, err)
	}
	got := response.JSON200
	if got.Subtree.FileCount == nil || *got.Subtree.FileCount != 1 || len(got.Inputs) != 1 {
		t.Fatalf("machine usage report = %s, want the one file of the listing of lab", response.Body)
	}
	if got.Coverage != apiv1.CoverageTruncated || got.UnreadEntriesOnly != nil {
		t.Fatalf("coverage = %s, unread_entries_only = %v, want truncated without unread_entries_only", got.Coverage, got.UnreadEntriesOnly)
	}

	// Placed at the machine's root, as a Filesystem at / is, the listing
	// counts no entry for that root, as the Filesystem's own usage does not.
	own, err := record.usage(t.Context(), disk.ID, apiv1.GetUsageParams{})
	if err != nil {
		t.Fatal(err)
	}
	source := newListingSource(record.backend.Store)
	t.Cleanup(func() { _ = source.Close() })
	atRoot, err := source.MachineUsage(t.Context(), []storage.UsageMount{machineTestMount(t, record, disk, "")},
		usage.Request{Components: true, FilesystemMeasures: true}, func(key string) string { return "/" + key })
	if err != nil {
		t.Fatal(err)
	}
	if missing := atRoot.Result.Scoped.Allocation.Missing; missing != own.Subtree.UnmeasuredEntries {
		t.Fatalf("unmeasured entries at the machine's root = %d, want the Filesystem's own %d", missing, own.Subtree.UnmeasuredEntries)
	}
}

type emptyMachineScanner struct{}

func (emptyMachineScanner) ScanBatches(ctx context.Context, _ []byte, _ int, _ func(usage.Batch) error) error {
	return ctx.Err()
}

func importMachineListing(t *testing.T, record *v1Record, parent, name string, finish, published time.Time, partial bool) apiv1.Storage {
	t.Helper()
	path := filepath.Join(parent, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	filesystem := record.addFilesystem(t, path)
	dataset := oneFilesystemListing(t, path)
	editManifest(t, dataset, func(manifest map[string]any) {
		extension := swathExtension(manifest)
		extension["published_at"] = published
		coverage := extension["coverage"].(map[string]any)
		coverage["listing_started_at"] = finish.Add(-time.Minute)
		coverage["listing_finished_at"] = finish
		if partial {
			coverage["complete"] = false
			coverage["unreadable"] = 2
		}
	})
	if err := record.importInUse(t.Context(), filesystem.ID, dataset); err != nil {
		t.Fatal(err)
	}

	return filesystem
}

func machineTestMount(t *testing.T, record *v1Record, filesystem apiv1.Storage, place string) storage.UsageMount {
	t.Helper()
	id := storageIDOf(t, filesystem)
	row, err := record.backend.Store.GetFilesystemByID(t.Context(), id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	handle, found, err := record.backend.Store.GetInventoryHandle(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	mount := storage.UsageMount{Filesystem: row, Path: place}
	if !found {
		return mount
	}
	registrations, err := record.backend.Store.ListUsageRegistrations(t.Context(), id, "")
	if err != nil {
		t.Fatal(err)
	}

	mount.Handle = &handle
	mount.Registrations = registrations
	return mount
}

// importListingWithRootAllocation attaches a listing of the live rows with
// explicit root-allocation evidence independent of the test filesystem.
func importListingWithRootAllocation(t *testing.T, record *v1Record, id, root string, allocated *int64) {
	t.Helper()
	if err := record.importInUse(t.Context(), id, listingWithRootAllocation(t, root, allocated)); err != nil {
		t.Fatal(err)
	}
}

func listingWithRootAllocation(t *testing.T, root string, allocated *int64) string {
	t.Helper()
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: root, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	editManifest(t, dataset, func(manifest map[string]any) {
		extension := swathExtension(manifest)
		facts, ok := extension["root_directory"].(map[string]any)
		if !ok {
			facts = make(map[string]any)
			extension["root_directory"] = facts
		}
		facts["allocated_bytes"] = allocated
	})
	return dataset
}
