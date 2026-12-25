// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

type versionedRecord struct {
	swathtest.VersionedRecord
	limits listingread.TestLimits
}

func newVersionedRecord(t *testing.T) versionedRecord {
	t.Helper()
	var limits listingread.TestLimits
	return versionedRecord{
		VersionedRecord: swathtest.NewVersionedRecord(t, openBackendWithLimits(&limits)),
		limits:          limits,
	}
}

// TestInventoryVersionRefusesAnotherManifest refuses the inventory in use
// when the file that should be its version, manifest.json before any
// version and the version's own manifest after, holds other bytes.
func TestInventoryVersionRefusesAnotherManifest(t *testing.T) {
	record := newVersionedRecord(t)
	location := record.Handle(t).Location
	versioned := newVersionedRecord(t)
	digest := versioned.Version(t)

	for name, test := range map[string]struct {
		record versionedRecord
		file   string
	}{
		"manifest.json":   {record, filepath.Join(location, "manifest.json")},
		"a later version": {versioned, swathtest.VersionFile(t, versioned.Handle(t).Location, digest)},
	} {
		t.Run(name, func(t *testing.T) {
			swathtest.AppendByte(t, test.file)
			handle := test.record.Handle(t)
			if refused, err := listingread.OpenRecordedDatasetRefusal(t.Context(), handle); !refused {
				t.Fatalf("open = %v, want a refusal", err)
			}
			binding, err := test.record.Lister.Store.InventoryAttachmentBinding(t.Context(), test.record.ID)
			if err != nil {
				t.Fatal(err)
			}
			resolver := listingread.NewTestRefreshResolver(t, test.record.Lister.Store, listingread.TestLimits{}, nil, nil, nil).(storage.InventoryRefreshObserverResolver)
			_, err = resolver.ResolveInventory(t.Context(), test.record.ID, binding, handle)
			assertRefusedHandleCause(t, err, "not the attached dataset")
		})
	}
}

func assertRefusedHandleCause(t *testing.T, err error, fragments ...string) {
	t.Helper()
	const message = "attached Swath inventory is refused; re-attach a Swath dataset"
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeInvalidRequest || portable.Error() != message {
		t.Fatalf("error = %v, want INVALID_REQUEST with message %q", err, message)
	}
	cause := errors.Unwrap(portable)
	for _, fragment := range fragments {
		if cause == nil || !strings.Contains(cause.Error(), fragment) {
			t.Fatalf("refusal cause = %v, want it to contain %q", cause, fragment)
		}
	}
}

// TestInventoryVersionReadAfterItsManifestWasRemoved reads the handle at
// one version, then the record moves to a later one and the read version's
// manifest is removed before the inventory is opened: the browser reads
// the handle again once and leases the later version, and a refresh that
// read the old handle reads the record again.
func TestInventoryVersionReadAfterItsManifestWasRemoved(t *testing.T) {
	record := newVersionedRecord(t)
	record.Version(t)
	read := record.Handle(t)

	later := record.Version(t)
	if err := os.Remove(swathtest.VersionFile(t, read.Location, read.ManifestSHA256)); err != nil {
		t.Fatal(err)
	}

	store := record.Lister.Store
	binding, err := store.InventoryAttachmentBinding(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	leasedManifest, metaManifest, err := listingread.AcquireRemovedVersionForTest(t, t.Context(), store, binding, record.ID, read)
	if err != nil {
		t.Fatalf("acquire at the removed version: %v", err)
	}
	if leasedManifest != later || metaManifest != later {
		t.Fatalf("leased %s (meta %s), want the later version %s", leasedManifest, metaManifest, later)
	}

	resolver := listingread.NewTestRefreshResolver(t, store, listingread.TestLimits{}, nil, nil, nil).(storage.InventoryRefreshObserverResolver)
	if _, err := resolver.ResolveInventory(t.Context(), record.ID, binding, read); !errors.Is(err, storage.ErrInventoryVersionChanged) {
		t.Fatalf("refresh from the removed version = %v, want the version changed", err)
	}
}

// reopened opens the inventory in use of record as a read opens it
// (reopenSwathListing), and closes it.
func (record versionedRecord) reopened(t *testing.T) error {
	t.Helper()
	binding, err := record.Lister.Store.InventoryAttachmentBinding(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	return listingread.ReopenSwathListingForTest(t.Context(), binding, record.Handle(t))
}

// TestInventoryVersionChecksAFileWhenAReadTouchesIt: a listing that has
// only its manifest.json has every part checked at each opening, so a
// damaged part refuses it there. A version a refresh wrote is opened by
// its manifest alone: a file of it damaged afterwards does not refuse the
// opening, and the read that touches the file fails.
func TestInventoryVersionChecksAFileWhenAReadTouchesIt(t *testing.T) {
	t.Run("a listing as first written", func(t *testing.T) {
		record := newVersionedRecord(t)
		for file := range record.Files(t) {
			if filepath.Ext(file) == ".parquet" {
				if err := os.Truncate(filepath.Join(record.Handle(t).Location, file), 16); err != nil {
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
		before := record.Files(t)
		record.Version(t)

		var patch string
		written, _ := swathtest.Added(before, record.Files(t))
		for _, file := range written {
			if filepath.Ext(file) == ".parquet" {
				patch = filepath.Join(record.Handle(t).Location, file)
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
		if data, err := record.Lister.Backend.Explore.Summarize(t.Context(), record.ID, "data", explore.UsageQuery{Depth: 1}); err == nil {
			t.Fatalf("summarize data from the damaged file = %+v, want an error", data.Subtree)
		}
	})
}

// TestExternalInventoryHasNoVersions keeps a listing in a folder in use and
// has swath write a later version of it beside its manifest.json: a handle
// that names that version is refused as one whose manifest changed, since
// an inventory that is not Varve's own is read at its manifest.json alone.
func TestExternalInventoryHasNoVersions(t *testing.T) {
	wired, _, root := inventoryInUseRecord(t, "dir")
	wired.KeptInFolder(t, wired.store, "work", swathtest.OneFilesystemListing(t, root), true)
	_, described := wired.Call(t, http.MethodGet, "/api/v1/storage/work", "")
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

	later := swathtest.WriteInventoryVersion(t, handle.Location, handle.ManifestSHA256, root, "dir/")
	handle.ManifestSHA256, handle.PublishedAt = later.ManifestSHA256, later.PublishedAt
	if refused, err := listingread.OpenRecordedDatasetRefusal(t.Context(), handle); !refused {
		t.Fatalf("open = %v, want a refusal", err)
	}
}

// TestInventoryReadOfOneVersionRefusesALaterOne reads the handle at one
// version, then the record moves to a later one and the read version's
// manifest is removed: a read that must keep to the version it was given
// refuses, as INVALID_CURSOR, and reads nothing, while any other read
// reads the later version. A usage report of the storage or its machine
// keeps to its version, and refuses as moved.
func TestInventoryReadOfOneVersionRefusesALaterOne(t *testing.T) {
	record := newVersionedRecord(t)
	record.Version(t)
	older := record.Handle(t)
	record.Version(t)
	if err := os.Remove(swathtest.VersionFile(t, older.Location, older.ManifestSHA256)); err != nil {
		t.Fatal(err)
	}

	store := record.Lister.Store
	binding, err := store.InventoryAttachmentBinding(t.Context(), record.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, exact := range []bool{true, false} {
		called, err := listingread.ReadInventoryVersionForTest(t, t.Context(), store, binding, record.ID, older, exact)
		var refusal *apierr.Error
		refused := errors.As(err, &refusal) && refusal.Code() == apierr.CodeInvalidCursor && errors.Is(err, explore.ErrInventoryMoved)
		if refused != exact || called == exact {
			t.Errorf("a read keeping to its version (%t) = %v, read %t", exact, err, called)
		}
	}

	source := listingread.New(store, listingread.Options{})
	t.Cleanup(func() { _ = source.Close() })
	filesystem, err := store.GetFilesystemByID(t.Context(), record.ID.Payload)
	if err != nil {
		t.Fatal(err)
	}
	asked := usage.Request{Components: true, FilesystemMeasures: true}
	if _, _, err := source.FilesystemUsage(t.Context(), filesystem, explore.StorageUsageRequest{ID: record.ID, Usage: asked, Handle: &older}); !errors.Is(err, explore.ErrInventoryMoved) {
		t.Errorf("usage of the storage at the removed version = %v, want it moved", err)
	}
	mounts := []explore.UsageMount{{Filesystem: filesystem, Handle: &older}}
	if _, err := source.MachineUsage(t.Context(), mounts, asked, func(key string) string { return "/" + key }); !errors.Is(err, explore.ErrInventoryMoved) {
		t.Errorf("usage of the machine at the removed version = %v, want it moved", err)
	}
}

// movedAfterCount is a source of usage reports whose inventory moves on
// once, after the first report is counted and its listing is closed.
type movedAfterCount struct {
	explore.StorageUsageSource
	move func()
}

func (source movedAfterCount) FilesystemUsage(ctx context.Context, filesystem storage.FilesystemRecord, request explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	defer source.move()
	return source.StorageUsageSource.FilesystemUsage(ctx, filesystem, request)
}

func (source movedAfterCount) MachineUsage(ctx context.Context, mounts []explore.UsageMount, request usage.Request, panelPath func(string) string) (explore.MachineUsageRead, error) {
	defer source.move()
	return source.StorageUsageSource.MachineUsage(ctx, mounts, request, panelPath)
}

// TestUsageOfAnEmptyPathKeepsToItsVersion counts a path that is an empty
// folder in one version, of full coverage, and a file in the next, which is
// truncated. The next is published, and the first one's manifest removed,
// after the count and before the path's entry is looked up. The report has
// the entry and the coverage of the next.
func TestUsageOfAnEmptyPathKeepsToItsVersion(t *testing.T) {
	for name, summarize := range map[string]func(*explore.Service, storage.FilesystemRecord, string) (explore.Summary, error){
		"storage": func(service *explore.Service, filesystem storage.FilesystemRecord, _ string) (explore.Summary, error) {
			id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: filesystem.ID}}
			return service.Summarize(t.Context(), id, "data/item", explore.UsageQuery{})
		},
		"machine": func(service *explore.Service, filesystem storage.FilesystemRecord, work string) (explore.Summary, error) {
			summary, err := service.SummarizeMachine(t.Context(), extid.NewMachineID(filesystem.Machine.ID), filepath.Join(work, "data/item"), explore.UsageQuery{})
			return summary.Summary, err
		},
	} {
		t.Run(name, func(t *testing.T) {
			record := newVersionedRecord(t)
			item := filepath.Join(record.Work, "data", "item")
			if err := os.Mkdir(item, 0o755); err != nil {
				t.Fatal(err)
			}
			record.Version(t)
			first := record.Handle(t)
			move := sync.OnceFunc(func() {
				if err := os.Remove(item); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(item, make([]byte, 9), 0o644); err != nil {
					t.Fatal(err)
				}
				record.VersionCovering(t, storage.InventoryCoverageTruncated)
				if err := os.Remove(swathtest.VersionFile(t, first.Location, first.ManifestSHA256)); err != nil {
					t.Fatal(err)
				}
			})

			store := record.Lister.Store
			filesystem, err := store.GetFilesystemByID(t.Context(), record.ID.Payload)
			if err != nil {
				t.Fatal(err)
			}
			reads := listingread.New(store, listingread.Options{})
			t.Cleanup(func() { _ = reads.Close() })
			service := teststorage.NewExplore(store, explore.Readers{Buckets: reads, Usages: movedAfterCount{reads, move}}, nil)
			summary, err := summarize(service, filesystem, record.Work)
			if err != nil {
				t.Fatal(err)
			}
			if summary.Kind == nil || summary.Entry == nil || summary.Entry.SizeBytes == nil {
				t.Fatalf("kind %v, entry %v; want the file", summary.Kind, summary.Entry)
			}
			if *summary.Kind != explore.EntryKindFile || *summary.Entry.SizeBytes != 9 || !summary.Truncated {
				t.Fatalf("a %s of %d bytes, truncated %t; want the file of 9 bytes, truncated", *summary.Kind, *summary.Entry.SizeBytes, summary.Truncated)
			}
		})
	}
}

// TestGroupedQueryMeetsTheIndexLimit groups the paths of a Filesystem
// whose inventory in use, opened again, needs more memory for its key
// indexes than a read keeps: the query is refused with
// INVENTORY_NOT_USABLE and the reason index_too_large, not as unreadable.
func TestGroupedQueryMeetsTheIndexLimit(t *testing.T) {
	record := newVersionedRecord(t)
	record.limits.SetRecordedIndex(1)
	status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/paths/query", `{"include": ["groups"], "group_by": ["team"], "filter": {"storage_ids": ["`+record.ID.String()+`"]}}`)
	if status != http.StatusConflict || swathtest.At(answer, "error.code") != "INVENTORY_NOT_USABLE" || swathtest.At(answer, "error.details.reason") != "index_too_large" {
		t.Errorf("grouped query = %d %v, want INVENTORY_NOT_USABLE with the reason index_too_large", status, answer)
	}
}

// TestGroupedReadTakesTheCoverageOfTheVersionItReads: a grouped query reads
// the record, and a version judged otherwise is published before it reads
// the inventory. Its figures are truncated as the version they are read
// from is: the one the record named, or the later one when the first's
// manifest is gone.
func TestGroupedReadTakesTheCoverageOfTheVersionItReads(t *testing.T) {
	for name, test := range map[string]struct {
		removed   bool
		truncated bool
	}{
		"the version it named":                      {removed: false, truncated: false},
		"the later version, its own having no file": {removed: true, truncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			record := newVersionedRecord(t)
			record.Version(t)
			store := record.Lister.Store
			result, err := store.QueryPaths(t.Context(), storage.PathQuery{Filter: storage.PathFilter{StorageIDs: []extid.StorageID{record.ID}}, Summary: true})
			if err != nil {
				t.Fatal(err)
			}
			named := result.InventoryInUse[record.ID].Handle

			later := swathtest.WriteInventoryVersion(t, named.Location, named.ManifestSHA256, record.Work, "data/")
			files, bytes := int64(4), int64(5117)
			totals := storage.InventoryTotals{ObjectCount: &files, TotalBytes: &bytes}
			swathtest.PublishInventoryVersion(t, store, record.ID, *named.InventoryID, named.ManifestSHA256, later.ManifestSHA256, totals, storage.InventoryCoverageTruncated, "data", *named.ListingFinishedAt, later.PublishedAt)
			if test.removed {
				if err := os.Remove(swathtest.VersionFile(t, named.Location, named.ManifestSHA256)); err != nil {
					t.Fatal(err)
				}
			}

			if err := record.Lister.Backend.Explore.ReadGroupInventories(t.Context(), result, nil); err != nil {
				t.Fatal(err)
			}
			own := result.InventoryInUse[record.ID].Own["data"]
			if own == nil || own.Files != 2 || own.Truncated != test.truncated {
				t.Fatalf("data = %+v, want 2 files, truncated %t", own, test.truncated)
			}
		})
	}
}
