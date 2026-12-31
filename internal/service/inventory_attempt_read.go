// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"sync"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// errSettlingClosed is a settlement asked for once the record has begun
// to close.
var errSettlingClosed = errors.New("the record is closing")

// settlingStore is the lister's store over a record opened only to read
// it (OpenReadBackend): every other read is the read-only store's, and a
// settlement, the one write a read makes (createInventory, *Who carries
// the listing*), opens the existing record at path for writing the first
// time one is needed; the first observations of the folders it registers
// are claimed and published there too. That open creates, migrates and
// changes nothing, so a record removed since the read open stays absent.
//
// Closing ends an open in progress at once (closing) and closes what it
// opens if it still finishes; it never waits for one. It waits for the
// calls in progress on the record opened for writing (inUse) before it
// closes that record.
type settlingStore struct {
	*sqlite.Store
	path string
	open func(context.Context, string) (*sqlite.Store, error)

	mu       sync.Mutex
	closing  chan struct{}
	closed   bool
	writable *sqlite.Store
	inUse    sync.WaitGroup
}

// newSettlingStore is the settling store over store, the record at path
// opened to read it.
func newSettlingStore(store *sqlite.Store, path string) *settlingStore {
	return newSettlingStoreWith(store, path, nil)
}

// newSettlingStoreWith is newSettlingStore with an optional opener for the
// writable record; nil defaults to sqlite.OpenExisting.
func newSettlingStoreWith(store *sqlite.Store, path string, open func(context.Context, string) (*sqlite.Store, error)) *settlingStore {
	return &settlingStore{Store: store, path: path, open: open, closing: make(chan struct{})}
}

// SettleListing settles through the record opened for writing.
func (store *settlingStore) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	writable, err := store.openWritable(ctx)
	if err != nil {
		return false, storage.SettledFolders{}, err
	}
	defer store.inUse.Done()
	return writable.SettleListing(ctx, settlement, home, plan)
}

// SettleCommit settles through the record opened for writing.
func (store *settlingStore) SettleCommit(ctx context.Context, settlement storage.CommitSettlement, home string) (bool, []storage.ListingFiles, error) {
	writable, err := store.openWritable(ctx)
	if err != nil {
		return false, nil, err
	}
	defer store.inUse.Done()
	return writable.SettleCommit(ctx, settlement, home)
}

// ClaimRegistrationObservation claims through the record opened for writing.
func (store *settlingStore) ClaimRegistrationObservation(ctx context.Context, id extid.StorageID, path string, key storage.RegistrationKey, replace bool) (storage.FirstObservationClaim, error) {
	writable, err := store.openWritable(ctx)
	if err != nil {
		return storage.FirstObservationClaim{}, err
	}
	defer store.inUse.Done()
	return writable.ClaimRegistrationObservation(ctx, id, path, key, replace)
}

// PublishRegistrationObservation publishes through the record opened for writing.
func (store *settlingStore) PublishRegistrationObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	writable, err := store.openWritable(ctx)
	if err != nil {
		return false, err
	}
	defer store.inUse.Done()
	return writable.PublishRegistrationObservation(ctx, id, path, claim, record, replace)
}

// PublishPassedOverObservation publishes through the record opened for writing.
func (store *settlingStore) PublishPassedOverObservation(ctx context.Context, id extid.StorageID, path string, claim storage.FirstObservationClaim, record storage.ObservationRecord, replace bool) (bool, error) {
	writable, err := store.openWritable(ctx)
	if err != nil {
		return false, err
	}
	defer store.inUse.Done()
	return writable.PublishPassedOverObservation(ctx, id, path, claim, record, replace)
}

// openWritable is the record opened for writing, opened by the first call
// outside the lock, within ctx and until the store closes. The caller
// calls inUse.Done once it has finished with the record it returns.
func (store *settlingStore) openWritable(ctx context.Context) (*sqlite.Store, error) {
	if writable, err := store.opened(); writable != nil || err != nil {
		return writable, err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-store.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	open := store.open
	if open == nil {
		open = sqlite.OpenExisting
	}
	writable, err := open(ctx, store.path)
	if err != nil {
		return nil, err
	}

	return store.keep(writable)
}

// opened is the record already opened for writing, counted in use, nil
// when none is, or errSettlingClosed once the store has begun to close.
func (store *settlingStore) opened() (*sqlite.Store, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.closed {
		return nil, errSettlingClosed
	}
	if store.writable != nil {
		store.inUse.Add(1)
	}
	return store.writable, nil
}

// keep makes writable the record opened for writing, counted in use,
// unless another call opened one first or the store has begun to close:
// writable is then closed.
func (store *settlingStore) keep(writable *sqlite.Store) (*sqlite.Store, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	switch {
	case store.closed:
		return nil, errors.Join(errSettlingClosed, writable.Close())
	case store.writable != nil:
		_ = writable.Close() // never used: its close reports nothing to act on
	default:
		store.writable = writable
	}

	store.inUse.Add(1)
	return store.writable, nil
}

// closeWritable ends an open in progress, waits for the calls in progress
// on the record opened for writing, and closes it, when it was opened. No
// call is counted in use once closed is set, so the wait ends.
func (store *settlingStore) closeWritable() error {
	store.mu.Lock()
	if !store.closed {
		store.closed = true
		close(store.closing)
	}
	writable := store.writable
	store.mu.Unlock()

	if writable == nil {
		return nil
	}
	store.inUse.Wait()
	return writable.Close()
}
