// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathtest"
)

// wiredRecord is the handler the command line builds over a new record of
// its own, with that record's home.
type wiredRecord struct {
	swathtest.Wired
	backend server.Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store *sqlite.Store
	home  Home
	// limits are the settings of the record's composition.
	limits *settings
}

func newWiredRecord(t *testing.T) wiredRecord {
	t.Helper()
	home := Home(filepath.Join(t.TempDir(), "home"))
	composed, backend, closeRecord, err := openComposition(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	return wiredRecord{Wired: swathtest.Wired{Handler: responsecheck.Handler(t, apiHandler(backend))}, backend: backend, store: swathtest.RecordStore(t, backend), home: home, limits: composed.reads.settings()}
}
