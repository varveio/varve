// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// BenchmarkVersionCarriesProfiles measures publishing a whole new version
// of the inventory in use of a Bucket with 10,000 registered folders, each
// version replacing the keys of the same folder, with no stored figures
// ("none") and with figures and a profile of every folder's subtree stored
// ("stored"), of which about 10,000 survive each version. The difference
// is what the stored figures add to a version: deleting those around the
// folder, and carrying the rest, not the carry statement alone.
func BenchmarkVersionCarriesProfiles(b *testing.B) {
	var paths []string
	for top := range 100 {
		paths = append(paths, fmt.Sprintf("d%03d/", top))
		for sub := range 99 {
			paths = append(paths, fmt.Sprintf("d%03d/s%02d/", top, sub))
		}
	}
	for _, profiles := range []string{"none", "stored"} {
		b.Run(profiles, func(b *testing.B) {
			store, id := childrenFixture(b, extid.Bucket, paths)
			listed := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
			inventory := extid.Payload{0xa1}
			putExternalInUse(b, store, id, inventory, benchManifest(0), listed)
			if profiles == "stored" {
				publishBenchProfiles(b, store, id)
			}

			size := int64(10)
			prefix := storage.ObservationRecord{Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, Bytes: size, SizeBytes: &size}}
			version := 0
			for b.Loop() {
				walked := listed.Add(time.Duration(version+1) * time.Minute)
				update := storage.InventoryVersionUpdate{
					Expected:       storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: benchManifest(version)},
					ManifestSHA256: benchManifest(version + 1),
					PublishedAt:    walked,
					Totals:         storage.InventoryTotals{ObjectCount: new(int64(0))},
					Coverage:       storage.InventoryCoverageFull,
					Read: storage.PathRead{
						StorageID: id,
						Path:      "d000/s00/",
						Source:    storage.ObservationSourceLive,
						BeganAt:   walked,
						EndedAt:   walked,
						Captured:  map[string]bool{"d000/s00/": true},
						Found:     map[string]storage.ObservationRecord{"d000/s00/": prefix},
					},
					Ancestors:   []storage.AncestorObservation{{Path: "d000/", Record: prefix}, {Path: "", Record: prefix}},
					KeepsOthers: true,
				}
				if _, err := store.PublishInventoryVersion(b.Context(), id, update); err != nil {
					b.Fatal(err)
				}
				version++
			}
		})
	}
}

func benchManifest(version int) string {
	return fmt.Sprintf("%064x", version)
}

// publishBenchProfiles publishes figures of every registered path of id,
// each with a profile of the size a folder of a large Bucket has: a few
// dozen child folders, extensions and months.
func publishBenchProfiles(b *testing.B, store *Store, id extid.StorageID) {
	b.Helper()
	source, err := store.FiguresSource(b.Context(), id)
	if err != nil {
		b.Fatal(err)
	}
	random := rand.New(rand.NewPCG(1, 2))
	figures := usage.Figures{Paths: map[string]usage.PathFigures{}}
	for _, path := range source.Paths {
		figures.Paths[path] = usage.PathFigures{Profile: benchProfile(random)}
	}
	_, err = store.PublishFigures(b.Context(), storage.FiguresPublication{
		StorageID:      id,
		InventoryID:    *source.Handle.InventoryID,
		ManifestSHA256: source.Handle.ManifestSHA256,
		Generation:     source.Generation,
		Coverage:       source.Coverage,
		Figures:        figures,
		Read:           storage.PathRead{StorageID: id, Captured: map[string]bool{}, KeepUncaptured: true},
	})
	if err != nil {
		b.Fatal(err)
	}
	var bytes int64
	if err := store.db.QueryRow("SELECT sum(length(profile)) FROM path_profiles").Scan(&bytes); err != nil {
		b.Fatal(err)
	}
	b.Logf("%d stored profiles, %d bytes each on average", len(source.Paths), bytes/int64(len(source.Paths)))
}

// benchProfile is a profile of 40 child folders, 12 sizes, 10 ages, 24
// extensions, 36 months and 2 classes, with counts that do not repeat.
func benchProfile(random *rand.Rand) usage.Profile {
	group := func(label string) usage.ProfileGroup {
		return usage.ProfileGroup{Label: label, Files: random.Int64N(1e6), Bytes: random.Int64N(1e12)}
	}
	class := func(name string) usage.ProfileClass {
		files, bytes := random.Int64N(1e6), random.Int64N(1e12)
		return usage.ProfileClass{StorageClass: name, Files: files, Bytes: bytes, BillableBytes: bytes + random.Int64N(1e6), FilesAtMinimum: random.Int64N(files + 1), MinimumBytes: 131072}
	}
	newest := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).Add(-time.Duration(random.Int64N(1e6)) * time.Second)
	profile := usage.Profile{
		Reference: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Total:     usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: random.Int64N(1e7), Bytes: random.Int64N(1e13)}, LastModifiedAt: &newest},
		Direct:    usage.ProfileDirect{ProfileCount: usage.ProfileCount{Files: random.Int64N(100), Bytes: random.Int64N(1e9)}, Classes: []usage.ProfileClass{class("STANDARD")}},
		Classes:   []usage.ProfileClass{class("STANDARD"), class("STANDARD_IA")},
	}
	for band := range 12 {
		profile.Sizes = append(profile.Sizes, group(fmt.Sprintf("size-%d", band)))
	}
	for band := range 10 {
		profile.Ages = append(profile.Ages, group(fmt.Sprintf("age-%d", band)))
	}
	for extension := range 24 {
		profile.Extensions.Top = append(profile.Extensions.Top, group(fmt.Sprintf("ext%d", extension)))
	}
	profile.Extensions.Distinct = 24
	for month := range 36 {
		profile.Months = append(profile.Months, group(time.Date(2023, time.Month(month+1), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")))
	}
	for child := range 40 {
		at := newest.Add(-time.Duration(random.Int64N(1e7)) * time.Second)
		profile.Children.Top = append(profile.Children.Top, usage.ProfileChild{
			Name:           fmt.Sprintf("part-%05d/", random.IntN(1e5)),
			ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: random.Int64N(1e5), Bytes: random.Int64N(1e11)}, LastModifiedAt: &at},
			Classes:        []usage.ProfileClass{class("STANDARD")},
		})
		profile.Children.Folders = int64(child + 1)
	}
	return profile
}
