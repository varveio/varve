// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"reflect"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// levelRecord is a record whose level figures are figures.
type levelRecord struct {
	Store
	figures storage.LevelFigures
}

func (record levelRecord) LevelFigures(context.Context, extid.StorageID, string, []string) (storage.LevelFigures, error) {
	return record.figures, nil
}

// TestKnownPrefixesFromALevelProfile takes a child prefix's totals from
// its level's stored profile only where the profile names it whole and is
// of the inventory version the page reads, and its estimate only where its
// classes were counted at the page's minimums.
func TestKnownPrefixesFromALevelProfile(t *testing.T) {
	inventory := extid.Payload{7}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, ManifestSHA256: "first"}
	version := storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: "first"}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	named := func(name string, files int64) usage.ProfileChild {
		return usage.ProfileChild{Name: name, ProfileMeasure: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: files, Bytes: 10 * files}}}
	}
	profile := usage.Profile{Children: usage.ProfileChildren{Top: []usage.ProfileChild{named("b/", 2), named("c/", 3)}, Folders: 3}}
	asked := []string{"lvl/b/", "lvl/c/", "lvl/d/"}

	for _, test := range []struct {
		name    string
		figures storage.LevelFigures
		want    []string
	}{
		{"named folders of the version", storage.LevelFigures{Profile: &profile, Version: version}, []string{"lvl/b/", "lvl/c/"}},
		{"a list names some", storage.LevelFigures{Profile: &usage.Profile{Children: usage.ProfileChildren{Top: profile.Children.Top[:1]}}, Version: version}, []string{"lvl/b/"}},
		{"another version", storage.LevelFigures{Profile: &profile, Version: storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: "second"}}, nil},
		{"no profile", storage.LevelFigures{}, nil},
	} {
		s := newTestService(levelRecord{figures: test.figures}, Readers{}, nil)
		known, err := s.knownPrefixes(t.Context(), id, "lvl/", handle, asked, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := slices.Sorted(func(yield func(string) bool) {
			for path := range known {
				if !yield(path) {
					return
				}
			}
		})
		if !reflect.DeepEqual(got, test.want) && !(len(got) == 0 && len(test.want) == 0) {
			t.Errorf("%s: known %q, want %q", test.name, got, test.want)
		}
		if prefix, ok := known["lvl/c/"]; ok && (prefix.subtree.Files != 3 || prefix.subtree.SizeBytes == nil || *prefix.subtree.SizeBytes != 30) {
			t.Errorf("%s: lvl/c/ = %+v, want 3 files of 30 bytes", test.name, prefix.subtree)
		}
	}

	// Classes counted at a minimum other than the page's give the counts
	// and no estimate.
	region := "us-east-1"
	cost, err := bucketContentsCost(storage.BucketRecord{Provider: storage.BucketProviderS3, Options: map[string]string{"region": region}})
	if err != nil || cost == nil {
		t.Fatalf("cost = %v, %v", cost, err)
	}
	other := profile
	other.Children.Top = []usage.ProfileChild{named("b/", 2)}
	other.Children.Top[0].Classes = []usage.ProfileClass{{StorageClass: "STANDARD_IA", Files: 2, Bytes: 20, MinimumBytes: 1}}
	s := newTestService(levelRecord{figures: storage.LevelFigures{Profile: &other, Version: version}}, Readers{}, nil)
	known, err := s.knownPrefixes(t.Context(), id, "lvl/", handle, asked, cost)
	if prefix, ok := known["lvl/b/"]; err != nil || !ok || prefix.subtree.Files != 2 || prefix.cost != nil {
		t.Fatalf("lvl/b/ counted at another minimum = %+v, %v, want its counts and no estimate", prefix, err)
	}
}

// Each child is priced on its own: one counted at another minimum loses
// its own estimate alone, and one holding an object of no length has
// none, as a sum of it gives none.
func TestKnownPrefixesPriceEachChild(t *testing.T) {
	inventory := extid.Payload{7}
	handle := storage.InventoryHandleRecord{InventoryID: &inventory, ManifestSHA256: "first"}
	version := storage.InventoryVersion{InventoryID: inventory, ManifestSHA256: "first"}
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	region := "us-east-1"
	cost, err := bucketContentsCost(storage.BucketRecord{Provider: storage.BucketProviderS3, Options: map[string]string{"region": region}})
	if err != nil || cost == nil {
		t.Fatalf("cost = %v, %v", cost, err)
	}
	child := func(name, class string, minimum, files, unsized int64) usage.ProfileChild {
		count := usage.ProfileCount{Files: files, Bytes: 100 * (files - unsized), UnsizedFiles: unsized}
		return usage.ProfileChild{Name: name, ProfileMeasure: usage.ProfileMeasure{ProfileCount: count}, Classes: []usage.ProfileClass{
			{StorageClass: class, Files: files, Bytes: count.Bytes, UnsizedFiles: unsized, BillableBytes: count.Bytes, MinimumBytes: minimum},
		}}
	}
	minimum := cost.prices.ClassMinimums()["STANDARD"]
	profile := usage.Profile{Children: usage.ProfileChildren{Folders: 3, Top: []usage.ProfileChild{
		child("a/", "STANDARD", minimum, 2, 0),
		child("u/", "STANDARD", minimum, 2, 1),
		child("z/", "STANDARD_IA", minimum+1, 2, 0),
	}}}
	s := newTestService(levelRecord{figures: storage.LevelFigures{Profile: &profile, Version: version}}, Readers{}, nil)
	known, err := s.knownPrefixes(t.Context(), id, "", handle, []string{"a/", "u/", "z/"}, cost)
	if err != nil {
		t.Fatal(err)
	}
	if known["a/"].cost == nil || known["u/"].cost != nil || known["z/"].cost != nil || known["u/"].subtree.Files != 2 || known["z/"].subtree.Files != 2 {
		t.Errorf("a/ %+v, u/ %+v, z/ %+v; want an estimate for a/ alone, and every count", known["a/"], known["u/"], known["z/"])
	}
}
