// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/usage"
)

func TestVersionFiguresCountedAs(t *testing.T) {
	type owns = map[string]usage.OwnFigures
	figures := &VersionFigures{
		Prefix: "a/",
		Own:    owns{"a/": ownObjects(2), "a/b/": ownObjects(1)},
		Old:    owns{"a/": ownObjects(1)},
	}
	for _, test := range []struct {
		name       string
		registered []string
		stored     owns
		want       bool
	}{
		{"as counted", []string{"a/b/", "a/"}, owns{"a/": ownObjects(1)}, true},
		{"one path fewer", []string{"a/"}, owns{"a/": ownObjects(1)}, false},
		{"another path", []string{"a/", "a/c/"}, owns{"a/": ownObjects(1)}, false},
		{"other totals", []string{"a/", "a/b/"}, owns{"a/": ownObjects(3)}, false},
		{"another path with totals", []string{"a/", "a/b/"}, owns{"a/b/": ownObjects(1)}, false},
	} {
		if got := figures.CountedAs(test.registered, test.stored); got != test.want {
			t.Errorf("%s: %t", test.name, got)
		}
	}
}

// TestVersionFiguresHolderKeeps replaces the range's part of what the
// holder held: every path of the range gains its own totals where the
// holder's newest time can be told, and a path that had none goes without
// them where it can be told only so.
func TestVersionFiguresHolderKeeps(t *testing.T) {
	at := func(day int) *time.Time { return new(time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC)) }
	figures := func(objects int64, newest *time.Time) usage.OwnFigures {
		own := usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: objects}, Newest: newest}
		if newest != nil {
			own.NewestFiles = 1
		}
		return own
	}
	type owns = map[string]usage.OwnFigures
	for _, test := range []struct {
		name    string
		version VersionFigures
		held    usage.OwnFigures
		left    int64
		gains   int
		ok      bool
	}{
		{"nothing of the holder's changed", VersionFigures{Own: owns{"a/": figures(1, at(9))}}, figures(3, at(9)), 3, 1, true},
		{"the newest time told by the path withheld", VersionFigures{
			Own: owns{"a/": figures(1, at(10))}, OldRest: figures(1, at(9)),
		}, figures(3, at(9)), 3, 0, true},
		{"no newest time told", VersionFigures{
			Own: owns{"a/": figures(1, at(8))}, OldRest: figures(1, at(9)),
		}, figures(3, at(9)), 0, 0, false},
		{"more than held", VersionFigures{Own: owns{}, OldRest: figures(4, at(9))}, figures(3, at(9)), 0, 0, false},
	} {
		counted := len(test.version.Own)
		own, gains, ok := test.version.HolderKeeps(test.held)
		if ok != test.ok || ok && (own.Objects != test.left || len(gains) != test.gains) {
			t.Errorf("%s: %+v, gains %v, %t", test.name, own, gains, ok)
		}
		if len(test.version.Own) != counted {
			t.Errorf("%s: the figures changed", test.name)
		}
	}
}

// TestVersionFiguresHolderKeepsItsInput edits the gains it is given, as a
// store may: the figures keep their own totals.
func TestVersionFiguresHolderKeepsItsInput(t *testing.T) {
	figures := &VersionFigures{Own: map[string]usage.OwnFigures{"a/": ownObjects(1)}}
	_, gains, ok := figures.HolderKeeps(ownObjects(3))
	if !ok {
		t.Fatal("the holder's totals cannot be told")
	}
	delete(gains, "a/")
	if len(figures.Own) != 1 {
		t.Error("an edit of the gains changed figures.Own")
	}
}
