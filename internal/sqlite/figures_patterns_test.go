// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import "github.com/varveio/varve/internal/storage"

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
