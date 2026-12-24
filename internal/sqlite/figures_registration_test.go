// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// TestRegistrationPublishesItsFiguresOrNone registers a path of a Bucket
// whose figures are complete, a/b/ owning 3 objects of 10 bytes, 2 of them
// modified last, with the figures read for it, and checks what the write
// keeps: the path's figures, with a/b/ giving up those objects; or none
// for the path, where what a/b/ keeps cannot be told, or the paths under
// it are not those the read counted; or figures no longer complete, where
// the read and the record disagree on the same objects. The row exact takes
// one of the two objects modified last, where the conformance suite's
// registrations take older ones.
func TestRegistrationPublishesItsFiguresOrNone(t *testing.T) {
	standard := func(objects, minimum int64) []usage.OwnClass {
		return []usage.OwnClass{{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}}, Billable: 10 * objects}, Minimum: minimum}}
	}
	own := func(objects, newest int64, at time.Time) usage.OwnFigures {
		return usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}, Newest: &at, NewestFiles: newest, Classes: standard(objects, 0)}
	}
	tests := []struct {
		name     string
		path     string
		own      func(listed time.Time) map[string]usage.OwnFigures
		counted  bool
		complete bool
		holder   string
	}{
		{
			name: "exact",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/b/d/": own(1, 1, listed)}
			},
			counted:  true,
			complete: true,
			holder:   "2 20 1",
		},
		{
			name: "older objects",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/b/d/": own(1, 1, listed.Add(-time.Hour))}
			},
			counted:  true,
			complete: true,
			holder:   "2 20 2",
		},
		{
			name: "every object modified last",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/b/d/": own(2, 2, listed)}
			},
			complete: true,
			holder:   "3 30 2",
		},
		{
			name: "another minimum",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				figures := own(1, 1, listed)
				figures.Classes = standard(1, 128)
				return map[string]usage.OwnFigures{"a/b/d/": figures}
			},
			complete: true,
			holder:   "3 30 2",
		},
		{
			name: "another path under it",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/b/d/": own(1, 1, listed), "a/b/d/e/": own(1, 1, listed)}
			},
			complete: true,
			holder:   "3 30 2",
		},
		{
			name: "more objects than the path above holds",
			path: "a/b/d/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/b/d/": own(4, 2, listed)}
			},
			complete: false,
			holder:   "3 30 2",
		},
		{
			name: "other figures of a path under it",
			path: "a/",
			own: func(listed time.Time) map[string]usage.OwnFigures {
				return map[string]usage.OwnFigures{"a/": own(1, 1, listed), "a/b/": own(3, 2, listed), "a/b/c/": own(2, 1, listed)}
			},
			complete: false,
			holder:   "3 30 2",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			record := newFiguresRecord(t)
			if test.path == "a/" {
				unregister(t, record, "a/")
			}
			record.publish(t)
			execAll(t, record.store.db,
				"UPDATE paths SET own_file_count = 3, own_size_bytes = 30, own_newest_files = 2 WHERE path = 'a/b/'",
				"UPDATE path_own_classes SET object_count = 3, size_bytes = 30, billable_bytes = 30 WHERE path = 'a/b/'")

			figures := &storage.RegistrationFigures{
				Path: test.path, InventoryID: record.inventory, ManifestSHA256: firstManifest, Coverage: storage.InventoryCoverageFull,
				Own:      test.own(record.listed),
				Profile:  usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}},
				Patterns: []byte(`{"format":1}`), Rules: []byte(`{"rules":[]}`), RulesFormat: 1,
			}
			write := storage.RegistrationWrite{Path: test.path, Figures: figures}
			if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{write}, record.listed); err != nil {
				t.Fatal(err)
			}

			ownPaths, _, profiles, complete := record.stored(t)
			if complete != test.complete || slices.Contains(ownPaths, test.path) != test.counted || slices.Contains(profiles, test.path) != test.counted {
				t.Errorf("complete %t, own %q, profiles %q; want complete %t and %s counted %t", complete, ownPaths, profiles, test.complete, test.path, test.counted)
			}
			if got := queryLines(t, record.store.db, "SELECT own_file_count || ' ' || own_size_bytes || ' ' || own_newest_files FROM paths WHERE path = 'a/b/'"); !slices.Equal(got, []string{test.holder}) {
				t.Errorf("own totals of a/b/ = %q, want %q", got, test.holder)
			}
			rules := queryLines(t, record.store.db, "SELECT path FROM path_pattern_rules WHERE path = '"+test.path+"'")
			if (len(rules) == 1) != test.counted {
				t.Errorf("rules of %s = %q, want them stored %t", test.path, rules, test.counted)
			}
		})
	}
}

// TestPublishRegistrationFiguresOrNone registers a/b/d/ with no figures
// under a/b/, which owns 3 objects of 10 bytes, 2 of them modified last,
// and then publishes figures read for it: they are written, with a/b/
// giving up the object; or nothing is, where the figures are not complete,
// the path was unregistered in between, or it has own totals already; or
// the figures are no longer complete, where the read and the record
// disagree on the same objects.
func TestPublishRegistrationFiguresOrNone(t *testing.T) {
	own := func(objects, newest int64, at time.Time) usage.OwnFigures {
		class := usage.OwnClass{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}}, Billable: 10 * objects}}
		return usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}, Newest: &at, NewestFiles: newest, Classes: []usage.OwnClass{class}}
	}
	tests := []struct {
		name     string
		before   func(t *testing.T, record figuresRecord, publish func())
		objects  int64
		counted  bool
		complete bool
		holder   string
	}{
		{
			name: "figures not complete",
			before: func(t *testing.T, record figuresRecord, _ func()) {
				execAll(t, record.store.db, "UPDATE inventory_handles SET figures_registration_generation = figures_registration_generation - 1")
			},
			objects: 1, holder: "3 30 2",
		},
		{
			name:    "unregistered in between",
			before:  func(t *testing.T, record figuresRecord, _ func()) { unregister(t, record, "a/b/d/") },
			objects: 1, complete: true, holder: "3 30 2",
		},
		{
			name:    "own totals already",
			before:  func(_ *testing.T, _ figuresRecord, publish func()) { publish() },
			objects: 1, counted: true, complete: true, holder: "2 20 1",
		},
		{name: "more objects than the path above holds", objects: 4, holder: "3 30 2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			record := newFiguresRecord(t)
			record.publish(t)
			execAll(t, record.store.db,
				"UPDATE paths SET own_file_count = 3, own_size_bytes = 30, own_newest_files = 2 WHERE path = 'a/b/'",
				"UPDATE path_own_classes SET object_count = 3, size_bytes = 30, billable_bytes = 30 WHERE path = 'a/b/'")
			if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{{Path: "a/b/d/"}}, record.listed); err != nil {
				t.Fatal(err)
			}

			figures := storage.RegistrationFigures{
				Path: "a/b/d/", InventoryID: record.inventory, ManifestSHA256: firstManifest, Coverage: storage.InventoryCoverageFull,
				Own:     map[string]usage.OwnFigures{"a/b/d/": own(test.objects, min(test.objects, 2), record.listed)},
				Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}},
			}
			publish := func() {
				t.Helper()
				if err := record.store.PublishRegistrationFigures(t.Context(), record.id, figures); err != nil {
					t.Fatal(err)
				}
			}
			if test.before != nil {
				test.before(t, record, publish)
			}
			publish()

			ownPaths, _, _, complete := record.stored(t)
			if complete != test.complete || slices.Contains(ownPaths, "a/b/d/") != test.counted {
				t.Errorf("complete %t, own %q; want complete %t and a/b/d/ counted %t", complete, ownPaths, test.complete, test.counted)
			}
			if got := queryLines(t, record.store.db, "SELECT own_file_count || ' ' || own_size_bytes || ' ' || own_newest_files FROM paths WHERE path = 'a/b/'"); !slices.Equal(got, []string{test.holder}) {
				t.Errorf("own totals of a/b/ = %q, want %q", got, test.holder)
			}
		})
	}
}

// TestPublishRegistrationFiguresOfOtherPathsIsNone registers a/b/d/ with
// no figures under a/b/, which owns 3 objects, and publishes figures read
// for it from a/b/ that count a/b/ with other totals than the record and
// a/b/e/, which is not registered, in place of a/b/c/: the paths counted
// are not the record's, so nothing is written and the figures stay
// complete, never cleared for the totals of a/b/, whichever of the two the
// comparison meets first. Map order is random, so the publication is
// repeated: a comparison that met a/b/ first even once would clear them.
func TestPublishRegistrationFiguresOfOtherPathsIsNone(t *testing.T) {
	own := func(objects int64, at time.Time) usage.OwnFigures {
		class := usage.OwnClass{ClassGroup: usage.ClassGroup{Group: usage.Group{Label: "STANDARD", Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}}, Billable: 10 * objects}}
		return usage.OwnFigures{Measure: usage.Measure{Objects: objects, Bytes: 10 * objects}, Newest: &at, NewestFiles: objects, Classes: []usage.OwnClass{class}}
	}
	record := newFiguresRecord(t)
	record.publish(t)
	execAll(t, record.store.db,
		"UPDATE paths SET own_file_count = 3, own_size_bytes = 30, own_newest_files = 2 WHERE path = 'a/b/'",
		"UPDATE path_own_classes SET object_count = 3, size_bytes = 30, billable_bytes = 30 WHERE path = 'a/b/'")
	if _, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{{Path: "a/b/d/"}}, record.listed); err != nil {
		t.Fatal(err)
	}

	holder := "a/b/"
	figures := storage.RegistrationFigures{
		Path: "a/b/d/", Holder: &holder, InventoryID: record.inventory, ManifestSHA256: firstManifest, Coverage: storage.InventoryCoverageFull,
		Own:     map[string]usage.OwnFigures{"a/b/d/": own(1, record.listed), "a/b/": own(5, record.listed), "a/b/e/": own(1, record.listed)},
		Profile: usage.Profile{Total: usage.ProfileMeasure{ProfileCount: usage.ProfileCount{Files: 1, Bytes: 10}}},
	}
	for range 64 {
		if err := record.store.PublishRegistrationFigures(t.Context(), record.id, figures); err != nil {
			t.Fatal(err)
		}
	}

	ownPaths, _, _, complete := record.stored(t)
	if !complete || slices.Contains(ownPaths, "a/b/d/") {
		t.Errorf("complete %t, own %q; want complete and a/b/d/ not counted", complete, ownPaths)
	}
	if got := queryLines(t, record.store.db, "SELECT own_file_count || ' ' || own_size_bytes || ' ' || own_newest_files FROM paths WHERE path = 'a/b/'"); !slices.Equal(got, []string{"3 30 2"}) {
		t.Errorf("own totals of a/b/ = %q, want %q", got, "3 30 2")
	}
}
