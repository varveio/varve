// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"

	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// Figures read for a path from the keys of the registered path above it
// with own totals, a/, when another with own totals, a/b/, has come between
// the two, are not written, whether given with the registration or after
// it: the path is registered with no own totals, every other path keeps its
// own, and the figures stay complete. Each Own map shape would pass
// HolderKeeps if the holder-mismatch guard were removed (CountedUnder or
// publishRegistration).
func TestFiguresReadUnderAnotherHolderLeaveThePathUncounted(t *testing.T) {
	for _, later := range []bool{false, true} {
		when := "with the registration"
		if later {
			when = "after it"
		}
		for _, shape := range []struct {
			name string
			own  func(one usage.OwnFigures) map[string]usage.OwnFigures
		}{
			{
				name: "matching actual holder subtree",
				own: func(one usage.OwnFigures) map[string]usage.OwnFigures {
					return map[string]usage.OwnFigures{"a/b/": one, "a/b/c/": one, "a/b/d/": one}
				},
			},
			{
				name: "matching stated holder subtree",
				own: func(one usage.OwnFigures) map[string]usage.OwnFigures {
					return map[string]usage.OwnFigures{"a/": one, "a/b/": one, "a/b/c/": one, "a/b/d/": one}
				},
			},
			{
				name: "path alone",
				own: func(one usage.OwnFigures) map[string]usage.OwnFigures {
					return map[string]usage.OwnFigures{"a/b/d/": one}
				},
			},
		} {
			t.Run(when+"/"+shape.name, func(t *testing.T) {
				record := newFiguresRecord(t)
				record.publish(t)
				// Give a/b/ two objects (= AddOwn(one, one)) so that
				// HolderKeeps would accept the mismatched figures if the
				// holder guard were removed.
				execAll(t, record.store.db,
					"UPDATE paths SET own_file_count = 2, own_size_bytes = 20, own_newest_files = 2 WHERE path = 'a/b/'",
					"UPDATE path_storage_class_totals SET file_count = 2, size_bytes = 20, billable_bytes = 20 WHERE path_pk = (SELECT path_pk FROM paths WHERE path = 'a/b/')")
				before := record.ownTotals(t)

				one := record.publication(record.source(t)).Figures.Paths["a/"]
				holder := "a/"
				figures := storage.RegistrationFigures{
					Path: "a/b/d/", Holder: &holder, InventoryID: record.inventory, ManifestSHA256: firstManifest, Coverage: storage.InventoryCoverageFull,
					Own:     shape.own(one.Own),
					Profile: one.Profile,
				}
				write := storage.RegistrationWrite{Path: figures.Path}
				if !later {
					write.Figures = &figures
				}
				results, err := record.store.ApplyRegistrationsAtomically(t.Context(), record.id, []storage.RegistrationWrite{write}, record.listed)
				if err != nil || len(results) != 1 || !results[0].Created {
					t.Fatalf("register a/b/d/ = (%+v, %v), want it created", results, err)
				}
				if later {
					if err := record.store.PublishRegistrationFigures(t.Context(), record.id, figures); err != nil {
						t.Fatal(err)
					}
				}

				wantStored(t, record, figurePaths, figurePaths, figurePaths, true)
				wantLines(t, "own totals", record.ownTotals(t), before)
				if source := record.source(t); !source.Complete || len(source.Uncounted) != 1 || !source.Uncounted["a/b/d/"] {
					t.Errorf("source complete %t, uncounted %v; want complete with a/b/d/ alone uncounted", source.Complete, source.Uncounted)
				}
			})
		}
	}
}

// A batch of registrations, each in its own transaction, whose receipts
// cannot be read once they are written fails as a whole, with no result,
// and keeps every write: the paths are registered with their tags, with no
// own totals under figures still complete. The same batch again finds them
// registered and changes nothing.
func TestABatchWhoseReceiptsCannotBeReadKeepsItsRegistrations(t *testing.T) {
	record := newFiguresRecord(t)
	record.publish(t)
	// No statement can write a row that no read takes, so the checks are off.
	record.store.db.SetMaxOpenConns(1)
	execAll(t, record.store.db, "PRAGMA ignore_check_constraints = ON")
	const unreadable = `observed_kind = 'absent', observation_coverage = 'full', observation_source = 'live', observed_at = 0, current_through_at = 0, observation_details = '{"io_error_count": -1}'`
	// Registering y/ makes the row of z/, already written, unreadable.
	execAll(t, record.store.db, "CREATE TRIGGER unreadable_receipt AFTER INSERT ON paths WHEN NEW.path = 'y/' BEGIN UPDATE paths SET "+unreadable+" WHERE path = 'z/'; END")

	tagged := func(value string) storage.RegisterPathInput {
		return storage.RegisterPathInput{Tags: map[string]string{"team": value}}
	}
	writes := []storage.RegistrationWrite{{Path: "z/", Input: tagged("ops")}, {Path: "y/", Input: tagged("lab")}}
	results, err := record.store.ApplyRegistrations(t.Context(), record.id, writes, record.listed)
	if err == nil || results != nil {
		t.Fatalf("ApplyRegistrations = (%+v, %v), want an error and no result", results, err)
	}

	execAll(t, record.store.db, "DROP TRIGGER unreadable_receipt", "UPDATE paths SET observed_kind = NULL, observation_coverage = NULL, observation_source = NULL, observed_at = NULL, current_through_at = NULL, observation_details = NULL WHERE path = 'z/'")
	for path, team := range map[string]string{"z/": "ops", "y/": "lab"} {
		state, err := record.store.GetMetadataState(t.Context(), record.id.Owner(), path)
		if err != nil || state.Registration == nil || !state.Registration.RegisteredAt.Equal(record.listed) {
			t.Fatalf("%s = (%+v, %v), want it registered at %v", path, state.Registration, err, record.listed)
		}
		requireTag(t, state, "team", team, path)
	}
	wantStored(t, record, figurePaths, figurePaths, figurePaths, true)
	if source := record.source(t); len(source.Uncounted) != 2 || !source.Uncounted["y/"] || !source.Uncounted["z/"] {
		t.Errorf("uncounted = %v, want y/ and z/", source.Uncounted)
	}

	again, err := record.store.ApplyRegistrations(t.Context(), record.id, writes, record.listed)
	if err != nil || len(again) != 2 {
		t.Fatalf("ApplyRegistrations again = (%+v, %v)", again, err)
	}
	for index, result := range again {
		if result.Err != nil || result.Created || result.MetadataChanged {
			t.Errorf("result %d of the same batch = %+v, want nothing changed", index, result)
		}
	}
}
