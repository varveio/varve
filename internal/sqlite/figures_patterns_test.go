// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// patternPublication is a publication with a stored summary beside every
// profile and rules for a/ and x/.
func (record figuresRecord) patternPublication(source storage.FiguresSource) storage.FiguresPublication {
	publication := record.publication(source)
	publication.Patterns = map[string][]byte{}
	for path := range publication.Figures.Paths {
		publication.Patterns[path] = []byte(`{"format":1,"path":"` + path + `"}`)
	}
	publication.Rules = map[string][]byte{"a/": []byte(`{"format":1}`), "x/": []byte(`{"format":1}`)}
	publication.RulesFormat = 1
	return publication
}

func (record figuresRecord) rules(t *testing.T) []string {
	t.Helper()
	got, err := record.store.PatternRules(t.Context(), record.id)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(func(yield func(string) bool) {
		for path := range got {
			if !yield(path) {
				return
			}
		}
	})
}

// A publication writes each path's patterns beside its profile and replaces
// the storage's rules; the patterns are read while the figures are
// complete, and go with the profiles. A registration leaves both, still
// complete, and unregistering a path removes its rules alone; another inventory in use
// clears the patterns with the profiles and leaves the rules.
func TestPublishFiguresStoresPatternsAndRules(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.patternPublication(record.source(t))); err != nil {
		t.Fatal(err)
	}
	layouts, err := record.store.StoredPatterns(t.Context(), record.id, "a/")
	if err != nil || !layouts.Complete || string(layouts.Summary) != `{"format":1,"path":"a/"}` {
		t.Fatalf("patterns of a/ = %+v, %v", layouts, err)
	}
	if got := record.rules(t); !slices.Equal(got, []string{"a/", "x/"}) {
		t.Fatalf("rules = %v", got)
	}

	record.register(t, "a/b/d/")
	if layouts, err = record.store.StoredPatterns(t.Context(), record.id, "a/"); err != nil || !layouts.Complete || layouts.Summary == nil {
		t.Fatalf("after a registration, patterns of a/ = %+v, %v", layouts, err)
	}
	unregister(t, record, "x/")
	if got := record.rules(t); !slices.Equal(got, []string{"a/"}) {
		t.Fatalf("after unregistering x/, rules = %v", got)
	}

	putExternalInUse(t, record.store, record.id, [12]byte{0xa2}, secondManifest, record.listed.Add(1))
	if layouts, err = record.store.StoredPatterns(t.Context(), record.id, "a/"); err != nil || layouts.Summary != nil {
		t.Fatalf("after another inventory, patterns of a/ = %+v, %v", layouts, err)
	}
	if got := record.rules(t); !slices.Equal(got, []string{"a/"}) {
		t.Fatalf("after another inventory, rules = %v", got)
	}
}

// A publication refused because what it counted changed writes neither
// patterns nor rules: those stored before stay as they were.
func TestRefusedPublicationKeepsPatternsAndRules(t *testing.T) {
	record := newFiguresRecord(t)
	if _, err := record.store.PublishFigures(t.Context(), record.patternPublication(record.source(t))); err != nil {
		t.Fatal(err)
	}
	source := record.source(t)
	record.register(t, "y/")
	refused := record.patternPublication(source)
	refused.Rules = map[string][]byte{"a/b/": []byte(`{"format":1}`)}
	var changed *storage.FiguresChangedError
	if _, err := record.store.PublishFigures(t.Context(), refused); !errors.As(err, &changed) {
		t.Fatalf("publication = %v", err)
	}
	if got := record.rules(t); !slices.Equal(got, []string{"a/", "x/"}) {
		t.Fatalf("rules = %v", got)
	}
	if layouts, err := record.store.StoredPatterns(t.Context(), record.id, "a/b/"); err != nil || layouts.Summary == nil {
		t.Fatalf("patterns of a/b/ = %+v, %v", layouts, err)
	}
}
