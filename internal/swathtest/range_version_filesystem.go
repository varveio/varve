// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	reconcile "github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// FigureOf is an observation's figure as text, but for when it was
// observed and where it came from.
func FigureOf(observation *storage.ObservationRecord) string {
	if observation == nil {
		return "never observed"
	}

	figure := fmt.Sprintf("%s %s links=%d", observation.Kind, observation.Coverage, observation.SymlinkCount)
	if stats := observation.Stats; stats != nil {
		figure += fmt.Sprintf(" files=%d size=%s allocated=%s newest=%s", stats.Count, Known(stats.SizeBytes), Known(stats.AllocatedBytes), KnownTime(stats.ModifiedAt))
	}
	if exact := observation.Exact; exact != nil {
		figure += fmt.Sprintf(" entry size=%s allocated=%s modified=%s", Known(exact.SizeBytes), Known(exact.AllocatedBytes), KnownTime(exact.ModifiedAt))
	}
	return figure
}

// UnreadOf is what an observation counts as left out, as text.
func UnreadOf(observation *storage.ObservationRecord) string {
	return fmt.Sprintf("refused=%d mounts=%d budget=%d io=%d", observation.PermissionDeniedCount, observation.NestedMountCount, observation.BudgetCount, observation.IOErrorCount)
}

// Known is the value as text, "unknown" for nil.
func Known(value *int64) string {
	if value == nil {
		return "unknown"
	}
	return fmt.Sprint(*value)
}

// KnownTime is the time in RFC 3339 with nanoseconds, in UTC, "unknown"
// for nil.
func KnownTime(value *time.Time) string {
	if value == nil {
		return "unknown"
	}
	return value.UTC().Format(time.RFC3339Nano)
}

// Added are the files of after that before does not hold, and how many of
// them are manifests.
func Added(before, after map[string]bool) (files []string, manifests int) {
	for file := range after {
		if !before[file] {
			files = append(files, file)
			if filepath.Ext(file) == ".json" {
				manifests++
			}
		}
	}
	return files, manifests
}

// SavedFigure returns the text figure of path's saved observation in work.
func (record VersionedRecord) SavedFigure(t *testing.T, path string) string {
	t.Helper()
	row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), path)
	if err != nil {
		t.Fatalf("%q: %v", path, err)
	}
	return FigureOf(row.Observation)
}

// SavedFigures returns SavedFigure for each of paths.
func (record VersionedRecord) SavedFigures(t *testing.T, paths ...string) map[string]string {
	t.Helper()
	figures := make(map[string]string, len(paths))
	for _, path := range paths {
		figures[path] = record.SavedFigure(t, path)
	}
	return figures
}

// SameAsFreshListing fails unless the saved figures of paths match those from
// a fresh whole-Filesystem listing put in use.
func (record VersionedRecord) SameAsFreshListing(t *testing.T, paths ...string) {
	t.Helper()
	settled := record.SavedFigures(t, paths...)
	record.List(t)
	for path, fresh := range record.SavedFigures(t, paths...) {
		if settled[path] != fresh {
			t.Errorf("%q after the folder refresh:\n  %s\nafter a fresh listing:\n  %s", path, settled[path], fresh)
		}
	}
}

// Register registers path on work with refresh controlling initial observation.
func (record VersionedRecord) Register(t *testing.T, path string, refresh bool) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "refresh": %t}`, path, refresh)
	if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/work/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

// Write creates or overwrites file name under Work with size zero bytes.
func (record VersionedRecord) Write(t *testing.T, name string, size int) {
	t.Helper()
	path := filepath.Join(record.Work, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Refresh refreshes path through the record's refresher.
func (record VersionedRecord) Refresh(t *testing.T, path string, request storage.PathRefreshRequest) storage.PathRefreshResult {
	t.Helper()
	result, err := record.Lister.Backend.Refresher.RefreshPath(t.Context(), record.ID, path, request)
	if err != nil {
		t.Fatalf("refresh %s: %v", path, err)
	}
	return result
}

// Files returns the files currently in the folder of the inventory in use.
func (record VersionedRecord) Files(t *testing.T) map[string]bool {
	t.Helper()
	return FolderFiles(t, record.Handle(t).Location)
}

// LockFolder makes folder name under Work unreadable until the test ends.
func (record VersionedRecord) LockFolder(t *testing.T, name string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	locked := filepath.Join(record.Work, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Join(locked, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
}

// Unread returns the I/O error count recorded on path's saved observation.
func (record VersionedRecord) Unread(t *testing.T, path string) int64 {
	t.Helper()
	row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), path)
	if err != nil || row.Observation == nil {
		t.Fatalf("%q = (%+v, %v)", path, row, err)
	}
	return row.Observation.IOErrorCount
}

// InventoryCoverage returns the coverage string recorded for the inventory
// currently in use.
func (record VersionedRecord) InventoryCoverage(t *testing.T) string {
	t.Helper()
	inUse := extid.NewInventoryID(*record.Handle(t).InventoryID).String()
	coverage, _ := At(record.Lister.Inventory(t, inUse), "result.coverage").(string)
	return coverage
}

// MeasuredFromInventory measures path directly from the current inventory
// version through resolver without publishing it.
func (record VersionedRecord) MeasuredFromInventory(t *testing.T, resolver storage.InventoryRefreshObserverResolver, path string) storage.ObservationRecord {
	t.Helper()
	ctx := t.Context()
	binding, err := record.Lister.Store.InventoryListingBinding(ctx, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	observer, err := resolver.ResolveInventory(ctx, record.ID, binding, record.Handle(t))
	if err != nil {
		t.Fatal(err)
	}
	if closer, ok := observer.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}

	results, err := observer.ObserveMany(ctx, reconcile.Target{Path: path}, []string{path}, reconcile.Limits{})
	if err != nil || len(results) != 1 || !results[0].Meaningful {
		t.Fatalf("measure %q from the inventory = %+v, %v", path, results, err)
	}
	return storage.ObservationOf(results[0].Result)
}

// NamingCurrentVersion reports which of paths hold a saved observation naming
// the current inventory version, checking each against a fresh measurement via
// resolver.
func (record VersionedRecord) NamingCurrentVersion(t *testing.T, resolver storage.InventoryRefreshObserverResolver, paths ...string) map[string]bool {
	t.Helper()
	handle := record.Handle(t)
	current := storage.InventoryVersion{InventoryID: *handle.InventoryID, ManifestSHA256: handle.ManifestSHA256}

	naming := map[string]bool{}
	for _, path := range paths {
		row, err := record.Lister.Backend.Store.GetRegisteredPath(t.Context(), record.ID.Owner(), path)
		if err != nil {
			t.Fatalf("%q: %v", path, err)
		}
		if row.Observation == nil {
			continue
		}
		if version, ok := row.Observation.FromVersion(); !ok || version != current {
			continue
		}
		naming[path] = true

		measured := record.MeasuredFromInventory(t, resolver, path)
		saved := FigureOf(row.Observation) + " " + UnreadOf(row.Observation)
		read := FigureOf(&measured) + " " + UnreadOf(&measured)
		if saved != read {
			t.Errorf("%q names the current version with the figure\n  %s\nand a read of that version gives\n  %s", path, saved, read)
		}
	}
	return naming
}
