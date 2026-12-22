// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestListingStatsJSON marshals listing totals with their member names,
// and an unknown size or time as null.
func TestListingStatsJSON(t *testing.T) {
	bytes := int64(4096)
	modified := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

	for _, test := range []struct {
		name  string
		stats storage.ListingStats
		want  string
	}{
		{
			name:  "populated",
			stats: storage.ListingStats{Count: 3, Bytes: &bytes, ModifiedAt: &modified},
			want:  `{"count": 3, "bytes": 4096, "modified_at": "2026-11-24T12:00:00Z"}`,
		},
		{
			name:  "partly unknown",
			stats: storage.ListingStats{Count: 2},
			want:  `{"count": 2, "bytes": null, "modified_at": null}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			assertSameJSON(t, test.stats, test.want)
		})
	}
}

// TestMachineMarkerReportJSON marshals the marker report with the checked
// machine, each Filesystem by ID and slug, and empty arrays when every
// Filesystem is reachable.
func TestMachineMarkerReportJSON(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	disk := newAliasDisk()
	service := markerServiceOver(t, store, markerNow, storage.Machine{Locate: everyFolderIsATop, Markers: disk, MountTops: nativeFixtureMountTops(t)})

	if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, "/plain"), MountOnly: true}); err != nil {
		t.Fatal(err)
	}
	own, err := store.GetRecordMachine(ctx)
	if err != nil || own == nil {
		t.Fatalf("own machine = (%v, %v)", own, err)
	}
	machine := `{"id": "` + extid.NewMachineID(own.ID).String() + `", "name": "` + own.Name + `"}`

	empty, err := service.MachineMarkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, empty, `{"machine": `+machine+`, "eligible": 0, "not_reachable": [], "unchecked": []}`)

	slug := "media"
	other, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, "/other"), MountOnly: true, WriteMarker: true, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: nativeFixturePath(t, "/share/data"), MountOnly: true, WriteMarker: true})
	if err != nil {
		t.Fatal(err)
	}
	disk.markers[nativeFixturePath(t, "/other")] = "fs_04000000000000000000"

	populated, err := service.MachineMarkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertSameJSON(t, populated, `{
		"machine": `+machine+`,
		"eligible": 2,
		"not_reachable": [{
			"filesystem": {"id": "`+other.Resource.ID().String()+`", "slug": "media"},
			"locator": "`+nativeFixtureURI(nativeFixturePath(t, "/other"))+`",
			"reason": "marker_other",
			"marker_id": "fs_04000000000000000000"
		}],
		"unchecked": [{
			"filesystem": {"id": "`+shared.Resource.ID().String()+`", "slug": null},
			"locator": "`+nativeFixtureURI(nativeFixturePath(t, "/share/data"))+`",
			"kind": "network"
		}]
	}`)
}

// assertSameJSON compares the JSON value marshals to with want, both
// decoded, so member order and spacing do not count.
func assertSameJSON(t *testing.T, value any, want string) {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}

	var got, expected any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("JSON = %s, want %s", encoded, want)
	}
}
