// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
)

// versionedRecord is a record whose Filesystem work holds README (7
// bytes), data/a.txt (6 bytes), data/sub/b.bin (5000 bytes) and
// other/c.txt (10 bytes), so that a version of data/ cuts the listing's
// part in two, with
// data registered, tagged team=keep, before two managed listings of the
// whole Filesystem: older, then current, which is in use.
type versionedRecord struct {
	lister  *listerRecord
	id      extid.StorageID
	work    string
	older   string
	current string
}

func newVersionedRecord(t *testing.T) versionedRecord {
	t.Helper()
	work := t.TempDir()
	for name, size := range map[string]int{"README": 7, "data/a.txt": 6, "data/sub/b.bin": 5000, "other/c.txt": 10} {
		path := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	record := versionedRecord{lister: openListerRecord(t, Home(t.TempDir()), work), work: work}
	_, described := record.lister.serve(http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	record.id = id
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/work/paths", `{"path": "data", "tags": {"team": "keep"}, "refresh": false}`); status != http.StatusCreated {
		t.Fatalf("register data = %d %v", status, answer)
	}

	record.older = record.list(t)
	record.current = record.list(t)
	if handle := record.handle(t); !handle.Managed || extid.NewInventoryID(*handle.InventoryID).String() != record.current {
		t.Fatalf("handle = %+v, want the managed listing %s", handle, record.current)
	}
	return record
}

// list makes a managed listing of the whole Filesystem, which completes in
// use, and answers its ID.
func (record versionedRecord) list(t *testing.T) string {
	t.Helper()
	status, answer := record.lister.create(t, "")
	if status != http.StatusCreated {
		t.Fatalf("createInventory = %d %v", status, answer)
	}
	id := at(answer, "inventory.id").(string)
	if ended := record.lister.waitFor(t, id, "completed", "failed", "interrupted", "canceled"); ended["status"] != "completed" {
		t.Fatalf("listing = %v", ended)
	}
	return id
}

func (record versionedRecord) handle(t *testing.T) storage.InventoryHandleRecord {
	t.Helper()
	handle, attached, err := record.lister.store.GetInventoryHandle(t.Context(), record.id)
	if err != nil || !attached {
		t.Fatalf("handle = %v, %v", attached, err)
	}
	return handle
}

// version writes and publishes a version of the inventory in use in which
// data/ is listed again as it is now, and answers its digest. Its totals
// are four files of 5117 bytes. Stamp the fixture observation at the
// listing end so a refresh from the inventory can replace it.
func (record versionedRecord) version(t *testing.T) string {
	t.Helper()
	handle := record.handle(t)
	if handle.ListingFinishedAt == nil {
		t.Fatal("inventory in use has no listing finish time")
	}

	version := writeInventoryVersion(t, handle.Location, handle.ManifestSHA256, record.work, "data/")
	files, bytes := int64(4), int64(5117)
	totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
	publishInventoryVersion(t, record.lister.store, record.id, *handle.InventoryID, handle.ManifestSHA256, version.ManifestSHA256, totals, storage.InventoryCoverageFull, "data", *handle.ListingFinishedAt, version.PublishedAt)
	return version.ManifestSHA256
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
	service := record.lister.backend.Explore
	var reads versionReads
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "data", 1) {
		reads.entries = append(reads.entries, entryKey(entry))
	}
	slices.Sort(reads.entries)
	for _, entry := range listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "", 10) {
		if entryKey(entry) == "data/" && entry.Subtree != nil && entry.Subtree.SizeBytes != nil {
			reads.pageFiles, reads.pageBytes = entry.Subtree.Files, *entry.Subtree.SizeBytes
		}
	}
	answer, err := service.PathPatterns(ctx, record.id, "data", explore.PatternsRequest{})
	layouts := answer.Summary
	if err != nil {
		t.Fatalf("path patterns of data: %v", err)
	}
	reads.patternFiles, reads.patternBytes = layouts.Total.Count, layouts.Total.Length

	data, err := service.Summarize(ctx, record.id, "data", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatalf("summarize data: %v", err)
	}
	root, err := service.Summarize(ctx, record.id, "", explore.UsageQuery{Depth: 1})
	if err != nil {
		t.Fatalf("summarize the root: %v", err)
	}
	reads.data, reads.root = data.Subtree, root.Subtree
	reads.data.AllocatedBytes, reads.root.AllocatedBytes = nil, nil

	status, grouped := record.lister.serve(http.MethodPost, "/api/v1/paths/query", `{"include": ["groups"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.id.String()+`"]}}`)
	if status != http.StatusOK {
		t.Fatalf("grouped find = %d %v", status, grouped)
	}
	values, _ := at(grouped, "groups.team.values").([]any)
	for _, value := range values {
		if at(value, "value") == "keep" {
			reads.groupFiles, reads.groupBytes = at(value, "file_count"), at(value, "size_bytes")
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

	if err := os.Remove(filepath.Join(record.work, "data", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(record.work, "data", "spare.txt"), make([]byte, 100), 0o644); err != nil {
		t.Fatal(err)
	}
	initial := record.handle(t)
	previousDigest := record.version(t)
	if err := os.Rename(filepath.Join(record.work, "data", "spare.txt"), filepath.Join(record.work, "data", "new.txt")); err != nil {
		t.Fatal(err)
	}
	digest := record.version(t)
	if handle := record.handle(t); handle.ManifestSHA256 != digest {
		t.Fatalf("handle = %+v, want the version %s", handle, digest)
	}

	location := record.handle(t).Location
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
	if stored := record.lister.inventory(t, record.current)["stored_bytes"]; stored != float64(wantStored) {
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
		if stored, ok := record.lister.inventory(t, record.current)["stored_bytes"]; ok {
			t.Fatalf("stored bytes = %v, want omitted for an over-limit owned manifest", stored)
		}
	})
	t.Run("foreign manifest nested 10001 deep", func(t *testing.T) {
		deepExtension := strings.Repeat("[", 10001) + "0" + strings.Repeat("]", 10001)
		deepJSON := strings.Replace(foreignJSON, nestedExtension, deepExtension, 1)
		if err := os.WriteFile(foreignManifest, []byte(deepJSON), 0o644); err != nil {
			t.Fatal(err)
		}
		if stored := record.lister.inventory(t, record.current)["stored_bytes"]; stored != float64(wantStored) {
			t.Fatalf("stored bytes = %v, want %d with a foreign manifest nested 10001 deep", stored, wantStored)
		}
		malformed := strings.Replace(deepJSON, "0]", "0,]", 1)
		if err := os.WriteFile(foreignManifest, []byte(malformed), 0o644); err != nil {
			t.Fatal(err)
		}
		if stored, ok := record.lister.inventory(t, record.current)["stored_bytes"]; ok {
			t.Fatalf("stored bytes = %v, want omitted for a malformed deep manifest", stored)
		}
		if err := os.WriteFile(foreignManifest, []byte(deepJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	if walked, committed := versionRows(t, record.handle(t)); walked != committed {
		t.Fatalf("the version walks %d rows, its entries commit %d", walked, committed)
	}
	lookup, err := record.lister.backend.Explore.Summarize(t.Context(), record.id, "data/new.txt", explore.UsageQuery{Depth: 0})
	if err != nil || lookup.Kind == nil || *lookup.Kind != explore.EntryKindFile {
		t.Fatalf("lookup data/new.txt = %+v, %v", lookup, err)
	}

	for name, body := range map[string]string{
		"in use":   `{"source": "inventory"}`,
		"named":    `{"inventory_id": "` + record.current + `"}`,
		"in use 2": `{"source": "inventory", "expected_inventory_id": "` + record.current + `"}`,
	} {
		status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/work/path/refresh?path="+url.QueryEscape("data"), body)
		data := at(answer, "registration.observation")
		if status != http.StatusOK || answer["updated_count"] != 1.0 || at(data, "source") != "inventory" ||
			at(data, "inventory_id") != record.current || at(data, "subtree.file_count") != 2.0 || at(data, "subtree.size_bytes") != 5100.0 {
			t.Fatalf("refresh data from the inventory %s = %d %v", name, status, answer)
		}
	}

	if status, answer := record.lister.serve(http.MethodPatch, "/api/v1/storage/work", `{"inventory_id": "`+record.older+`"}`); status != http.StatusOK {
		t.Fatalf("put the older inventory in use = %d %v", status, answer)
	}
	if entries := listFilesystemInventory(t, &v1Record{backend: record.lister.backend}, record.id, "data", 10); len(entries) != 2 || entryKey(entries[0]) != "data/a.txt" {
		t.Fatalf("older inventory entries = %+v, want its own rows", entries)
	}
}

// versionRows is how many rows a walk of the version handle names hands
// on, and how many its manifest's parts commit.
func versionRows(t *testing.T, handle storage.InventoryHandleRecord) (int64, int64) {
	t.Helper()
	dataset := openSnapshot(t, handle.Location, handle.ManifestSHA256)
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
		files = append(files, versionFile(t, location, digest))
	}
	for file := range folderFiles(t, location) {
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
	client, err := apiclient.Local(NewAPIHandler(record.lister.backend))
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
	before := record.handle(t)
	if err := os.WriteFile(filepath.Join(record.work, "data", "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runVersionCLI(t, record, "refresh", "work:data", "-o", "json")
	if code != 0 {
		t.Fatalf("refresh exited %d: %s", code, stderr)
	}
	published := record.handle(t)
	if published.ManifestSHA256 == before.ManifestSHA256 {
		t.Fatal("refresh did not publish a new version")
	}
	id := extid.NewInventoryID(*published.InventoryID).String()

	var receipt map[string]any
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt["source"] != "live" || receipt["inventory_id"] != id || at(receipt, "registration.observation.inventory_id") != id {
		t.Fatalf("refresh JSON source = %v, inventory_id = %v, registration.observation.inventory_id = %v, want live and %s in both IDs",
			receipt["source"], receipt["inventory_id"], at(receipt, "registration.observation.inventory_id"), id)
	}
}

func TestManagedInventoryRefusesUnreadableManifest(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod 000 does not deny root")
	}

	for _, version := range []string{"initial", "later"} {
		t.Run(version, func(t *testing.T) {
			record := newVersionedRecord(t)
			location := record.handle(t).Location
			manifest := filepath.Join(location, "manifest.json")
			if version == "later" {
				manifest = versionFile(t, location, record.version(t))
			}
			testtemp.Unreadable(t, manifest)

			status, answer := record.lister.serve(http.MethodGet, "/api/v1/storage/work/entries", "")
			if status != http.StatusConflict || at(answer, "error.code") != "INVENTORY_NOT_USABLE" ||
				at(answer, "error.details.reason") != "unreadable" || at(answer, "error.details.inventory_id") != record.current ||
				at(answer, "error.details.storage_id") != record.id.String() {
				t.Fatalf("entries = %d %v, want 409 INVENTORY_NOT_USABLE with reason unreadable and inventory %s", status, answer, record.current)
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

// TestInventoryVersionRefusesAnotherManifest refuses the inventory in use
// when the file that should be its version, manifest.json before any
// version and the version's own manifest after, holds other bytes.
func TestInventoryVersionRefusesAnotherManifest(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.handle(t).Location
	versioned := newVersionedRecord(t)
	digest := versioned.version(t)

	for name, test := range map[string]struct {
		record versionedRecord
		file   string
	}{
		"manifest.json":   {record, filepath.Join(location, "manifest.json")},
		"a later version": {versioned, versionFile(t, versioned.handle(t).Location, digest)},
	} {
		t.Run(name, func(t *testing.T) {
			appendByte(t, test.file)
			handle := test.record.handle(t)
			if _, err := openRecordedDataset(t.Context(), handle, nil, datasetReads{}); !errors.Is(err, errRefusedInventory) {
				t.Fatalf("open = %v, want a refusal", err)
			}
			binding, err := test.record.lister.store.InventoryAttachmentBinding(t.Context(), test.record.id)
			if err != nil {
				t.Fatal(err)
			}
			resolver := newRefreshObserverResolver("1", newInventoryBrowser(test.record.lister.store), resolverOptions{})
			_, err = resolver.ResolveInventory(t.Context(), test.record.id, binding, handle)
			assertRefusedHandleCause(t, err, "not the attached dataset")
		})
	}
}

func appendByte(t *testing.T, name string) {
	t.Helper()
	file, err := os.OpenFile(name, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(" "); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestInventoryVersionReadAfterItsManifestWasRemoved reads the handle at
// one version, then the record moves to a later one and the read version's
// manifest is removed before the inventory is opened: the browser reads
// the handle again once and leases the later version, and a refresh that
// read the old handle reads the record again.
func TestInventoryVersionReadAfterItsManifestWasRemoved(t *testing.T) {
	record := newVersionedRecord(t)
	record.version(t)
	read := record.handle(t)

	later := record.version(t)
	if err := os.Remove(versionFile(t, read.Location, read.ManifestSHA256)); err != nil {
		t.Fatal(err)
	}

	store := record.lister.store
	binding, err := store.InventoryAttachmentBinding(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(store)
	t.Cleanup(func() { _ = browser.Close() })
	lease, err := browser.acquire(t.Context(), source, record.id, read)
	if err != nil {
		t.Fatalf("acquire at the removed version: %v", err)
	}
	defer lease.release()
	if lease.handle.ManifestSHA256 != later || manifestSHA256(lease.listing.dataset.Metadata()) != later {
		t.Fatalf("leased %s, want the later version %s", lease.handle.ManifestSHA256, later)
	}

	resolver := newRefreshObserverResolver("1", newInventoryBrowser(store), resolverOptions{})
	if _, err := resolver.ResolveInventory(t.Context(), record.id, binding, read); !errors.Is(err, storage.ErrInventoryVersionChanged) {
		t.Fatalf("refresh from the removed version = %v, want the version changed", err)
	}
}

// reopened opens the inventory in use of record as a read opens it
// (reopenSwathListing), and closes it.
func (record versionedRecord) reopened(t *testing.T) error {
	t.Helper()
	binding, err := record.lister.store.InventoryAttachmentBinding(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}

	listing, err := reopenSwathListing(t.Context(), record.handle(t), source, nil, datasetReads{})
	if err == nil {
		_ = listing.Close()
	}
	return err
}

// TestInventoryVersionChecksAFileWhenAReadTouchesIt: a listing that has
// only its manifest.json has every part checked at each opening, so a
// damaged part refuses it there. A version a refresh wrote is opened by
// its manifest alone: a file of it damaged afterwards does not refuse the
// opening, and the read that touches the file fails.
func TestInventoryVersionChecksAFileWhenAReadTouchesIt(t *testing.T) {
	t.Run("a listing as first written", func(t *testing.T) {
		record := newVersionedRecord(t)
		for file := range record.files(t) {
			if filepath.Ext(file) == ".parquet" {
				if err := os.Truncate(filepath.Join(record.handle(t).Location, file), 16); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := record.reopened(t); err == nil {
			t.Fatal("the listing opened with a damaged part, want it refused")
		}
	})

	t.Run("a version a refresh wrote", func(t *testing.T) {
		record := newVersionedRecord(t)
		before := record.files(t)
		record.version(t)

		var patch string
		written, _ := added(before, record.files(t))
		for _, file := range written {
			if filepath.Ext(file) == ".parquet" {
				patch = filepath.Join(record.handle(t).Location, file)
			}
		}
		if patch == "" {
			t.Fatalf("the version wrote no file of rows: %v", written)
		}
		if err := os.Truncate(patch, 16); err != nil {
			t.Fatal(err)
		}

		if err := record.reopened(t); err != nil {
			t.Fatalf("the version's opening = %v, want it to read the manifest alone", err)
		}
		if data, err := record.lister.backend.Explore.Summarize(t.Context(), record.id, "data", explore.UsageQuery{Depth: 1}); err == nil {
			t.Fatalf("summarize data from the damaged file = %+v, want an error", data.Subtree)
		}
	})
}

// TestExternalInventoryHasNoVersions puts an imported listing in use and
// has swath write a later version of it beside its manifest.json: a handle
// that names that version is refused as one whose manifest changed, since
// an inventory that is not Varve's own is read at its manifest.json alone.
func TestExternalInventoryHasNoVersions(t *testing.T) {
	wired, inventory, root := inventoryInUseRecord(t, "dir")
	if status, answer := wired.patchStorage(t, "work", `{"inventory_id": "`+inventory+`"}`); status != http.StatusOK {
		t.Fatalf("updateStorage = %d %v", status, answer)
	}
	_, described := wired.call(t, http.MethodGet, "/api/v1/storage/work", "")
	id, err := extid.ParseStorageID(described["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	handle, _, err := wired.store.GetInventoryHandle(context.Background(), id)
	if err != nil || handle.Managed {
		t.Fatalf("handle = %+v, %v, want an external one", handle, err)
	}
	if _, err := wired.backend.Explore.ListEntries(t.Context(), id, "", explore.EntriesRequest{Limit: 10}); err != nil {
		t.Fatalf("entries of the external inventory: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}

	later := writeInventoryVersion(t, handle.Location, handle.ManifestSHA256, root, "dir/")
	handle.ManifestSHA256, handle.PublishedAt = later.ManifestSHA256, later.PublishedAt
	if _, err := openRecordedDataset(t.Context(), handle, nil, datasetReads{}); !errors.Is(err, errRefusedInventory) {
		t.Fatalf("open = %v, want a refusal", err)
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
		if report.InventoryID == nil || *report.InventoryID != record.current ||
			report.Subtree.FileCount == nil || *report.Subtree.FileCount != files ||
			report.Subtree.SizeBytes == nil || *report.Subtree.SizeBytes != size {
			t.Fatalf("want %d files and %d bytes in inventory %s, got %s", files, size, record.current, output)
		}
		return report.Subtree
	}

	target := "work:data"
	checkUsage(run("du", target, "-o", "json"), 2, 5006)
	if err := os.WriteFile(filepath.Join(record.work, "data", "added.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	checkUsage(run("du", target, "-o", "json"), 2, 5006)
	flag := checkUsage(run("du", target, "--refresh", "-o", "json"), 3, 5009)
	run("refresh", target, "-o", "json")
	standalone := checkUsage(run("du", target, "-o", "json"), 3, 5009)
	if !reflect.DeepEqual(flag, standalone) {
		t.Fatalf("--refresh measure %+v differs from refresh then du %+v", flag, standalone)
	}

	if err := os.WriteFile(filepath.Join(record.work, "data", "layout.txt"), []byte("layout"), 0o644); err != nil {
		t.Fatal(err)
	}
	var summary apiv1.PathPatterns
	output := run("summary", target, "--refresh", "-o", "json")
	if err := json.Unmarshal([]byte(output), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.InventoryID == nil || *summary.InventoryID != record.current ||
		summary.Subtree.FileCount == nil || *summary.Subtree.FileCount != 4 ||
		summary.Subtree.SizeBytes == nil || *summary.Subtree.SizeBytes != 5015 {
		t.Fatalf("want summary of 4 files and 5015 bytes in %s, got %s", record.current, output)
	}

	if err := os.WriteFile(filepath.Join(record.work, "data", "visible.txt"), []byte("listed"), 0o644); err != nil {
		t.Fatal(err)
	}
	var page apiv1.EntryPage
	output = run("ls", target, "--refresh", "-o", "json")
	if err := json.Unmarshal([]byte(output), &page); err != nil {
		t.Fatal(err)
	}
	if page.Listing.Source != apiv1.SourceInventory || page.Listing.InventoryID == nil || *page.Listing.InventoryID != record.current ||
		!slices.ContainsFunc(page.Items, func(entry apiv1.Entry) bool { return entry.DisplayName == "visible.txt" }) {
		t.Fatalf("want visible.txt in inventory %s, got %s", record.current, output)
	}

	t.Log("disk change: 2 files / 5,006 B before, 3 files / 5,009 B after both refresh forms")
}

func TestReadRefreshRefusesIncompleteWalk(t *testing.T) {
	record := newVersionedRecord(t)
	target := "work:data"
	before := record.handle(t)
	code, observation, stderr := runVersionCLI(t, record, "show", target, "-o", "json")
	if code != 0 {
		t.Fatalf("show before incomplete refresh: %d, %s", code, stderr)
	}

	testtemp.Unreadable(t, filepath.Join(record.work, "data", "sub"))
	code, stdout, stderr := runVersionCLI(t, record, "du", target, "--refresh")
	if code != 1 || stdout != "" || !strings.HasSuffix(stderr, "to read it live: varve du --live work:data\n") {
		t.Fatalf("incomplete walk: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if after := record.handle(t); after.ManifestSHA256 != before.ManifestSHA256 {
		t.Fatalf("incomplete walk published manifest %s, want to keep %s", after.ManifestSHA256, before.ManifestSHA256)
	}
	if code, stdout, stderr := runVersionCLI(t, record, "show", target, "-o", "json"); code != 0 || stdout != observation {
		t.Fatalf("observation changed after incomplete refresh: %d, %s\n%s", code, stderr, stdout)
	}
}

// TestInventoryReadOfOneVersionRefusesALaterOne reads the handle at one
// version, then the record moves to a later one and the read version's
// manifest is removed: a read that must keep to the version it was given
// refuses, as INVALID_CURSOR, and reads nothing, while any other read
// reads the later version.
func TestInventoryReadOfOneVersionRefusesALaterOne(t *testing.T) {
	record := newVersionedRecord(t)
	record.version(t)
	older := record.handle(t)
	record.version(t)
	if err := os.Remove(versionFile(t, older.Location, older.ManifestSHA256)); err != nil {
		t.Fatal(err)
	}

	store := record.lister.store
	binding, err := store.InventoryAttachmentBinding(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}
	source := newListingSource(store)
	t.Cleanup(func() { _ = source.Close() })
	for _, exact := range []bool{true, false} {
		called := false
		read := func(context.Context, context.Context, swathsource.Inventory, reader.Metadata, rootDevice, prefixRows) (bool, error) {
			called = true
			return false, nil
		}
		_, err := source.readInventoryVersion(t.Context(), inventory, record.id, older, 0, exact, read)
		var refusal *apierr.Error
		refused := errors.As(err, &refusal) && refusal.Code() == apierr.CodeInvalidCursor && errors.Is(err, explore.ErrInventoryMoved)
		if refused != exact || called == exact {
			t.Errorf("a read keeping to its version (%t) = %v, read %t", exact, err, called)
		}
	}
}

// TestGroupedQueryMeetsTheIndexLimit groups the paths of a Filesystem
// whose inventory in use, opened again, needs more memory for its key
// indexes than a read keeps: the query is refused with
// INVENTORY_NOT_USABLE and the reason index_too_large, not as unreadable.
func TestGroupedQueryMeetsTheIndexLimit(t *testing.T) {
	record := newVersionedRecord(t)
	lowerRecordedIndexLimit(record.lister.limits)
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/paths/query", `{"include": ["groups"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.id.String()+`"]}}`)
	if status != http.StatusConflict || at(answer, "error.code") != "INVENTORY_NOT_USABLE" || at(answer, "error.details.reason") != "index_too_large" {
		t.Errorf("grouped query = %d %v, want INVENTORY_NOT_USABLE with the reason index_too_large", status, answer)
	}
}
