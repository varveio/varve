// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// An automatic registration is a folder that is not registered where a
// request asks for registered paths (pathcond.RegistrationMethod), whichever
// rule made it: a write to registered paths only writes nothing to it, a
// list in any order leaves it out unless asked, and the nearest registered
// path above a place passes over it.
func TestAnAutomaticRegistrationIsNotRegistered(t *testing.T) {
	tests := []struct {
		name  string
		check func(*testing.T, figuresRecord)
	}{
		{"a write to registered paths only", func(t *testing.T, record figuresRecord) {
			write := storage.RegistrationWrite{Path: "y/", Input: storage.RegisterPathInput{OnlyIfRegistered: true, Tags: map[string]string{"team": "x"}}}
			results, err := record.store.ApplyRegistrations(t.Context(), record.id, []storage.RegistrationWrite{write}, record.listed)
			if err != nil || results[0].Err != nil || results[0].Created || results[0].MetadataChanged {
				t.Errorf("write = %+v, %v; want nothing written", results, err)
			}
			if got := queryLines(t, record.store.db, "SELECT registration_method FROM paths WHERE path = 'y/'"); !slices.Equal(got, []string{"parent"}) {
				t.Errorf("y/ registered %q, want as a parent still", got)
			}
		}},
		{"a list by a figure", func(t *testing.T, record figuresRecord) {
			page, err := record.store.ListPaths(t.Context(), storage.PathList{Storage: record.id, Sort: storage.PathSortSizeBytes, Limit: 10})
			want := []string{"", "a/", "a/b/", "a/b/c/", "x/"}
			if got := sortedPaths(page.Records); err != nil || !slices.Equal(got, want) || page.Total != int64(len(want)) {
				t.Errorf("list = %q, total %d, %v; want %q", got, page.Total, err, want)
			}
		}},
		{"the nearest registered path above", func(t *testing.T, record figuresRecord) {
			if got, err := record.store.NearestRegisteredAncestor(t.Context(), record.id.Owner(), "y/z/"); err != nil || got != "" {
				t.Errorf("nearest above y/z/ = %q, %v; want the root", got, err)
			}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			record := newFiguresRecord(t)
			publication := record.automaticPublication(t, []string{"y/"}, nil)
			publication.Register["y/"] = storage.RegisteredAsParent
			if _, err := record.store.PublishFigures(t.Context(), publication); err != nil {
				t.Fatal(err)
			}
			test.check(t, record)
		})
	}
}
