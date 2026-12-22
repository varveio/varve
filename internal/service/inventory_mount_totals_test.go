// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
	"github.com/varveio/varve/internal/wire"
)

type mountTotalRows struct{ listedRows }

func (rows mountTotalRows) Page(_ context.Context, request listing.PageRequest) (listing.Page, error) {
	var page listing.Page
	for _, entry := range rows.listedRows {
		key := string(entry.Key)
		if key == string(request.Prefix) {
			page.Self = &entry
			continue
		}
		if child, ok := strings.CutPrefix(key, string(request.Prefix)); ok && !strings.Contains(strings.TrimSuffix(child, "/"), "/") {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, nil
}

func (rows mountTotalRows) Summarize(context.Context, []listing.Target, listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	return nil, listing.Evidence{}, fmt.Errorf("unexpected summary of mount fixture")
}

func TestFreshFilesystemInventoryMountCount(t *testing.T) {
	record := openV1Record(t)
	id, root := record.inventoryFilesystemID(t)
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The listing has no root row. A directory containing a listed child
	// supplies the root's device, so the empty directory can be classified.
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	listInUse(t, record, id)

	for _, test := range []struct {
		name  string
		path  string
		items int
	}{
		{name: "nonempty", items: 2},
		{name: "empty", path: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := record.client.ListEntriesWithResponse(t.Context(), id.String(), &apiv1.ListEntriesParams{
				Source: new(apiv1.SourceInventory), Path: &test.path,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := response.JSON200
			if got == nil || got.Listing.Coverage != apiv1.CoverageFull || len(got.Items) != test.items {
				t.Fatalf("entries = %s, want full inventory coverage with %d rows", response.Body, test.items)
			}
			if count := got.Listing.NestedMountCount; count == nil || *count != 0 {
				t.Errorf("entries = %s, want nested_mount_count: 0", response.Body)
			}
		})
	}
}

type unclassifiableFilesystemChildren struct{}

func (unclassifiableFilesystemChildren) ListFilesystemChildren(context.Context, *os.File, storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	return storage.FilesystemContentsResult{Items: []storage.FilesystemEntry{
		{Key: []byte("unknown/"), Kind: listing.KindDir.String(), Issue: new(storage.EntryIssueError)},
	}}, nil
}

func TestLiveFilesystemEntriesMountCount(t *testing.T) {
	record := openV1Record(t)
	created, err := record.addStorage(t.Context(), apiv1.CreateStorageRequest{
		Kind:        apiv1.StorageKindFilesystem,
		Settings:    newStorageSettings(apiv1.NewFilesystem{Path: t.TempDir()}),
		LiveListing: new(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Storage.ID
	params := &apiv1.ListEntriesParams{Source: new(apiv1.SourceLive)}

	t.Run("empty", func(t *testing.T) {
		response, err := record.client.ListEntriesWithResponse(t.Context(), id, params)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || got.Listing.Coverage != apiv1.CoverageFull || len(got.Items) != 0 {
			t.Fatalf("entries = %s, want a complete empty live listing", response.Body)
		}
		if count := got.Listing.NestedMountCount; count == nil || *count != 0 {
			t.Errorf("entries = %s, want nested_mount_count: 0", response.Body)
		}
	})
	t.Run("unclassifiable", func(t *testing.T) {
		backend := record.backend
		backend.Explore = teststorage.NewExplore(record.store, explore.Readers{
			Children: unclassifiableFilesystemChildren{},
			Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		}, nil)
		live := v1Over(t, backend, record.home)
		response, err := live.client.ListEntriesWithResponse(t.Context(), id, params)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || len(got.Items) != 1 || got.Items[0].Issue == nil || *got.Items[0].Issue != apiv1.EntryIssueEntryError {
			t.Fatalf("entries = %s, want a live listing with an unclassifiable directory", response.Body)
		}
		if got.Listing.NestedMountCount != nil {
			t.Errorf("entries = %s, want nested_mount_count omitted", response.Body)
		}
	})
}

func TestFilesystemInventoryMountTotals(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	id, root := record.inventoryFilesystemID(t)
	device := swathRootDevice(t, root)
	if device == nil {
		t.Skip("test filesystem has no device identity")
	}
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "mount"), 0o700); err != nil {
		t.Fatal(err)
	}

	rootDir, err := localfs.OpenDirectory(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	liveRootFacts, err := swathlocal.ReadRootFacts(ctx, rootDir)
	_ = rootDir.Close()
	if err != nil {
		t.Fatal(err)
	}

	wantAllocated := int64(4096)
	if liveRootFacts.AllocatedBytes != nil {
		wantAllocated += *liveRootFacts.AllocatedBytes
	}

	settled := record.listInventory(t, id.String())
	if settled.Status != apiv1.InventoryStatusCompleted || !settled.InUse {
		t.Fatalf("settled inventory = %+v, want it completed and in use", settled)
	}
	rootFacts := openSnapshot(t, *settled.Location, "").Metadata().RootDirectory

	wantRootTotal := int64(4096)
	if rootFacts != nil && rootFacts.AllocatedBytes != nil {
		wantRootTotal += *rootFacts.AllocatedBytes
	}
	if _, err := record.register(ctx, id.String(), apiv1.CreatePathRequest{
		Path: "mount", Tags: wire.Of(map[string]*string{"team": new("test")}), Refresh: new(false),
	}); err != nil {
		t.Fatal(err)
	}

	// Give the attached listing a synthetic mount row with deterministic
	// allocation, so this regression needs no actual mount.
	file := fileRow("data/file", 4, settleOld)
	file.Device = device
	data := dirRow("data/")
	data.Device = device
	data.AllocatedBytes = new(int64)
	loose := file
	loose.Key = []byte("file")
	mount := dirRow("mount/")
	mount.Device = new(*device ^ 1)
	mount.AllocatedBytes = new(int64(8192))
	empty := dirRow("empty/")
	empty.Device = device
	source := newListingReads(record.store, "")
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	onlineChecks, deviceEvidence := true, true
	var unknownDevicePath string
	unknownKind := false
	withoutMount := false
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		rows := listedRows{loose, mount}
		if deviceEvidence {
			rows = listedRows{data, file, mount}
		}
		if onlineChecks {
			rows = listedRows{data, file, empty, mount}
		}
		if withoutMount {
			rows = listedRows{data, file}
		}
		if unknownDevicePath != "" {
			unknown := dirRow(unknownDevicePath)
			unknown.Device = nil
			unknown.AllocatedBytes = new(int64(8192))
			rows = append(rows, unknown)
		}
		if unknownKind {
			rows = append(rows, listing.Entry{Key: []byte("unclassified"), Kind: listing.KindUnknown})
		}
		return mountTotalRows{rows}, nil
	}
	backend, store := record.backend, record.store
	backend.Explore = teststorage.NewExplore(store, explore.Readers{
		Children: localfs.NewSource("test"),
		Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		Buckets:  source,
		Usages:   source,
	}, nil)

	record = v1Over(t, backend, record.home)

	t.Run("entries", func(t *testing.T) {
		response, err := record.client.ListEntriesWithResponse(ctx, id.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON200 == nil {
			t.Fatalf("entries = %s", response.Body)
		}
		if count := response.JSON200.Listing.NestedMountCount; count == nil || *count != 1 {
			t.Errorf("entries = %s, want one boundary in the scope", response.Body)
		}
		for _, entry := range response.JSON200.Items {
			if entry.Path != nil && *entry.Path == "empty" && entry.Subtree != nil && entry.Subtree.FileCount == 0 &&
				entry.Subtree.AllocatedBytes != nil && *entry.Subtree.AllocatedBytes == 4096 {
				return
			}
		}
		t.Errorf("entries = %s, want empty directory with 0 files and 4096 allocated bytes", response.Body)
	})
	t.Run("projected entries", func(t *testing.T) {
		response, err := record.client.ListEntriesWithResponse(ctx, id.String(), &apiv1.ListEntriesParams{Limit: new(apiv1.LimitParam(1))})
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || len(got.Items) != 1 || got.Items[0].Issue != nil ||
			got.Listing.NestedMountCount == nil || *got.Listing.NestedMountCount != 1 {
			t.Errorf("entries = %s, want count of one with the boundary row outside the page", response.Body)
		}
	})
	t.Run("mount top entries", func(t *testing.T) {
		response, err := record.client.ListEntriesWithResponse(ctx, id.String(), &apiv1.ListEntriesParams{Path: new("mount")})
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil || len(got.Items) != 0 || got.Listing.Coverage != apiv1.CoverageFull ||
			got.Listing.NestedMountCount == nil || *got.Listing.NestedMountCount != 1 {
			t.Errorf("mount entries = %s, want a full empty page with a count of one", response.Body)
		}
	})
	t.Run("unknown device entries", func(t *testing.T) {
		unknownDevicePath = "data/unknown/"
		defer func() { unknownDevicePath = "" }()
		response, err := record.client.ListEntriesWithResponse(ctx, id.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil {
			t.Fatalf("entries = %s", response.Body)
		}
		if got.Listing.Coverage != apiv1.CoverageTruncated || got.Listing.UnreadEntriesOnly != nil || len(got.Items) != 3 {
			t.Errorf("entries = %s, want three rows with truncated coverage and no unread-only count", response.Body)
		}
		for _, entry := range got.Items {
			if entry.Path != nil && *entry.Path == "data" && entry.Subtree != nil &&
				entry.Subtree.AllocatedBytes != nil && *entry.Subtree.AllocatedBytes == 4096 {
				return
			}
		}
		t.Errorf("entries = %s, want data with 4096 allocated bytes", response.Body)
	})
	t.Run("pattern", func(t *testing.T) {
		response, err := record.client.GetPathPatternsWithResponse(ctx, id.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON200 == nil || response.JSON200.Coverage != apiv1.CoverageFull {
			t.Errorf("pattern = %s, want full coverage", response.Body)
		}
	})
	t.Run("zero or unknown boundaries", func(t *testing.T) {
		withoutMount = true
		defer func() { withoutMount = false }()
		for _, test := range []struct {
			name, unknownPath  string
			known, unknownKind bool
		}{
			{name: "known zero", known: true},
			{name: "unknown", unknownPath: "unknown/"},
			{name: "unknown kind", unknownKind: true},
		} {
			t.Run(test.name, func(t *testing.T) {
				unknownDevicePath = test.unknownPath
				unknownKind = test.unknownKind
				defer func() { unknownDevicePath, unknownKind = "", false }()

				// The fixture changes rows under one inventory ID. Use a fresh
				// service so each case reads its own rows instead of a cached level.
				testBackend := backend
				testBackend.Explore = teststorage.NewExplore(store, explore.Readers{
					Children: localfs.NewSource("test"),
					Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
					Buckets:  source,
					Usages:   source,
				}, nil)

				handler := wiredRecord{handler: NewAPIHandler(testBackend)}
				operations := []string{"entries"}
				if !test.unknownKind {
					operations = append(operations, "usage")
				}
				for _, operation := range operations {
					t.Run(operation, func(t *testing.T) {
						status, body := handler.call(t, "GET", "/api/v1/storage/"+id.String()+"/"+operation, "")
						if status != 200 {
							t.Fatalf("status = %d, body = %v", status, body)
						}
						if operation == "entries" {
							body = body["listing"].(map[string]any)
						}
						count, present := body["nested_mount_count"]
						if test.known && (!present || count != float64(0)) {
							t.Errorf("nested_mount_count = %v (present: %t), want JSON zero", count, present)
						}
						if !test.known && present {
							t.Errorf("nested_mount_count = %v, want omitted field", count)
						}
					})
				}
			})
		}
	})
	unknownRoot := listingWithRootAllocation(t, root, nil)
	knownRoot := listingWithRootAllocation(t, root, new(int64(0)))
	onlineChecks = false
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}

	t.Run("usage", func(t *testing.T) {
		filesystem, err := backend.Store.GetFilesystemByID(ctx, id.Payload)
		if err != nil {
			t.Fatal(err)
		}
		result, _, err := source.FilesystemUsage(ctx, filesystem, explore.StorageUsageRequest{
			ID: id, Usage: usage.Request{FilesystemMeasures: true, Components: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		total := result.Scoped.Allocation.Bytes
		if total != wantRootTotal || total != wantAllocated {
			t.Errorf("root usage report total = %d allocated bytes, want %d by the listing's root facts and %d by the live root's", total, wantRootTotal, wantAllocated)
		}

		response, err := record.client.GetUsageWithResponse(ctx, id.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := response.JSON200
		if got == nil {
			t.Fatalf("root usage report = %s", response.Body)
		}
		if got.Coverage != apiv1.CoverageFull || len(got.Children) != 2 || got.NestedMountCount == nil || *got.NestedMountCount != 1 {
			t.Fatalf("root usage report = %s, want full coverage with one boundary in the scope", response.Body)
		}
		child := got.Children[1]
		t.Logf("root usage report coverage=%s subtree=%s mount=%s", got.Coverage, asJSON(t, got.Subtree), asJSON(t, child))
		if child.Issue == nil || *child.Issue != apiv1.EntryIssueNestedMount ||
			child.Subtree.AllocatedBytes == nil || *child.Subtree.AllocatedBytes != 0 {
			t.Errorf("root usage report child = %s, want nested_mount with 0 allocated bytes", asJSON(t, child))
		}
	})
	t.Run("usage report analysis with unknown sibling device", func(t *testing.T) {
		unknownDevicePath = "unknown/"
		defer func() { unknownDevicePath = "" }()

		response, err := record.client.GetUsageWithResponse(ctx, id.String(), &apiv1.GetUsageParams{Include: &everyPart})
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON200 == nil {
			t.Fatalf("analysis = %s", response.Body)
		}
		got := response.JSON200
		for _, child := range got.Children {
			if child.Path != nil && *child.Path == "unknown" && child.Issue != nil && *child.Issue == apiv1.EntryIssueEntryError {
				if got.Coverage != apiv1.CoverageTruncated {
					t.Errorf("analysis coverage = %s beside the unknown sibling's %s, want truncated", got.Coverage, *child.Issue)
				}
				return
			}
		}
		t.Errorf("analysis children = %s, want unknown sibling with entry_error", asJSON(t, got.Children))
	})
	t.Run("group", func(t *testing.T) {
		handler := wiredRecord{handler: NewAPIHandler(backend)}
		status, body := handler.call(t, "POST", "/api/v1/paths/query", fmt.Sprintf(
			`{"include":["groups"],"group_by":["team"],"filter":{"storage_ids":[%q],"query":"direct:team:test"}}`, id.String()))
		if status != 200 {
			t.Fatalf("group query = %d %v", status, body)
		}
		group := body["groups"].(map[string]any)["team"].(map[string]any)
		values := group["values"].([]any)
		if len(values) != 1 {
			t.Fatalf("mount group = %v, want one value", values)
		}
		value := values[0].(map[string]any)
		if value["allocated_bytes"] != float64(0) || value["truncated_count"] != float64(0) {
			t.Errorf("mount group = %v, want 0 allocated bytes and 0 truncated paths", values)
		}
	})
	t.Run("du of the listed root", func(t *testing.T) {
		connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			return record.client, func() error { return nil }, nil
		}
		var out, diagnostic bytes.Buffer
		cmd := cli.New(connect, connect, &out, &diagnostic, cli.BuildInfo{}, cli.Runners{})
		exit := cli.Run(ctx, cmd, []string{"du", id.String() + ":", "-d", "0"})

		const mountNote = "note: 1 folder here is on another disk and is not counted"
		const rootNote = " has no recorded space on disk and is not in ON DISK"
		got := strings.TrimSpace(diagnostic.String())
		matches := got == mountNote
		if liveRootFacts.AllocatedBytes == nil {
			matches = strings.HasPrefix(got, "note: 1 entry under ") && strings.HasSuffix(got, rootNote+"\n"+mountNote)
		}

		t.Logf("depth-zero du: %s", diagnostic.String())
		if exit != 0 || !matches {
			t.Errorf("depth-zero du = exit %d, stderr %q, want mount note and a root note only if allocation is unknown", exit, got)
		}
	})
	t.Run("uncertain boundary", func(t *testing.T) {
		deviceEvidence = false
		filesystem, err := backend.Store.GetFilesystemByID(ctx, id.Payload)
		if err != nil {
			t.Fatal(err)
		}
		result, _, err := source.FilesystemUsage(ctx, filesystem, explore.StorageUsageRequest{
			ID: id, Usage: usage.Request{FilesystemMeasures: true, Components: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Scoped.Allocation.Bytes != wantRootTotal || result.Scoped.Allocation.Bytes != wantAllocated || !result.UncertainBoundary {
			t.Errorf("uncertain boundary allocation = %+v, uncertain = %t, want %d measured bytes by the listing's root facts, %d by the live root's, and uncertain coverage", result.Scoped.Allocation, result.UncertainBoundary, wantRootTotal, wantAllocated)
		}
		response, err := record.client.GetUsageWithResponse(ctx, id.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if response.JSON200 == nil || response.JSON200.Coverage != apiv1.CoverageTruncated || response.JSON200.NestedMountCount != nil {
			t.Errorf("uncertain boundary usage report = %s, want truncated coverage", response.Body)
		}
	})
	t.Run("du", func(t *testing.T) {
		deviceEvidence = true
		connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			return record.client, func() error { return nil }, nil
		}
		const mountNote = "note: 1 folder here is on another disk and is not counted"
		const incomplete = "warning: the listing is not complete"
		for _, test := range []struct {
			name, dataset string
			unknown       bool
		}{
			{name: "missing allocation", dataset: unknownRoot, unknown: true},
			{name: "known zero allocation", dataset: knownRoot},
		} {
			t.Run(test.name, func(t *testing.T) {
				if err := record.importInUse(ctx, id.String(), test.dataset); err != nil {
					t.Fatal(err)
				}
				var out, diagnostic bytes.Buffer
				cmd := cli.New(connect, connect, &out, &diagnostic, cli.BuildInfo{}, cli.Runners{})
				exit := cli.Run(ctx, cmd, []string{"du", id.String() + ":", "-d", "0"})
				got := strings.TrimSpace(diagnostic.String())
				want := mountNote + "\n" + incomplete
				matches := got == want
				if test.unknown {
					want = " has no recorded space on disk and is not in ON DISK\n" + want
					matches = strings.HasPrefix(got, "note: 1 entry under ") && strings.HasSuffix(got, want)
				}
				if exit != 0 || !matches {
					t.Errorf("depth-zero du = exit %d, stderr %q, want exit 0 and %q", exit, got, want)
				}
			})
		}

		var out, diagnostic bytes.Buffer
		cmd := cli.New(connect, connect, &out, &diagnostic, cli.BuildInfo{}, cli.Runners{})
		exit := cli.Run(ctx, cmd, []string{"du", id.String() + ":mount", "-d", "0"})
		if exit != 1 || out.Len() != 0 || !strings.Contains(diagnostic.String(), "is on another disk\n  to add that disk: varve storage add ") {
			t.Errorf("du mount = exit %d, stdout %q, stderr %q, want refusal with storage add step", exit, out.String(), diagnostic.String())
		}
	})
}

// TestMachineUsageRetainsNestedMountCount keeps a verified boundary in
// the only Filesystem's inventory, deeper than the usage report's shown rows.
func TestMachineUsageRetainsNestedMountCount(t *testing.T) {
	ctx := t.Context()
	record := openV1Record(t)
	disk, root := record.inventoryFilesystem(t)
	device := swathRootDevice(t, root)
	if device == nil {
		t.Skip("test filesystem has no device identity")
	}
	if err := os.MkdirAll(filepath.Join(root, "mnt", "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	record.listInventory(t, disk.ID)

	parent := dirRow("mnt/")
	parent.Device = device
	mount := dirRow("mnt/data/")
	mount.Device = new(*device ^ 1)
	backend := record.backend
	source := newListingReads(record.store, "")
	t.Cleanup(func() {
		if err := source.Close(); err != nil {
			t.Error(err)
		}
	})
	source.openInventory = func(*reader.Dataset) (swathsource.Inventory, error) {
		return mountTotalRows{listedRows{parent, mount}}, nil
	}
	backend.Explore = teststorage.NewExplore(record.store, explore.Readers{
		Children: localfs.NewSource("test"),
		Roots:    localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		Usages:   source,
	}, nil)
	record = v1Over(t, backend, record.home)
	machine := filesystemSettings(t, disk).MachineID

	t.Run("usage", func(t *testing.T) {
		response, err := record.client.GetMachineUsageWithResponse(ctx, machine, &apiv1.GetMachineUsageParams{Path: &root, Depth: new(0)})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine usage report = %v, %v", response, err)
		}
		if count := response.JSON200.NestedMountCount; count == nil || *count != 1 {
			t.Errorf("machine usage report want nested_mount_count = 1, got %s", response.Body)
		}
	})
	t.Run("analysis", func(t *testing.T) {
		response, err := record.client.GetMachineUsageWithResponse(ctx, machine, &apiv1.GetMachineUsageParams{Path: &root, Include: &everyPart})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("machine analysis = %v, %v", response, err)
		}
		if count := response.JSON200.NestedMountCount; count == nil || *count != 1 {
			t.Errorf("machine analysis usage report want nested_mount_count = 1, got %s", response.Body)
		}
	})
}
