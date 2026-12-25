// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"fmt"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
)

// RecordStore is the record's SQLite store, which backend reads, for
// writes the API does not make.
func RecordStore(t testing.TB, backend server.Backend) *sqlite.Store {
	t.Helper()
	store, ok := backend.Store.(*sqlite.Store)
	if !ok || store == nil {
		t.Fatalf("the backend reads %T, not the record's SQLite store", backend.Store)
	}
	return store
}

// UnexpectedResponse is the error for a response with no body of the
// expected status.
func UnexpectedResponse(status int, body []byte) error {
	return fmt.Errorf("unexpected response %d: %s", status, body)
}

// FirstBody is the first of bodies that the response carried.
func FirstBody[T any](status int, raw []byte, bodies ...*T) (T, error) {
	for _, body := range bodies {
		if body != nil {
			return *body, nil
		}
	}
	var zero T
	return zero, UnexpectedResponse(status, raw)
}

// StorageIDOf is the typed ID of a storage resource the v1 API answered.
func StorageIDOf(t *testing.T, resource apiv1.Storage) extid.StorageID {
	t.Helper()
	id, err := extid.ParseStorageID(resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// FilesystemSettings is the settings of the Filesystem st; the test fails
// on any other storage.
func FilesystemSettings(t *testing.T, st apiv1.Storage) apiv1.FilesystemSettings {
	t.Helper()
	if st.Filesystem == nil {
		t.Fatalf("%s is not a Filesystem", st.ID)
	}
	return *st.Filesystem
}
