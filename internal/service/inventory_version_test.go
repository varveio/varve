// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

type versionedRecord struct {
	swathtest.VersionedRecord
}

func newVersionedRecord(t *testing.T) versionedRecord {
	t.Helper()
	return newVersionedRecordWith(t, testOptions())
}

func newVersionedRecordWith(t *testing.T, options Options) versionedRecord {
	t.Helper()
	return versionedRecord{VersionedRecord: swathtest.NewVersionedRecord(t, openListerBackendWith(options))}
}

// versionReads is what each read of the selected inventory version answers.
type versionReads struct {
	entries    []string
	data, root storage.SummaryMeasure
	groupFiles any
	groupBytes any

	// pageFiles and pageBytes are the total the root's page of names gives
	// the folder data, and patternFiles and patternBytes what the file
	// patterns of data count.
	pageFiles, pageBytes       int64
	patternFiles, patternBytes int64
}

// reads reads the inventory in use every way an inventory is read: the
// entries of data in pages of one, the root's page of names with its
// folders' totals, the summaries of data and of the root, the file
// patterns of data, and the files grouped by tag.
func (record versionedRecord) reads(t *testing.T) versionReads {
	t.Helper()
	ctx := t.Context()
	service := record.Lister.Backend.Explore
	var reads versionReads
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.Lister.Backend}, record.ID, "data", 1) {
		reads.entries = append(reads.entries, entryKey(entry))
	}
	slices.Sort(reads.entries)
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.Lister.Backend}, record.ID, "", 10) {
		if entryKey(entry) == "data/" && entry.Subtree != nil && entry.Subtree.SizeBytes != nil {
			reads.pageFiles, reads.pageBytes = entry.Subtree.Files, *entry.Subtree.SizeBytes
		}
	}
	answer, err := service.PathPatterns(ctx, record.ID, "data", explore.PatternsRequest{})
	layouts := answer.Summary
	if err != nil {
		t.Fatalf("path patterns of data: %v", err)
	}
	reads.patternFiles, reads.patternBytes = layouts.Total.Count, layouts.Total.Length

	data, err := service.Summarize(ctx, record.ID, "data", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatalf("summarize data: %v", err)
	}
	root, err := service.Summarize(ctx, record.ID, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatalf("summarize the root: %v", err)
	}
	reads.data, reads.root = data.Subtree, root.Subtree
	reads.data.AllocatedBytes, reads.root.AllocatedBytes = nil, nil

	status, grouped := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", `{"include": ["groups"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.ID.String()+`"]}}`)
	if status != http.StatusOK {
		t.Fatalf("grouped find = %d %v", status, grouped)
	}
	values, _ := swathtest.At(grouped, "groups.team.values").([]any)
	for _, value := range values {
		if swathtest.At(value, "value") == "keep" {
			reads.groupFiles, reads.groupBytes = swathtest.At(value, "file_count"), swathtest.At(value, "size_bytes")
		}
	}

	return reads
}

// TestInventoryVersionIsReadEverywhere publishes a version of the
// inventory in use in which data/ was listed again after a.txt was removed
// and new.txt added. Every read answers the first version before, from an
// inventory the browser then holds open, and the new version's rows after;
// refreshes from the inventory in use and from it named by ID read the new
// version; the older inventory still reads its own rows.
func TestInventoryVersionIsReadEverywhere(t *testing.T) {
	record := newVersionedRecord(t)
	before := record.reads(t)
	if !slices.Equal(before.entries, []string{"data/a.txt", "data/sub/"}) || before.data.Files != 2 || before.data.SizeBytes != 5006 || before.root.Files != 4 || before.root.SizeBytes != 5023 || before.groupFiles != 2.0 || before.groupBytes != 5006.0 {
		t.Fatalf("first version reads %+v", before)
	}
	if before.pageFiles != 2 || before.pageBytes != 5006 || before.patternFiles != 2 || before.patternBytes != 5006 {
		t.Fatalf("first version: the root's page and the path patterns give data %+v, want 2 files of 5006 bytes each", before)
	}

	if err := os.Remove(filepath.Join(record.Work, "data", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(record.Work, "data", "spare.txt"), make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	initial := record.Handle(t)
	previousDigest := record.Version(t)
	if err := os.Rename(filepath.Join(record.Work, "data", "spare.txt"), filepath.Join(record.Work, "data", "new.txt")); err != nil {
		t.Fatal(err)
	}
	digest := record.Version(t)
	if handle := record.Handle(t); handle.ManifestSHA256 != digest {
		t.Fatalf("handle = %+v, want the version %s", handle, digest)
	}

	location := record.Handle(t).Location
	wantStored := retainedFixtureBytes(t, location, previousDigest, digest)
	for _, path := range []string{"unrelated.parquet", filepath.Join("manifests", "draft.json")} {
		if err := os.WriteFile(filepath.Join(location, path), []byte("unrelated"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	unrelatedManifest := filepath.Join(location, "manifests", strings.Repeat("0", 64)+".json")
	if err := os.WriteFile(unrelatedManifest, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	foreignManifest := filepath.Join(location, "manifests", strings.Repeat("1", 64)+".json")
	foreignLineage := strings.Repeat("2", 64)
	nestedExtension := strings.Repeat("[", 513) + "0" + strings.Repeat("]", 513)
	foreignJSON := `{"extensions":{"swath":{"initial_manifest_sha256":"` + foreignLineage + `"},"foreign":` + nestedExtension + `}}`
	if err := os.WriteFile(foreignManifest, []byte(foreignJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	duplicate, err := os.ReadFile(filepath.Join(location, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(location, "manifests", initial.ManifestSHA256+".json"), duplicate, 0o644); err != nil {
		t.Fatal(err)
	}

	after := record.reads(t)
	if !slices.Equal(after.entries, []string{"data/new.txt", "data/sub/"}) || after.data.Files != 2 || after.data.SizeBytes != 5100 || after.root.Files != 4 || after.root.SizeBytes != 5117 || after.groupFiles != 2.0 || after.groupBytes != 5100.0 {
		t.Fatalf("latest version reads %+v", after)
	}
	if after.pageFiles != 2 || after.pageBytes != 5100 || after.patternFiles != 2 || after.patternBytes != 5100 {
		t.Fatalf("latest version: the root's page and the path patterns give data %+v, want 2 files of 5100 bytes each", after)
	}
	// Stored bytes measure the inventory's retained files independently
	// of the figures read from its selected version.
	if stored := record.Lister.Inventory(t, record.Current)["stored_bytes"]; stored != float64(wantStored) {
		t.Fatalf("stored bytes = %v, want %d for all retained manifests and their listing files", stored, wantStored)
	}
	t.Run("exact swath namespace", func(t *testing.T) {
		ownedManifest := filepath.Join(location, "manifests", strings.Repeat("3", 64)+".json")
		ownedJSON := `{"extensions":{"swath":{"initial_manifest_sha256":"` + initial.ManifestSHA256 +
			`"},"SWATH":{"initial_manifest_sha256":"` + foreignLineage + `"},"foreign":` + nestedExtension + `}}`
		if err := os.WriteFile(ownedManifest, []byte(ownedJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(ownedManifest); err != nil {
				t.Error(err)
			}
		})

		// An over-limit owned manifest cannot be measured. Skipping it
		// would report the other retained files' bytes as a partial total.
		if stored, ok := record.Lister.Inventory(t, record.Current)["stored_bytes"]; ok {
			t.Fatalf("stored bytes = %v, want omitted for an over-limit owned manifest", stored)
		}
	})
	t.Run("foreign manifest nested 10001 deep", func(t *testing.T) {
		deepExtension := strings.Repeat("[", 10001) + "0" + strings.Repeat("]", 10001)
		deepJSON := strings.Replace(foreignJSON, nestedExtension, deepExtension, 1)
		if err := os.WriteFile(foreignManifest, []byte(deepJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		if stored := record.Lister.Inventory(t, record.Current)["stored_bytes"]; stored != float64(wantStored) {
			t.Fatalf("stored bytes = %v, want %d with a foreign manifest nested 10001 deep", stored, wantStored)
		}
		malformed := strings.Replace(deepJSON, "0]", "0,]", 1)
		if err := os.WriteFile(foreignManifest, []byte(malformed), 0o644); err != nil {
			t.Fatal(err)
		}
		if stored, ok := record.Lister.Inventory(t, record.Current)["stored_bytes"]; ok {
			t.Fatalf("stored bytes = %v, want omitted for a malformed deep manifest", stored)
		}
		if err := os.WriteFile(foreignManifest, []byte(deepJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if walked, committed := versionRows(t, record.Handle(t)); walked != committed {
		t.Fatalf("the version walks %d rows, its entries commit %d", walked, committed)
	}
	lookup, err := record.Lister.Backend.Explore.Summarize(t.Context(), record.ID, "data/new.txt", explore.UsageQuery{Depth: 0})
	if err != nil || lookup.Kind == nil || *lookup.Kind != explore.EntryKindFile {
		t.Fatalf("lookup data/new.txt = %+v, %v", lookup, err)
	}

	for name, body := range map[string]string{
		"in use":   `{"source": "inventory"}`,
		"named":    `{"inventory_id": "` + record.Current + `"}`,
		"in use 2": `{"source": "inventory", "expected_inventory_id": "` + record.Current + `"}`,
	} {
		status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path="+url.QueryEscape("data"), body)
		data := swathtest.At(answer, "registration.observation")
		if status != http.StatusOK || answer["updated_count"] != 1.0 || swathtest.At(data, "source") != "inventory" ||
			swathtest.At(data, "inventory_id") != record.Current || swathtest.At(data, "subtree.file_count") != 2.0 || swathtest.At(data, "subtree.size_bytes") != 5100.0 {
			t.Fatalf("refresh data from the inventory %s = %d %v", name, status, answer)
		}
	}

	if status, answer := record.Lister.Serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+record.Older+`"}`); status != http.StatusOK {
		t.Fatalf("put the older inventory in use = %d %v", status, answer)
	}
	if entries := listFilesystemInventory(t, &v1Record{backend: record.Lister.Backend}, record.ID, "data", 10); len(entries) != 2 || entryKey(entries[0]) != "data/a.txt" {
		t.Fatalf("older inventory entries = %+v, want its own rows", entries)
	}
}

// versionRows is how many rows a walk of the version handle names hands
// on, and how many its manifest's parts commit.
func versionRows(t *testing.T, handle storage.InventoryHandleRecord) (int64, int64) {
	t.Helper()
	dataset := swathtest.OpenSnapshot(t, handle.Location, handle.ManifestSHA256)
	inventory, err := swathsource.OpenInventory(dataset)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inventory.Close() }()

	var walked int64
	count := func(batch listing.WalkBatch) error {
		walked += int64(len(batch.Entries))
		return nil
	}
	if _, err := inventory.Walk(t.Context(), listing.WalkRequest{}, count); err != nil {
		t.Fatal(err)
	}
	var committed int64
	for _, part := range dataset.Metadata().Manifest.Parts {
		committed += part.Rows
	}
	return walked, committed
}

// retainedFixtureBytes sums the fixture's manifests and the Parquet
// files the fixture wrote, before any unrelated files are added.
func retainedFixtureBytes(t *testing.T, location string, digests ...string) int64 {
	t.Helper()
	files := []string{filepath.Join(location, "manifest.json")}
	for _, digest := range digests {
		files = append(files, swathtest.VersionFile(t, location, digest))
	}
	for file := range swathtest.FolderFiles(t, location) {
		if filepath.Ext(file) == ".parquet" {
			files = append(files, filepath.Join(location, file))
		}
	}

	total := int64(0)
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	return total
}

func runVersionCLI(t *testing.T, record versionedRecord, args ...string) (int, string, string) {
	t.Helper()
	client, err := apiclient.Local(NewAPIHandler(record.Lister.Backend))
	if err != nil {
		t.Fatal(err)
	}
	connect := func(context.Context, func(string)) (*apiv1.ClientWithResponses, func() error, error) {
		return client, func() error { return nil }, nil
	}
	var stdout, stderr bytes.Buffer
	command := cli.New(connect, connect, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
	code := cli.Run(t.Context(), command, args)
	return code, stdout.String(), stderr.String()
}

func TestFolderRefreshJSONNamesPublishedInventory(t *testing.T) {
	record := newVersionedRecord(t)
	before := record.Handle(t)
	if err := os.WriteFile(filepath.Join(record.Work, "data", "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runVersionCLI(t, record, "refresh", "work:data", "-o", "json")
	if code != 0 {
		t.Fatalf("refresh exited %d: %s", code, stderr)
	}
	published := record.Handle(t)
	if published.ManifestSHA256 == before.ManifestSHA256 {
		t.Fatal("refresh did not publish a new version")
	}
	id := extid.NewInventoryID(*published.InventoryID).String()

	var receipt map[string]any
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt["source"] != "live" || receipt["inventory_id"] != id || swathtest.At(receipt, "registration.observation.inventory_id") != id {
		t.Fatalf("refresh JSON source = %v, inventory_id = %v, registration.observation.inventory_id = %v, want live and %s in both IDs",
			receipt["source"], receipt["inventory_id"], swathtest.At(receipt, "registration.observation.inventory_id"), id)
	}
}

func TestManagedInventoryRefusesUnreadableManifest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}

	for _, version := range []string{"initial", "later"} {
		t.Run(version, func(t *testing.T) {
			record := newVersionedRecord(t)
			location := record.Handle(t).Location
			manifest := filepath.Join(location, "manifest.json")
			if version == "later" {
				manifest = swathtest.VersionFile(t, location, record.Version(t))
			}
			testtemp.Unreadable(t, manifest)

			status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/storage/work/entries", "")
			if status != http.StatusConflict || swathtest.At(answer, "error.code") != "INVENTORY_NOT_USABLE" ||
				swathtest.At(answer, "error.details.reason") != "unreadable" || swathtest.At(answer, "error.details.inventory_id") != record.Current ||
				swathtest.At(answer, "error.details.storage_id") != record.ID.String() {
				t.Fatalf("entries = %d %v, want 409 INVENTORY_NOT_USABLE with reason unreadable and inventory %s", status, answer, record.Current)
			}
			code, _, stderr := runVersionCLI(t, record, "ls", "work:data", "-o", "table")
			if code == 0 {
				t.Fatalf("ls exited %d with %q, want a refusal", code, stderr)
			}
			for _, recovery := range []string{"varve inventory create work", "varve storage edit work --no-inventory", "put its listing back where it was"} {
				if !strings.Contains(stderr, recovery) {
					t.Errorf("ls stderr = %q, want recovery step %q", stderr, recovery)
				}
			}
		})
	}
}

func TestReadRefreshUsesNewInventoryFigures(t *testing.T) {
	record := newVersionedRecord(t)
	run := func(args ...string) string {
		t.Helper()
		code, stdout, stderr := runVersionCLI(t, record, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("%v exited %d: %s", args, code, stderr)
		}
		return stdout
	}
	checkUsage := func(output string, files, size int64) apiv1.Measure {
		t.Helper()
		var report apiv1.PathUsage
		if err := json.Unmarshal([]byte(output), &report); err != nil {
			t.Fatal(err)
		}
		if report.InventoryID == nil || *report.InventoryID != record.Current ||
			report.Subtree.FileCount == nil || *report.Subtree.FileCount != files ||
			report.Subtree.SizeBytes == nil || *report.Subtree.SizeBytes != size {
			t.Fatalf("want %d files and %d bytes in inventory %s, got %s", files, size, record.Current, output)
		}
		return report.Subtree
	}

	target := "work:data"
	checkUsage(run("du", target, "-o", "json"), 2, 5006)
	if err := os.WriteFile(filepath.Join(record.Work, "data", "added.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkUsage(run("du", target, "-o", "json"), 2, 5006)
	flag := checkUsage(run("du", target, "--refresh", "-o", "json"), 3, 5009)
	run("refresh", target, "-o", "json")
	standalone := checkUsage(run("du", target, "-o", "json"), 3, 5009)
	if !reflect.DeepEqual(flag, standalone) {
		t.Fatalf("--refresh measure %+v differs from refresh then du %+v", flag, standalone)
	}

	if err := os.WriteFile(filepath.Join(record.Work, "data", "layout.txt"), []byte("layout"), 0o644); err != nil {
		t.Fatal(err)
	}
	var summary apiv1.PathPatterns
	output := run("patterns", target, "--refresh", "-o", "json")
	if err := json.Unmarshal([]byte(output), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.InventoryID == nil || *summary.InventoryID != record.Current ||
		summary.Subtree.FileCount == nil || *summary.Subtree.FileCount != 4 ||
		summary.Subtree.SizeBytes == nil || *summary.Subtree.SizeBytes != 5015 {
		t.Fatalf("want summary of 4 files and 5015 bytes in %s, got %s", record.Current, output)
	}

	if err := os.WriteFile(filepath.Join(record.Work, "data", "visible.txt"), []byte("listed"), 0o644); err != nil {
		t.Fatal(err)
	}
	var page apiv1.EntryPage
	output = run("ls", target, "--refresh", "-o", "json")
	if err := json.Unmarshal([]byte(output), &page); err != nil {
		t.Fatal(err)
	}
	if page.Listing.Source != apiv1.SourceInventory || page.Listing.InventoryID == nil || *page.Listing.InventoryID != record.Current ||
		!slices.ContainsFunc(page.Items, func(entry apiv1.Entry) bool { return entry.DisplayName == "visible.txt" }) {
		t.Fatalf("want visible.txt in inventory %s, got %s", record.Current, output)
	}

	t.Log("disk change: 2 files / 5,006 B before, 3 files / 5,009 B after both refresh forms")
}

func TestReadRefreshRefusesIncompleteWalk(t *testing.T) {
	record := newVersionedRecord(t)
	target := "work:data"
	before := record.Handle(t)
	code, observation, stderr := runVersionCLI(t, record, "show", target, "-o", "json")
	if code != 0 {
		t.Fatalf("show before incomplete refresh: %d, %s", code, stderr)
	}

	testtemp.Unreadable(t, filepath.Join(record.Work, "data", "sub"))
	code, stdout, stderr := runVersionCLI(t, record, "du", target, "--refresh")
	if code != 1 || stdout != "" || !strings.HasSuffix(stderr, "to read it live: varve du --live work:data\n") {
		t.Fatalf("incomplete walk: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if after := record.Handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("incomplete walk published manifest %s, want to keep %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if code, stdout, stderr := runVersionCLI(t, record, "show", target, "-o", "json"); code != 0 || stdout != observation {
		t.Fatalf("observation changed after incomplete refresh: %d, %s\n%s", code, stderr, stdout)
	}
}

// refreshOptions shape one refresh: refuse, when set, is the record's
// answer to the version offered, which is then not published, as a refresh
// stopped before its transaction is.
type refreshOptions struct {
	request storage.PathRefreshRequest
	refuse  error

	// paths, when set, is the service the refresher asks in place of the
	// record's.
	paths storage.RefreshSupport
}

// refreshInto refreshes path in the storage id of lister through a
// Refresher over the record, with a resolver built as the composition
// builds it (listingread.Reads.Resolver). It fails the test on an error
// unless options refuse the version.
func refreshInto(t *testing.T, lister *swathtest.ListerRecord, id extid.StorageID, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	var log strings.Builder
	reads := listingread.New(lister.Store, listingread.Options{Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	t.Cleanup(func() { _ = reads.Close() })

	var paths storage.RefreshSupport = lister.Backend.Service
	if options.paths != nil {
		paths = options.paths
	}
	return swathtest.RefreshInto(t, currentKeeping{RefreshRepository: lister.Store}, reads.Resolver("test"), paths, id, path, options.request, options.refuse, &log)
}

// refreshInto is refreshInto of path in the record's Filesystem.
func (record versionedRecord) refreshInto(t *testing.T, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	return refreshInto(t, record.Lister, record.ID, path, options)
}

// settledFromSaved is, for each path above the read that update prepared,
// whether its figure was settled from its saved one (true) or measured
// again (false).
func settledFromSaved(update storage.InventoryVersionUpdate) map[string]bool {
	settled := make(map[string]bool, len(update.Ancestors))
	for _, ancestor := range update.Ancestors {
		settled[ancestor.Path] = ancestor.FromSaved
	}
	return settled
}

// TestRemovingARefreshedInventoryRemovesItsVersions refreshes data into
// the inventory in use, as a new version of it, and then removes that
// inventory each way one goes: deleted once another is in use, dropped by
// the retention of a later listing, and with its storage. Nothing is left
// of it: neither a file beside its folder nor the folder.
func TestRemovingARefreshedInventoryRemovesItsVersions(t *testing.T) {
	removals := map[string]func(t *testing.T, record versionedRecord, id string){
		"deleteInventory": func(t *testing.T, record versionedRecord, id string) {
			record.List(t)
			if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/inventories/"+id, ""); status != http.StatusOK {
				t.Fatalf("deleteInventory = %d %v", status, answer)
			}
		},
		"retention": func(t *testing.T, record versionedRecord, id string) {
			record.List(t)
			record.List(t)
			record.Lister.CloseLister(t)
			if status, answer := record.Lister.Serve(http.MethodGet, "/api/v1/inventories/"+id, ""); status != http.StatusNotFound {
				t.Fatalf("getInventory after two later listings = %d %v, want it dropped", status, answer)
			}
		},
		"deleteStorage": func(t *testing.T, record versionedRecord, id string) {
			if status, answer := record.Lister.Serve(http.MethodDelete, "/api/v1/storage/work?force=true", ""); status != http.StatusOK {
				t.Fatalf("deleteStorage = %d %v", status, answer)
			}
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			record := newVersionedRecord(t)
			listed := record.Handle(t)
			record.Write(t, "data/new.txt", 3)
			record.Refresh(t, "data", storage.PathRefreshRequest{})
			if versioned := record.Handle(t); versioned.ManifestSHA256 == listed.ManifestSHA256 {
				t.Fatalf("the refresh of data wrote no version: %+v", versioned)
			}

			remove(t, record, record.Current)

			if _, err := os.Lstat(listed.Location); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the inventory's folder after %s: %v, want it gone", name, err)
			}
			storageFolder := filepath.Dir(listed.Location)
			if left := swathtest.FilesOf(swathtest.FilesUnder(t, record.Lister.InventoriesDirectory()), record.Current); len(left) != 0 {
				t.Fatalf("files of the inventory after %s: %q, want none", name, left)
			}
			if name == "deleteStorage" {
				if _, err := os.Lstat(storageFolder); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("the storage's folder after deleteStorage: %v, want it gone", err)
				}
			}
			if id := extid.NewInventoryID(*listed.InventoryID).String(); id != record.Current {
				t.Fatalf("the inventory refreshed is %s, want %s", id, record.Current)
			}
		})
	}
}
