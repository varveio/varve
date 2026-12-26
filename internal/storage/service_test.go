// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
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
	return testServiceWithLimits(t, machine, readers, storage.Limits{})
}

func testServiceWithLimits(t *testing.T, machine storage.Machine, readers storage.Readers, limits storage.Limits) *storage.Service {
	t.Helper()
	store := openTestStore(context.Background(), t, filepath.Join(t.TempDir(), "varve.db"))

	random := make([]byte, 256)
	for index := range random {
		random[index] = byte(index)
	}
	now := func() time.Time { return time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC) }
	machine.Files = localfs.Inspector{}
	if machine.Hostname == nil {
		machine.Hostname = os.Hostname
	}
	if readers.Locations == nil {
		readers.Locations = storage.ProviderLocations
	}
	service, err := storage.NewWithLimits(store, machine, readers, limits, teststorage.CursorSecret(), now, bytes.NewReader(random))
	if err != nil {
		t.Fatal(err)
	}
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

// TestCursorKeysOfASecret pins the path-anchor key New derives from a
// cursor secret, so that a path cursor issued before a release still
// opens after it: HKDF-SHA256 of the secret, with no salt, under the label
// "varve path cursor anchor v1", computed outside Go. The service's
// CursorSecretID is CursorSecretID of its secret, equal for an equal secret,
// different for another, and not the key.
func TestCursorKeysOfASecret(t *testing.T) {
	machine := storage.Machine{Hostname: storage.NoHostname}
	readers := storage.Readers{Locations: storage.NoLocationLookup}
	secret := make([]byte, storage.MinCursorSecret)
	for i := range secret {
		secret[i] = byte(i)
	}
	service, err := storage.New(nil, machine, readers, secret, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	key := service.PathAnchorKey()
	if got, want := hex.EncodeToString(key[:]), "628c35af1998b92b6ab4fd5505a679b3ff18e6e893d3bd3d0eee89e3207e110e"; got != want {
		t.Errorf("PathAnchorKey() = %s, want %s", got, want)
	}

	other := bytes.Clone(secret)
	other[0] ^= 1
	id := service.CursorSecretID()
	if id != storage.CursorSecretID(bytes.Clone(secret)) || id == storage.CursorSecretID(other) || id == key {
		t.Errorf("CursorSecretID() = %x: want CursorSecretID of an equal secret, %x, not of another, %x, and not the key", id, storage.CursorSecretID(secret), storage.CursorSecretID(other))
	}
}
