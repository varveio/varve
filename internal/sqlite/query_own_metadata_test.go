// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"
	"time"

	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
)

// parsedQuery is a query of text over every storage, leaving automatic
// registrations out, with the members these tests use (tags, direct and
// missing tags, condition) set as the server sets them; the server sets
// others too.
func parsedQuery(t *testing.T, text string) storage.PathQuery {
	t.Helper()
	request := storage.PathQuery{Limit: 200, SortField: storage.PathQuerySortPath}
	request.Filter.LeaveOutAutomatic = true
	if text == "" {
		return request
	}
	query, err := pathquery.Parse(text, time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	request.Tags = query.Tags
	request.Filter.DirectTags = query.Direct
	request.Filter.TagsMissing = query.Missing
	if query.Condition != nil { // a nil *Condition in the interface would not be nil
		request.Filter.Condition = query.Condition
	}
	return request
}

// A filter that requires a tag or an attribute on the path itself, under
// a key of its own, matches no automatic registration; a tag it inherits,
// a key of Varve's own or a test it can miss leaves the count to a read.
func TestNeedsOwnMetadata(t *testing.T) {
	for text, want := range map[string]bool{
		"@nextflow.started:*":                         true,
		"@duration:>60":                               true,
		"@a:1..5":                                     true,
		"(@a:1 @b:2)":                                 true,
		"folder.kind:task @peak:*":                    true,
		"direct:team:keep":                            true,
		"(a:1 OR b:2) @started:*":                     true,
		"direct:varve.source:x direct:team:keep":      true,
		"@varve.inventory_id:* @duration:>60":         true,
		"direct:varve:x":                              true,
		"@varve:*":                                    true,
		"(direct:k:a OR direct:k:b) team:keep @run:*": true,
		"team:keep":                                   false,
		"@a:* OR @b:*":                                false,
		"-@note:*":                                    false,
		"-(@a:* @b:*)":                                false,
		"-direct:team:keep":                           false,
		"-direct:team:*":                              false,
		"@varve.inventory_id:*":                       false,
		"direct:varve.source:x":                       false,
		"path:rnasplice/results-dev/":                 false,
		"data.kind:*":                                 false,
		"(direct:k:a OR direct:k:b) team:keep":        false,
		"(direct:k:a OR direct:k:b) -@nextflow.run:*": false,
	} {
		if got := needsOwnMetadata(parsedQuery(t, text).Filter); got != want {
			t.Errorf("needsOwnMetadata(%q) = %t, want %t", text, got, want)
		}
	}
}

// A list and a grouped query leave out, and count, the same automatic
// registrations, by whichever way each counts them: a list by a second
// read or by needsOwnMetadata, a grouped query as it reads its members.
// v/ carries keys of Varve's own, which make no registration manual.
func TestListedAndGroupedQueriesCountTheSameAutomatic(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.automaticPublication(t, []string{"a/z/", "d/", "t/", "v/"}, nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := record.store.RegisterPath(t.Context(), record.id, "a/", map[string]string{"team": "keep"}, record.listed); err != nil {
		t.Fatal(err)
	}
	execAll(t, record.store.db, "INSERT INTO path_tags (storage_pk, path, key, value) SELECT storage_pk, 'v/', 'varve.kind', 'x' FROM storage_resources")
	execAll(t, record.store.db, "INSERT INTO path_attributes (storage_pk, path, key, value_json) SELECT storage_pk, 'v/', 'varve.note', '1' FROM storage_resources")
	if got := queryLines(t, record.store.db, "SELECT path FROM paths WHERE registration_method <> 'manual' ORDER BY path"); len(got) != 4 {
		t.Fatalf("automatic = %q, want a/z/, d/, t/ and v/", got)
	}

	for text, want := range map[string]int64{
		"":                                  4,
		"team:keep":                         1, // a/z/ inherits it
		"direct:team:keep":                  0,
		"-direct:team:keep":                 4,
		"direct:varve.kind:x":               1,
		"@varve.note:*":                     1,
		"@varve.note:* direct:varve.kind:x": 1,
		"@n:*":                              0,
		"team:keep OR direct:varve.kind:x":  2,
	} {
		for _, summary := range []bool{false, true} {
			request := parsedQuery(t, text)
			request.Summary = summary
			result, err := record.store.QueryPaths(t.Context(), request)
			if err != nil {
				t.Fatalf("%q (summary %t): %v", text, summary, err)
			}
			if result.OmittedAutomatic != want {
				t.Errorf("%q (summary %t) left out %d, want %d", text, summary, result.OmittedAutomatic, want)
			}
		}
	}

	// Grouped by a key, with and without the key's own filter left out of
	// its groups (group_unfiltered): a row admitted only to that key's
	// groups matches less than the whole filter, and is not counted.
	for _, test := range []struct {
		text       string
		unfiltered []string
		want       int64
	}{
		{"team:keep", nil, 1},
		{"team:keep", []string{"team"}, 1},
		{"team:k*", []string{"team"}, 1},
		{"-team:*", []string{"team"}, 3},
		{"direct:team:keep", []string{"team"}, 0},
		{"direct:varve.kind:x", []string{"varve.kind"}, 1},
		{"team:keep team:other", []string{"team"}, 0},
	} {
		for _, items := range []bool{true, false} {
			request := parsedQuery(t, test.text)
			request.GroupKeys = []string{"team", "varve.kind"}
			request.GroupUnfilteredKeys = test.unfiltered
			request.SkipItems = !items
			result, err := record.store.QueryPaths(t.Context(), request)
			if err != nil {
				t.Fatalf("%q grouped (unfiltered %v): %v", test.text, test.unfiltered, err)
			}
			if result.OmittedAutomatic != test.want {
				t.Errorf("%q grouped (unfiltered %v, items %t) left out %d, want %d", test.text, test.unfiltered, items, result.OmittedAutomatic, test.want)
			}
			// An automatic registration inside a match adds its totals as a
			// folder that is not registered (addInside); none is a match.
			for _, member := range result.GroupMembers {
				if member.Automatic && !(member.Inside && member.AsFolder) {
					t.Errorf("%q grouped: automatic %s is a match", test.text, member.Path)
				}
			}
		}
	}
}
