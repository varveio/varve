// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// measuredAfterNamed is how many of the registered paths measured after an
// inventory the note names.
const measuredAfterNamed = 3

// noteMeasuredAfter writes, after a table read from the inventory in use of
// storage, the note of the registered paths that filter matches in storage
// whose stored observation is newer than that inventory, which is current
// through listed (InventoryResult.current_through): the table has the inventory's older figures for them, or
// none. It names the first few, by path relative to scope when they are
// under it, and says how to see the newer figure and, but on a read-only
// server, how to list again. Nothing is asked or printed with -o tsv or
// -o json.
func (s *session) noteMeasuredAfter(ctx context.Context, storage apiv1.Storage, filter apiv1.PathFilter, scope *string, listed time.Time) error {
	note, err := s.measuredAfterNote(ctx, storage, filter, scope, listed)
	if err != nil {
		return err
	}

	note()
	return nil
}

// measuredAfterNote asks what noteMeasuredAfter notes and returns what
// writes that note: the adaptive view counts its lines, then du writes
// the same answer under the rows.
func (s *session) measuredAfterNote(ctx context.Context, storage apiv1.Storage, filter apiv1.PathFilter, scope *string, listed time.Time) (func(), error) {
	if s.app.format == formatJSON || s.app.format == formatTSV {
		return func() {}, nil
	}

	count, paths, err := s.measuredAfter(ctx, storage, filter, listed)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return func() {}, nil
	}

	resolvedStorage := s.addressed(ctx, storage, "")
	names := make([]string, len(paths))
	for i, path := range paths {
		address := resolvedStorage.at(path)
		names[i] = measuredAfterName(address, path, scope)
	}
	if count > len(names) {
		names = append(names, "…")
	}
	sentence := costGroupedDigits(int64(count)) + " registered paths here were measured after this inventory (" + strings.Join(names, ", ") + "); it does not have their newer figures"
	if count == 1 {
		sentence = "1 registered path here was measured after this inventory (" + names[0] + "); it does not have its newer figure"
	}
	steps := []step{{"for the newer figure", s.app.commandLine(programName+" show", resolvedStorage.at(paths[0]))}}
	if !s.serverReadOnly(ctx) {
		label := resolvedStorage.label()
		steps = append(steps, step{"to list " + label + " again", s.app.commandLine(programName+" inventory create", label)})
	}

	return func() { s.app.note(s.command, sentence, steps...) }, nil
}

// measuredAfter counts the registered paths of storage that filter matches
// and whose observation is newer than listed and no figure of the
// inventory storage has in use, and returns the first few in path order.
// An observation that names that inventory is one of its figures,
// whenever it was observed and whatever its source: a refresh of a folder
// writes what it found into the inventory in use. A path scope (under_path) is given
// storage. Any other filter keeps its scope, which decides whether Varve's
// own paths match (PathFilter.include_varve), and the paths it matches in
// other storages are read and passed over. So are Varve's own folders
// (ownFolder), which it registers itself: an inventory's own folder is
// registered as the inventory ends, newer than its listing.
func (s *session) measuredAfter(ctx context.Context, target apiv1.Storage, filter apiv1.PathFilter, listed time.Time) (int, []string, error) {
	id := target.ID
	if filter.UnderPath != nil && filter.StorageIds == nil {
		ids := []apiv1.StorageID{id}
		filter.StorageIds = &ids
	}
	// Stored instants are microsecond-truncated (storage.Instant), and any
	// older nanosecond values compare identically against a microsecond-aligned
	// lower bound (v >= B iff Instant(v) >= B), so the first instant after
	// listed is one microsecond later. The query is of when a path was
	// observed, which is never before what it is current through: each answer
	// is then held to that.
	refreshed := timeTerm("refreshed", ">=", storage.Instant(listed).Add(time.Microsecond))
	text := refreshed
	if filter.Query != nil {
		text = pathquery.And(*filter.Query, refreshed)
	}
	filter.Query = &text
	limit := 1000
	sort := "path"
	query := apiv1.PathQuery{Filter: &filter, Limit: &limit, Sort: &sort}

	var count int
	var paths []string
	for {
		answer, _, err := s.queryPaths(ctx, query)
		if err != nil {
			return 0, nil, err
		}
		for _, item := range answer.Items {
			if item.StorageID != id || item.Observation == nil || !item.Observation.CurrentThrough.After(listed) || ofInventory(item.Observation, target.InventoryID) || ownFolder(item.Tags) {
				continue
			}
			count++
			if len(paths) < measuredAfterNamed {
				paths = append(paths, item.Path)
			}
		}
		if answer.NextCursor == nil {
			return count, paths, nil
		}
		query.Cursor = answer.NextCursor
	}
}

// ofInventory reports whether observation names inventory as the one it
// is in, whatever its source: read from it, or written into it by a live
// refresh of a folder.
func ofInventory(observation *apiv1.Observation, inventory *apiv1.InventoryID) bool {
	return observation != nil && inventory != nil && observation.InventoryID != nil && *observation.InventoryID == *inventory
}

// ownFolder reports whether a registered path with tags of its own is one
// of the folders Varve registered in its home: only Varve writes a key in
// its namespace, so a path a person registered under them has none.
func ownFolder(tags apiv1.Tags) bool {
	for key := range tags {
		if strings.HasPrefix(key, storage.ReservedKeyPrefix) {
			return true
		}
	}
	return false
}

// measuredAfterName is a path the note names: relative to scope when it is
// under it, and otherwise its whole address.
func measuredAfterName(address, path string, scope *string) string {
	if scope != nil && *scope != "" && path != *scope {
		prefix := *scope
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if relative, ok := strings.CutPrefix(path, prefix); ok {
			return printablePath(relative)
		}
	}
	if scope != nil && *scope == "" && path != "" {
		return printablePath(path)
	}

	return printableTarget(address)
}

// inventoryCurrentThrough is the time the inventory storage has in use is
// current through (InventoryResult.current_through); ok is false when it has
// none, or the inventory has no result.
func (s *session) inventoryCurrentThrough(ctx context.Context, storage apiv1.Storage) (time.Time, bool, error) {
	if storage.InventoryID == nil {
		return time.Time{}, false, nil
	}

	response, err := s.client.GetInventoryWithResponse(ctx, *storage.InventoryID, nil)
	if err != nil {
		return time.Time{}, false, err
	}
	if response.JSON200 == nil {
		return time.Time{}, false, unexpected(response.Status())
	}
	result := response.JSON200.Result
	if result == nil {
		return time.Time{}, false, nil
	}

	return result.CurrentThrough.Time, true, nil
}
