// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathtest"
)

// listerRecord is a record opened by the production constructor, its
// handler, and the folder of its Filesystem work. store is the record's
// store, which backend reads, for writes the API does not make.
type listerRecord struct {
	swathtest.Lister
	backend     server.Backend
	store       *sqlite.Store
	reads       listingread.Reads
	closeRecord func() error
	serve       func(method, target, body string) (int, map[string]any)
	home        Home
	work        string
	// limits are the settings of the record's composition.
	limits listingread.TestLimits
}

// Serve answers method on target with body through the record's handler
// (swathtest.Served).
func (record *listerRecord) Serve(method, target, body string) (int, map[string]any) {
	return record.serve(method, target, body)
}

// openListerRecord opens the record of home, adding the Filesystem work at
// the folder work when it is not recorded yet.
func openListerRecord(t *testing.T, home Home, work string) *listerRecord {
	t.Helper()
	composed, backend, closeRecord, err := openComposition(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	record := &listerRecord{backend: backend, store: swathtest.RecordStore(t, backend), reads: composed.Reads, closeRecord: closeRecord, serve: wiredServer(t, backend), home: home, work: work, limits: listingread.LimitsForTest(composed.Reads)}
	record.Lister = swathtest.Lister{Served: record}
	t.Cleanup(func() { _ = closeRecord() })

	if status, _ := record.serve(http.MethodGet, "/api/v1/storage/work", ""); status == http.StatusOK {
		return record
	}
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "work", "filesystem": {"path": `+swathtest.JSONFilesystemPath(work)+`}}`); status != http.StatusCreated {
		t.Fatalf("add work: %d %v", status, added)
	}
	return record
}

// newListerRecord is a new record whose home is the folder home inside
// the Filesystem work, which holds two files of 6 and 5000 bytes.
func newListerRecord(t *testing.T) *listerRecord {
	t.Helper()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "data", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"data/a.txt": 6, "data/sub/b.bin": 5000} {
		if err := os.WriteFile(filepath.Join(work, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return openListerRecord(t, Home(filepath.Join(work, "home")), work)
}
