// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

func TestAncestorIteratorNearestFirst(t *testing.T) {
	tests := map[string][]string{
		"":        {""},
		"a/b":     {"a/b", "a", ""},
		"sibling": {"sibling", ""},
	}
	for path, want := range tests {
		got := []string{}
		ancestors := storage.Ancestors(path)
		for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
			got = append(got, ancestor)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Ancestors(%q) = %q, want %q", path, got, want)
		}
	}
}

var ancestorIteratorSink int

func TestAncestorIteratorAllocatesNothing(t *testing.T) {
	allocations := testing.AllocsPerRun(1000, func() {
		length := 0
		ancestors := storage.Ancestors("a/b/c/d")
		for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
			length += len(ancestor)
		}
		ancestorIteratorSink = length
	})
	if allocations != 0 {
		t.Fatalf("ancestor iterator allocations = %v, want 0", allocations)
	}
}

func openTestStore(ctx context.Context, t *testing.T, database string) *storesqlite.Store {
	t.Helper()
	store, err := storesqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testService(t *testing.T) *storage.Service {
	t.Helper()
	return testServiceWith(t, storage.Machine{}, storage.Readers{})
}

// testServiceWith is testService reading machine and readers, with
// testService's inspector and live children source in place of
// machine's.
func testServiceWith(t *testing.T, machine storage.Machine, readers storage.Readers) *storage.Service {
	t.Helper()
	store := openTestStore(context.Background(), t, filepath.Join(t.TempDir(), "varve.db"))

	random := make([]byte, 256)
	for index := range random {
		random[index] = byte(index)
	}
	now := func() time.Time { return time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC) }
	machine.Files = localfs.Inspector{}
	machine.Children = localfs.NewSource("test")
	service := teststorage.New(store, machine, readers, now, bytes.NewReader(random))
	testStores.Store(service, store)

	return service
}

// testStores holds the store of each service testService made.
var testStores sync.Map

// storeOf is the store under a service testService made.
func storeOf(t *testing.T, service *storage.Service) *storesqlite.Store {
	t.Helper()
	store, ok := testStores.Load(service)
	if !ok {
		t.Fatal("the service was not made by testService")
	}

	return store.(*storesqlite.Store)
}

func assertCode(t *testing.T, err error, want apierr.Code) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestNewRefusesWhatACompositionLeavesOut: New gives no default for what a
// service would otherwise take from the process that runs it.
func TestNewRefusesWhatACompositionLeavesOut(t *testing.T) {
	machine := storage.Machine{Hostname: storage.NoHostname}
	readers := storage.Readers{Locations: storage.NoLocationLookup}
	secret := make([]byte, storage.MinCursorSecret)
	if _, err := storage.New(nil, machine, readers, secret, nil, nil); err != nil {
		t.Fatalf("a complete composition = %v", err)
	}

	for name, tc := range map[string]struct {
		machine storage.Machine
		readers storage.Readers
		secret  []byte
	}{
		"no host name":          {storage.Machine{}, readers, secret},
		"no location reader":    {machine, storage.Readers{}, secret},
		"a short cursor secret": {machine, readers, secret[:storage.MinCursorSecret-1]},
	} {
		if service, err := storage.New(nil, tc.machine, tc.readers, tc.secret, nil, nil); err == nil || service != nil {
			t.Errorf("%s: New = %v, %v, want a refusal", name, service, err)
		}
	}
}
