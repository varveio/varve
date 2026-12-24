// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

func ownObjects(objects int64) usage.OwnFigures {
	return usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: objects}}
}

func TestRegistrationFiguresAppliesTo(t *testing.T) {
	inventory := extid.Payload{1}
	figures := RegistrationFigures{
		Path: "a/", InventoryID: inventory, ManifestSHA256: "m", Coverage: InventoryCoverageFull,
		Own: map[string]usage.OwnFigures{"a/": ownObjects(1)},
	}
	stamp := FiguresStamp{InventoryID: &inventory, FiguresManifestSHA256: "m", Coverage: InventoryCoverageFull}
	if !figures.AppliesTo(stamp) {
		t.Error("figures of the version counted do not apply")
	}
	other := stamp
	other.FiguresManifestSHA256 = "n"
	if figures.AppliesTo(other) {
		t.Error("figures of another version apply")
	}
	figures.Own = map[string]usage.OwnFigures{"a/b/": ownObjects(1)}
	if figures.AppliesTo(stamp) {
		t.Error("figures without the path's own totals apply")
	}
}

func TestRegistrationFiguresCountedUnder(t *testing.T) {
	for _, test := range []struct {
		name, path string
		read       *string
		want       *string
		ok         bool
	}{
		{"a folder", "a/b/", nil, new("a/b/"), true},
		{"a key", "a/b", nil, nil, true},
		{"the holder", "a/b", new("a/"), new("a/"), true},
		{"the root as holder", "a/b", new(""), nil, false},
	} {
		prefix, ok := RegistrationFigures{Path: test.path, Holder: test.read}.CountedUnder("a/")
		if ok != test.ok || (prefix == nil) != (test.want == nil) || prefix != nil && *prefix != *test.want {
			t.Errorf("%s: got %v, %t", test.name, prefix, ok)
		}
	}
}

func TestRegistrationFiguresHolderKeeps(t *testing.T) {
	type owns = map[string]usage.OwnFigures
	for _, test := range []struct {
		name  string
		read  *string
		own   owns
		under owns
		left  int64
		want  usage.OwnChange
	}{
		{"nothing under", nil, owns{"a/b/": ownObjects(0)}, owns{}, 5, usage.OwnExact},
		{"the same under", nil, owns{"a/b/": ownObjects(0), "a/b/c/": ownObjects(2)}, owns{"a/b/c/": ownObjects(2)}, 5, usage.OwnExact},
		{"one more under", nil, owns{"a/b/": ownObjects(0)}, owns{"a/b/c/": ownObjects(2)}, 0, usage.OwnUnknown},
		{"another under", nil, owns{"a/b/": ownObjects(0), "a/b/c/": ownObjects(2)}, owns{"a/b/d/": ownObjects(9)}, 0, usage.OwnUnknown},
		{"the path itself", nil, owns{"a/b/": ownObjects(0), "a/b/c/": ownObjects(2)}, owns{"a/b/": ownObjects(9)}, 0, usage.OwnUnknown},
		{"other totals under", nil, owns{"a/b/": ownObjects(0), "a/b/c/": ownObjects(2)}, owns{"a/b/c/": ownObjects(3)}, 0, usage.OwnInconsistent},
		{"more than held", nil, owns{"a/b/": ownObjects(6)}, owns{}, 0, usage.OwnInconsistent},
		{"the holder read", new("a/"), owns{"a/b/": ownObjects(2), "a/": ownObjects(3)}, owns{"a/": ownObjects(5)}, 3, usage.OwnExact},
		{"the holder read, otherwise", new("a/"), owns{"a/b/": ownObjects(2), "a/": ownObjects(2)}, owns{"a/": ownObjects(5)}, 0, usage.OwnInconsistent},
	} {
		figures := RegistrationFigures{Path: "a/b/", Holder: test.read, Own: test.own}
		left, change := figures.HolderKeeps("a/", ownObjects(5), test.under)
		if change != test.want || change == usage.OwnExact && left.Objects != test.left {
			t.Errorf("%s: left %d, %v; want %d, %v", test.name, left.Objects, change, test.left, test.want)
		}
	}
}
