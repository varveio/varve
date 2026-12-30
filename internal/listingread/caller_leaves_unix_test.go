// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testobjectstore"
)

// TestACallerWhoLeavesDuringAReadOfABucketsListingChangesNothing reads a
// Bucket's managed inventory in use for a caller who leaves while each
// read waits for its admission (Options.Admit): a registration's first
// observation, a refresh from the inventory, the resolution of a path, a
// build of the stored totals, and a registration's figures once they are
// built. None records
// anything, none falls back to a live read of the Bucket, and none reads
// the listing again once its caller has left.
func TestACallerWhoLeavesDuringAReadOfABucketsListingChangesNothing(t *testing.T) {
	record := newBucketRecord(t, map[string]testobjectstore.Object{
		"runs/1/a.bin": {Size: 10, Class: "STANDARD"},
		"runs/2/b.bin": {Size: 20, Class: "STANDARD"},
		"top.bin":      {Size: 5, Class: "STANDARD"},
	}, "runs/")
	hook := new(leavingIn)
	record.limits.SetAdmission(hook)
	handler := apiHandler(record.Lister.Backend)
	lists := record.Store.Lists
	path := func(path string) (int, map[string]any) {
		return record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake/path?path="+url.QueryEscape(path), "")
	}
	complete := func() bool {
		source, err := record.Lister.Store.FiguresSource(t.Context(), record.ID)
		if err != nil {
			t.Fatal(err)
		}
		return source.Complete
	}

	for _, test := range []struct {
		name, frame          string
		method, target, body string
		before               func()
		check                func(t *testing.T)
	}{
		{
			name: "first observation", frame: "fromInventory",
			method: http.MethodPost, target: "/api/v1/storage/lake/paths", body: `{"path": "runs/1/", "refresh": true}`,
			check: func(t *testing.T) {
				if status, answer := path("runs/1/"); status != http.StatusOK || answer["observation"] != nil {
					t.Errorf("runs/1/ = %d %v, want it registered with no observation", status, answer)
				}
			},
		},
		{
			name: "refresh from the inventory", frame: "(*Refresher).readInventory",
			method: http.MethodPost, target: "/api/v1/storage/lake/path/refresh?path=runs/", body: `{"source": "inventory"}`,
		},
		{
			name: "path resolution", frame: "inventoryKey",
			method: http.MethodGet, target: "/api/v1/storage/lake/path?path=runs",
		},
		{
			name: "build", frame: "AnalyzeInventory",
			method: http.MethodPost, target: "/api/v1/storage/lake/inventories/analyze", body: `{}`,
			check: func(t *testing.T) {
				if complete() {
					t.Error("the stored totals are complete, want them as they were")
				}
			},
		},
		{
			name: "registration figures", frame: "registrationFigures",
			method: http.MethodPost, target: "/api/v1/storage/lake/paths", body: `{"path": "runs/2/", "refresh": false}`,
			before: func() {
				if status, answer := record.Lister.Serve(http.MethodPost, "/api/v1/storage/lake/inventories/analyze", `{}`); status != http.StatusOK || !complete() {
					t.Fatalf("analyzeInventory = %d %v", status, answer)
				}
			},
			check: func(t *testing.T) {
				if status, answer := path("runs/2/"); status != http.StatusNotFound || swathtest.At(answer, "error.code") != "PATH_NOT_REGISTERED" {
					t.Errorf("runs/2/ = %d %v, want PATH_NOT_REGISTERED", status, answer)
				}
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.before != nil {
				test.before()
			}
			_, runs := path("runs/")
			_, storage := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake", "")
			listed := lists()

			if after := serveLeaving(t, handler, hook, test.frame, test.method, test.target, test.body); after != 0 {
				t.Errorf("%d reads of the listing asked for once the caller left, want none", after)
			}
			if got := lists(); got != listed {
				t.Errorf("the Bucket was listed live %d times, want none", got-listed)
			}
			if _, now := path("runs/"); encoded(t, now) != encoded(t, runs) {
				t.Errorf("runs/ = %v, was %v", now, runs)
			}
			if _, now := record.Lister.Serve(http.MethodGet, "/api/v1/storage/lake", ""); encoded(t, now) != encoded(t, storage) {
				t.Errorf("lake = %v, was %v", now, storage)
			}
			if test.check != nil {
				test.check(t)
			}
		})
	}
}

// TestACallerWhoLeavesDuringAReadOfAListingNamedChangesNothing leaves
// while a refresh from a listing named waits for its read's admission
// (Options.Admit): the path, the inventory in use and the listing named
// are as they were, with no use_error.
func TestACallerWhoLeavesDuringAReadOfAListingNamedChangesNothing(t *testing.T) {
	record := newNamedRecord(t, true)
	hook := new(leavingIn)
	record.limits.SetAdmission(hook)
	before := map[string]string{"data": record.Snapshot(t, "data")}
	selected := record.Selection(t)

	serveLeaving(t, apiHandler(record.Lister.Backend), hook, "ResolveNamedListing", http.MethodPost, "/api/v1/storage/work/path/refresh?path=data", `{"inventory_id": "`+record.Scoped+`"}`)
	record.unchanged(t, before)
	if now := record.Selection(t); now != selected {
		t.Errorf("in use %v, was %v", now, selected)
	}
	if named := record.Lister.Inventory(t, record.Scoped); named["use_error"] != nil {
		t.Errorf("the listing named has use_error %v, want none", named["use_error"])
	}
}
