// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"

	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// stepState is how a registered path of a Bucket comes to have no figure
// in a grouped answer (TestTheStepForAPathWithNoFiguresGivesThem).
type stepState string

const (
	// stepUnlisted is a path registered after the inventory's listing, of
	// which it lists nothing, never refreshed, once its figures are
	// counted: unobserved_count.
	stepUnlisted stepState = "unlisted"
	// stepUnlistedUncounted is that path before any count: uncounted_count.
	stepUnlistedUncounted stepState = "unlisted, before any count"
	// stepUncounted is a path registered before the listing, which lists
	// what it holds, in a Bucket whose figures were never counted.
	stepUncounted stepState = "listed, never counted"
	// stepRefreshedAfter is that path refreshed live after the listing,
	// while no inventory was in use, before the listing was put back in
	// use: a count keeps the newer observation (truncated_count).
	stepRefreshedAfter stepState = "refreshed after the listing, never counted"
	// stepRelinked is a folder relinked to another the listing holds, in a
	// Bucket whose figures are counted: no stored figures of its own.
	stepRelinked stepState = "relinked"
	// stepMoved is a folder relinked where its objects moved after the
	// listing, which holds nothing there.
	stepMoved stepState = "relinked, moved"
)

// known is what the record alone says of a path in state, as find and the
// browser read it: whether its Bucket's stored figures are counted, and
// whether the path may be one the listing holds nothing at (registered
// after it and never refreshed) or one a count leaves measured after it
// (refreshed after it), the arguments of FiguresStepFor.
func (state stepState) known() (uncounted, unlisted bool) {
	switch state {
	case stepUnlisted:
		return false, true
	case stepUnlistedUncounted, stepRefreshedAfter:
		return true, true
	case stepUncounted:
		return true, false
	}
	return false, false
}

// stepCell is one Bucket state of TestTheStepForAPathWithNoFiguresGivesThem:
// the inventory in use, whether the Bucket is read live, and how its
// registered path has no figure.
type stepCell struct {
	kind  storage.InventoryKind
	live  bool
	state stepState
}

func (cell stepCell) String() string {
	return fmt.Sprintf("%s, live %t, %s", cell.kind, cell.live, cell.state)
}

// TestTheStepForAPathWithNoFiguresGivesThem makes, for each kind of
// inventory in use, with live listing on and off, a registered path that
// a grouped answer gives no figure (stepState). It runs the operation
// FiguresStepFor chooses from what the record says of it (known), and the
// path then has figures; where it chooses none, neither a refresh nor a
// count, each alone, gives them. A relinked folder in a counted Bucket
// gets none: whether a count or a refresh gives it figures depends on what
// the listing holds there. On a read-only server it chooses none.
func TestTheStepForAPathWithNoFiguresGivesThem(t *testing.T) {
	kinds := []storage.InventoryKind{storage.InventoryKindManaged, storage.InventoryKindImportedWhole, storage.InventoryKindImportedPrefix, storage.InventoryKindNone}
	states := []stepState{stepUnlisted, stepUnlistedUncounted, stepUncounted, stepRefreshedAfter, stepRelinked, stepMoved}
	for _, kind := range kinds {
		for _, live := range []bool{true, false} {
			for _, state := range states {
				cell := stepCell{kind: kind, live: live, state: state}
				if kind == storage.InventoryKindNone && state != stepUnlisted || kind == storage.InventoryKindImportedPrefix && (state == stepRelinked || state == stepMoved) {
					// With no inventory a path has an observation or none,
					// and never stored figures; no count reads a listing of
					// one prefix.
					continue
				}
				t.Run(cell.String(), func(t *testing.T) {
					uncounted, unlisted := state.known()
					if step := storage.FiguresStepFor(kind, live, true, uncounted, unlisted); step != storage.FiguresStepNone {
						t.Errorf("on a read-only server: %q, want none", step)
					}
					record, path := stepRecord(t, cell)
					if figured, counts := groupFigures(t, record); figured {
						t.Fatalf("%s has figures before any step: %v", path, counts)
					}

					step := storage.FiguresStepFor(kind, live, false, uncounted, unlisted)
					switch {
					case state == stepRelinked || state == stepMoved:
						if step != storage.FiguresStepNone {
							t.Fatalf("%q for a folder with no stored figures of its own, want none", step)
						}
						return
					case step == storage.FiguresStepNone:
						// Each alone, on a record of its own.
						if refreshPath(record, path); hasFigures(t, record) {
							t.Fatalf("no step is chosen, and a refresh gives %s figures", path)
						}
						record, _ = stepRecord(t, cell)
						if countLake(record); hasFigures(t, record) {
							t.Fatalf("no step is chosen, and a count gives %s figures", path)
						}
						return
					}
					status, answer := 0, map[string]any(nil)
					switch step {
					case storage.FiguresStepRefresh:
						status, answer = refreshPath(record, path)
					case storage.FiguresStepCount:
						status, answer = countLake(record)
					}
					if status != http.StatusOK {
						t.Fatalf("%s: %d %v", step, status, answer)
					}
					if figured, counts := groupFigures(t, record); !figured {
						t.Fatalf("%s leaves %s with no figures: %v", step, path, counts)
					}
				})
			}
		}
	}
}

// stepRecord is the Bucket lake of cell, with the registered path,
// tagged team=keep, a grouped answer gives no figure.
func stepRecord(t *testing.T, cell stepCell) (bucketRecord, string) {
	t.Helper()
	store := newObjectStore(t, "example-lake")
	for key, size := range map[string]int64{"pre/old/x1": 10, "pre/old/x2": 20, "pre/top.txt": 5, "other/y1": 7} {
		store.put(key, size, "")
	}
	record := bucketRecord{lister: newListerRecord(t), store: store}
	body := `{"slug": "lake", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-lake", "region": "us-east-1", "endpoint_url": "` + store.url + `", "path_style": true}, "anonymous": true, "live_listing": true}`
	status, added := record.lister.serve(http.MethodPost, "/api/v1/storage", body)
	if status != http.StatusCreated {
		t.Fatalf("add lake: %d %v", status, added)
	}
	id, err := extid.ParseStorageID(at(added, "storage.id").(string))
	if err != nil {
		t.Fatal(err)
	}
	record.id = id

	path := "pre/old/"
	if cell.state == stepUncounted || cell.state == stepRefreshedAfter {
		register(t, record, path)
	}
	switch cell.kind {
	case storage.InventoryKindManaged:
		record.list(t)
	case storage.InventoryKindImportedWhole:
		importListing(t, record, "")
	case storage.InventoryKindImportedPrefix:
		importListing(t, record, "pre/")
	}
	switch cell.state {
	case stepRefreshedAfter:
		_, lake := record.lister.serve(http.MethodGet, "/api/v1/storage/lake", "")
		inventory := at(lake, "inventory_id").(string)
		patchLake(t, record, `{"inventory_id": null}`)
		if status, answer := refreshPath(record, path); status != http.StatusOK {
			t.Fatalf("refresh %s with no inventory = %d %v", path, status, answer)
		}
		patchLake(t, record, fmt.Sprintf(`{"inventory_id": %q}`, inventory))
	case stepRelinked, stepMoved:
		countLake(record)
		register(t, record, path)
		to := "other/"
		if cell.state == stepMoved {
			to = "pre/moved/"
			for _, key := range []string{"x1", "x2"} {
				store.remove("pre/old/" + key)
				store.put("pre/moved/"+key, 10, "")
			}
		}
		if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/path/relink?path="+path, fmt.Sprintf(`{"to_path": %q}`, to)); status != http.StatusOK {
			t.Fatalf("relink %s = %d %v", path, status, answer)
		}
		path = to
	case stepUnlisted, stepUnlistedUncounted:
		if cell.state == stepUnlisted && cell.kind != storage.InventoryKindNone {
			countLake(record)
		}
		store.put("pre/new/n1", 40, "")
		path = "pre/new/"
		register(t, record, path)
	}
	return record, liveOff(t, record, cell, path)
}

// register registers path in lake, tagged team=keep, with no reading.
func register(t *testing.T, record bucketRecord, path string) {
	t.Helper()
	body := fmt.Sprintf(`{"path": %q, "tags": {"team": "keep"}, "refresh": false}`, path)
	if status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/paths", body); status != http.StatusCreated {
		t.Fatalf("register %s = %d %v", path, status, answer)
	}
}

// liveOff turns live listing off where cell is not read live, and
// answers path.
func liveOff(t *testing.T, record bucketRecord, cell stepCell, path string) string {
	t.Helper()
	if !cell.live {
		patchLake(t, record, `{"live_listing": false}`)
	}
	return path
}

// patchLake updates lake with body.
func patchLake(t *testing.T, record bucketRecord, body string) {
	t.Helper()
	if status, answer := record.lister.serve(http.MethodPatch, "/api/v1/storage/lake", body); status != http.StatusOK {
		t.Fatalf("update lake with %s = %d %v", body, status, answer)
	}
}

// importListing lists lake at prefix, as a listing made elsewhere, and
// imports it, put in use.
func importListing(t *testing.T, record bucketRecord, prefix string) {
	t.Helper()
	location := filepath.Join(t.TempDir(), "listing")
	pathStyle := true
	options := swath.ListOptions{Source: "s3://example-lake/" + prefix, EndpointURL: record.store.url, S3PathStyle: &pathStyle, S3Region: "us-east-1", Anonymous: true, Output: location}
	if _, err := swath.List(t.Context(), options); err != nil {
		t.Fatalf("listing: %v", err)
	}
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/storage/lake/inventories/import", fmt.Sprintf(`{"location": %q}`, location))
	if status != http.StatusCreated && status != http.StatusOK || at(answer, "inventory.in_use") != true {
		t.Fatalf("import %q = %d %v", prefix, status, answer)
	}
}

func refreshPath(record bucketRecord, path string) (int, map[string]any) {
	return record.lister.serve(http.MethodPost, "/api/v1/storage/lake/path/refresh?path="+path, "{}")
}

func countLake(record bucketRecord) (int, map[string]any) {
	return record.lister.serve(http.MethodPost, "/api/v1/storage/lake/figures", `{"register_min_objects": null, "register_parents": false}`)
}

// hasFigures reports whether the path has figures in a grouped answer
// (groupFigures).
func hasFigures(t *testing.T, record bucketRecord) bool {
	t.Helper()
	figured, _ := groupFigures(t, record)
	return figured
}

// groupFigures reports whether the value keep of team, which the path
// alone has, has figures in a grouped answer: a file count, and no path
// that adds no figure of its own, nor one whose figure is a lower bound.
func groupFigures(t *testing.T, record bucketRecord) (bool, map[string]any) {
	t.Helper()
	body := `{"filter": {"storage_ids": ["` + record.id.String() + `"]}, "include": ["groups"], "group_by": ["team"]}`
	status, answer := record.lister.serve(http.MethodPost, "/api/v1/paths/query", body)
	if status != http.StatusOK {
		t.Fatalf("queryPaths = %d %v", status, answer)
	}
	for _, value := range at(answer, "groups.team.values").([]any) {
		value := value.(map[string]any)
		if value["value"] != "keep" {
			continue
		}
		figured := value["file_count"] != nil
		for _, count := range []string{"unobserved_count", "uncounted_count", "counted_above_count", "truncated_count"} {
			figured = figured && value[count] == 0.0
		}
		return figured, value
	}
	t.Fatalf("no value keep: %v", answer)
	return false, nil
}

// TestALargePathOfAPrefixListingNamesIt reads a usage report and the
// layouts of a path of more files than a request reads, registered and
// not, while an imported listing of one prefix is in use: no count stores
// figures from such a listing, and each refusal says so by its reason,
// prefix_listing, never a reason a count answers.
func TestALargePathOfAPrefixListingNamesIt(t *testing.T) {
	read, scan := storage.UsageReadLimit, storage.ScanFileLimit
	t.Cleanup(func() { storage.UsageReadLimit, storage.ScanFileLimit = read, scan })
	record, _ := stepRecord(t, stepCell{kind: storage.InventoryKindImportedPrefix, live: true, state: stepUncounted})
	storage.UsageReadLimit, storage.ScanFileLimit = 1, 1

	for _, target := range []string{"usage?path=pre/", "usage?path=pre/old/", "usage?path=pre/old/&depth=2", "layouts?path=pre/old/"} {
		status, answer := record.lister.serve(http.MethodGet, "/api/v1/storage/lake/"+target, "")
		if status != http.StatusUnprocessableEntity || at(answer, "error.details.reason") != "prefix_listing" {
			t.Errorf("%s = %d %v, want the reason prefix_listing", target, status, answer)
		}
	}
}
