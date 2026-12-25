// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite_test

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/testrecord"
)

// TestConformance runs the record store's conformance suite against a new
// record in a folder of each test's own.
func TestConformance(t *testing.T) {
	testrecord.Run(t, func(t *testing.T) testrecord.Store {
		dir := t.TempDir()
		store, err := sqlite.Open(t.Context(), filepath.Join(dir, "varve.db"))
		if err != nil {
			t.Fatalf("Open = %v", err)
		}
		store.SetListingHome(dir)
		t.Cleanup(func() { _ = store.Close() })
		return store
	})
}
