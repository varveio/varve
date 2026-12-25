// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

func TestMachineUsageCombinesItsFilesystems(t *testing.T) {
	t.Run("saved root allocation", checkMachineSavedRootAllocation)

	record, _ := openInventoryTestRecord(t)
	rootStorage, root := record.InventoryFilesystem(t)
	rootID := rootStorage.ID
	swathtest.WriteMachineFiles(t, root, map[string]int{"a.txt": 2000, "linked": 7000, "workspaces": 100, "other/o": 1000, "none/n": 500})
	for _, directory := range []string{"deep", "empty", "a %20b"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(root, "linked"), filepath.Join(root, "spare")); err != nil {
		t.Fatal(err)
	}
	otherID := record.AddFilesystem(t, filepath.Join(root, "other")).ID
	unlistedID := record.AddFilesystem(t, filepath.Join(root, "none")).ID
	record.ListInventory(t, rootID)

	if err := os.Remove(filepath.Join(root, "workspaces")); err != nil {
		t.Fatal(err)
	}
	swathtest.WriteMachineFiles(t, root, map[string]int{"workspaces/p/x": 5000, "other/o": 9000, "deep/team/t": 300})
	if err := os.Rename(filepath.Join(root, "spare"), filepath.Join(root, "workspaces/q")); err != nil {
		t.Fatal(err)
	}
	volumeID := record.AddFilesystem(t, filepath.Join(root, "workspaces")).ID
	teamID := record.AddFilesystem(t, filepath.Join(root, "deep/team")).ID
	emptyID := record.AddFilesystem(t, filepath.Join(root, "empty")).ID
	for _, id := range []string{volumeID, otherID, teamID, emptyID} {
		record.ListInventory(t, id)
	}
	for _, row := range []struct{ id, path, key, value string }{
		{rootID, "", "owner", "root"}, {volumeID, "p", "project", "alpha"},
	} {
		tags := map[string]*string{row.key: &row.value}
		if _, err := record.UpdatePath(t.Context(), row.id, row.path, apiv1.PathPatch{Tags: wire.Of(tags)}); err != nil {
			t.Fatal(err)
		}
	}

	standalone := func(id string) apiv1.PathUsage {
		t.Helper()
		result, err := record.Usage(t.Context(), id, apiv1.GetUsageParams{})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	whole, volume, other, team, empty := standalone(rootID), standalone(volumeID), standalone(otherID), standalone(teamID), standalone(emptyID)
	machine := swathtest.FilesystemSettings(t, rootStorage).MachineID
	scopeRoot := swathtest.FixtureMachineScope(t, root)

	read := func(relative string) apiv1.MachineUsage {
		t.Helper()
		scope := filepath.Join(root, relative)
		response, err := record.Client.GetMachineUsageWithResponse(t.Context(), machine, &apiv1.GetMachineUsageParams{Path: &scope, Sort: new(apiv1.UsageSortFiles)})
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
	oldOther := swathtest.MachineChild(t, whole.Children, "other")
	staleUsage, err := record.Usage(t.Context(), rootID, apiv1.GetUsageParams{Path: new("workspaces")})
	if err != nil {
		t.Fatal(err)
	}
	stale := staleUsage.Entry
	if stale == nil || stale.SizeBytes == nil {
		t.Fatal("root listing lost the stale workspaces file")
	}
	wantBytes := *whole.Subtree.SizeBytes - *stale.SizeBytes - *oldOther.Subtree.SizeBytes + *volume.Subtree.SizeBytes + *other.Subtree.SizeBytes + *team.Subtree.SizeBytes
	oldEmpty := swathtest.MachineChild(t, whole.Children, "empty")
	wantUnmeasured := whole.Subtree.UnmeasuredEntries - oldOther.Subtree.UnmeasuredEntries - oldEmpty.Subtree.UnmeasuredEntries +
		volume.Subtree.UnmeasuredEntries + other.Subtree.UnmeasuredEntries + team.Subtree.UnmeasuredEntries + empty.Subtree.UnmeasuredEntries
	if stale.AllocatedBytes == nil {
		wantUnmeasured--
	}
	if combined.Subtree.FileCount == nil || *combined.Subtree.FileCount != 7 || *combined.Subtree.SizeBytes != wantBytes ||
		combined.Subtree.AllocatedBytes == nil || combined.Subtree.UnmeasuredEntries != wantUnmeasured {
		t.Fatalf("combined subtree = %s, want 7 files, %d bytes and %d unmeasured entries", swathtest.AsJSON(t, combined.Subtree), wantBytes, wantUnmeasured)
	}
	for place, own := range map[string]apiv1.Measure{"workspaces": volume.Subtree, "other": other.Subtree, "empty": empty.Subtree} {
		path := scopeRoot + "/" + place
		checkMachineMeasure(t, swathtest.MachineChild(t, combined.Children, path).Subtree, own)
		checkMachineRootOwner(t, combined.Registered, path, own)
	}
	if *swathtest.MachineChild(t, combined.Children, scopeRoot+"/other").Subtree.SizeBytes == *oldOther.Subtree.SizeBytes {
		t.Fatal("other retained the root listing's stale size")
	}
	checkMachineMeasure(t, machineRegistered(t, combined.Registered, path.Join(scopeRoot, "workspaces")).Subtree, machineRegistered(t, volume.Registered, "").Subtree)

	wantOmission := apiv1.UncountedFilesystem{StorageID: unlistedID, Path: filepath.Join(root, "none"), Reason: apiv1.UncountedFilesystemReasonNoInventory}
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

	largest, err := record.Client.GetMachineUsageWithResponse(t.Context(), machine, &apiv1.GetMachineUsageParams{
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
	source := newListingSource(record.store)
	t.Cleanup(func() { _ = source.Close() })
	var mounts []explore.UsageMount
	for _, id := range []string{rootID, teamID, emptyID, unlistedID, otherID, volumeID} {
		filesystem, err := record.GetStorage(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		place := swathtest.FixtureMachineScope(t, swathtest.FilesystemSettings(t, filesystem).Path)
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
	disk, root := record.InventoryFilesystem(t)
	mountPath := filepath.Join(root, "mount")
	if err := os.Mkdir(mountPath, 0o700); err != nil {
		t.Fatal(err)
	}
	mount := record.AddFilesystem(t, mountPath)
	importListingWithRootAllocation(t, record, disk.ID, root, new(int64(4096)))
	importListingWithRootAllocation(t, record, mount.ID, mountPath, new(int64(8192)))

	read := func(path string) apiv1.MachineUsage {
		t.Helper()
		response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, disk).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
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
		{"root owner", machineRegistered(t, combined.Registered, swathtest.FixtureMachineScope(t, root)).Own, 4096},
		{"mount child", swathtest.MachineChild(t, combined.Children, swathtest.FixtureMachineScope(t, mountPath)).Subtree, 8192},
		{"mount scoped", mounted.Subtree, 8192},
	} {
		if check.got.AllocatedBytes == nil || *check.got.AllocatedBytes != check.bytes || check.got.UnmeasuredEntries != 0 {
			t.Errorf("%s = %s, want %d allocated bytes and no unmeasured entries", check.label, swathtest.AsJSON(t, check.got), check.bytes)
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
	response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, early).MachineID, &apiv1.GetMachineUsageParams{Path: &scope})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("combined usage report = %+v, %v", response, err)
	}
	got := response.JSON200
	if got.ObservedFrom.StorageID != early.ID || !got.ObservedAt.Equal(earlyFinish) ||
		len(got.Inputs) != 2 || got.ObservedFrom.InventoryID != got.Inputs[0].InventoryID {
		t.Fatalf("reference %+v at %v with inputs %+v, want the inventory of %s at %v", got.ObservedFrom, got.ObservedAt, got.Inputs, early.ID, earlyFinish)
	}

	source := newListingSource(record.store)
	t.Cleanup(func() { _ = source.Close() })
	mounts := []explore.UsageMount{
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

func TestMachineUsageOfListingOfOnePrefixIsTruncated(t *testing.T) {
	record := openV1Record(t)
	root := t.TempDir()
	disk := record.AddFilesystem(t, root)
	folder := filepath.Join(root, "lab")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "file"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: folder, Output: dataset, Metadata: swathtest.FilesystemListingTier(), OneFileSystem: true,
	}); err != nil {
		t.Fatal(err)
	}
	imported, err := record.ImportInventory(t.Context(), disk.ID, apiv1.ImportInventoryRequest{Location: dataset})
	if err != nil {
		t.Fatal(err)
	}
	listed := imported.Inventory
	if !listed.InUse || listed.ScopePrefix == nil || *listed.ScopePrefix != "lab" || listed.Result == nil || listed.Result.Coverage != apiv1.CoverageFull {
		t.Fatalf("imported inventory = %+v, want a full listing of lab in use", listed)
	}

	path := swathtest.FilesystemSettings(t, disk).Path
	response, err := record.Client.GetMachineUsageWithResponse(t.Context(), swathtest.FilesystemSettings(t, disk).MachineID, &apiv1.GetMachineUsageParams{Path: &path})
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
	own, err := record.Usage(t.Context(), disk.ID, apiv1.GetUsageParams{})
	if err != nil {
		t.Fatal(err)
	}
	source := newListingSource(record.store)
	t.Cleanup(func() { _ = source.Close() })
	atRoot, err := source.MachineUsage(t.Context(), []explore.UsageMount{machineTestMount(t, record, disk, "")},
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

func machineTestMount(t *testing.T, record *v1Record, filesystem apiv1.Storage, place string) explore.UsageMount {
	t.Helper()
	id := swathtest.StorageIDOf(t, filesystem)
	row, err := record.backend.Store.GetFilesystemByID(t.Context(), id.Payload)
	if err != nil {
		t.Fatal(err)
	}
	handle, found, err := record.store.GetInventoryHandle(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	mount := explore.UsageMount{Filesystem: row, Path: place}
	if !found {
		return mount
	}
	registrations, err := record.store.ListUsageRegistrations(t.Context(), id, "")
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
	if err := record.ImportInUse(t.Context(), id, swathtest.ListingWithRootAllocation(t, root, allocated)); err != nil {
		t.Fatal(err)
	}
}
