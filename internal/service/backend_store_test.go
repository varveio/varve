// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/server"
)

// TestEveryBackendReadsTheRecord opens a backend through each constructor
// of this package, in turn over the record the first creates, and reads
// the record through Backend.Store. A nil pointer there would not be an
// absent store (server.Backend.Store): each read through it would fail
// instead of being NOT_IMPLEMENTED.
func TestEveryBackendReadsTheRecord(t *testing.T) {
	ctx := t.Context()
	home := Home(filepath.Join(t.TempDir(), "home"))
	opens := []struct {
		name string
		open func() (server.Backend, func() error, error)
	}{
		{"OpenBackend", func() (server.Backend, func() error, error) {
			return OpenBackend(ctx, home, "test")
		}},
		{"OpenReadBackend", func() (server.Backend, func() error, error) {
			return OpenReadBackend(ctx, home, "test")
		}},
		{"OpenReadBackend without a record", func() (server.Backend, func() error, error) {
			return OpenReadBackend(ctx, Home(filepath.Join(t.TempDir(), "none")), "test")
		}},
		{"OpenServer", func() (server.Backend, func() error, error) {
			selected, err := OpenServer(ctx, home, "test", nil)
			if err != nil {
				return server.Backend{}, nil, err
			}
			return selected.backend, selected.Close, nil
		}},
		{"OpenReadOnlyServer", func() (server.Backend, func() error, error) {
			selected, err := OpenReadOnlyServer(ctx, home, server.BuildStamp{Version: "test"}, nil)
			if err != nil {
				return server.Backend{}, nil, err
			}
			return selected.backend, selected.Close, nil
		}},
	}

	for _, constructor := range opens {
		backend, closeRecord, err := constructor.open()
		if err != nil {
			t.Fatalf("%s: %v", constructor.name, err)
		}
		if backend.Store == nil {
			t.Errorf("%s composed no store", constructor.name)
		} else if _, err := backend.Store.ListResources(ctx); err != nil {
			t.Errorf("%s: read the record: %v", constructor.name, err)
		}
		if err := closeRecord(); err != nil {
			t.Fatalf("%s: close: %v", constructor.name, err)
		}
	}
}
