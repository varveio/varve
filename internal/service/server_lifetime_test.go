// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
)

// TestRunReturnsOnceTheOwnFolderRegistrationHasReturned holds the
// registration of Varve's own folders under way when serving ends: Run
// cancels it, though the server's context has not ended, and returns only
// after it has returned, so Close never closes the record under it.
func TestRunReturnsOnceTheOwnFolderRegistrationHasReturned(t *testing.T) {
	selected, err := OpenServer(t.Context(), Home(filepath.Join(t.TempDir(), "home")), "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	})

	started := make(chan struct{})
	var returned atomic.Bool
	selected.registerOwnFolders = func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		returned.Store(true)
	}
	served := errors.New("served")

	err = selected.Run(t.Context(), func(context.Context, http.Handler) error {
		<-started
		return served
	})
	if !errors.Is(err, served) {
		t.Fatalf("run = %v, want what serving returned", err)
	}
	if !returned.Load() {
		t.Fatal("run returned while the registration of varve's own folders still ran")
	}
}

// TestAServerRemovesWhatIsOver has a drop-off that expired yesterday when it
// starts, and the copy of a commit that stopped two hours ago. The record does
// not have their storages. It removes both while it serves.
func TestAServerRemovesWhatIsOver(t *testing.T) {
	home := Home(filepath.Join(t.TempDir(), "home"))
	selected, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	})
	old := dropoff.New(dropoff.Options{
		Folder: filepath.Join(string(home), dropoff.FolderName),
		Offers: dropOffOffers,
		Now:    func() time.Time { return time.Now().Add(-25 * time.Hour) },
		Over:   func(context.Context, extid.StorageID, string) (bool, error) { return false, nil },
	})
	defer old.Close()
	made, err := old.Reserve(t.Context(), dropoff.Reservation{
		Storage: extid.StorageID{ID: extid.ID{Type: extid.Bucket}},
		Kind:    dropoff.ServerFolder,
		Check:   func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	left := filepath.Join(home.InventoriesDirectory(), "bk_d6jg0q8fctc5g3p2m7n0", ".received-10-aa")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	lastWritten(t, left, time.Now().Add(-2*time.Hour))

	cleaned := make(chan error)
	clean := selected.cleanLeft
	selected.cleanLeft = func(ctx context.Context) error {
		cleaned <- clean(ctx)
		return nil
	}
	err = selected.Run(t.Context(), func(context.Context, http.Handler) error { return <-cleaned })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(made.PutAt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the drop-off is still there: %v", err)
	}
	if _, err := os.Lstat(left); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the copy of a commit that stopped is still there: %v", err)
	}
}

// TestWhatIsOverIsRemovedAtEachTick counts one cleanup at once and one for
// each tick, a failed one among them, and none once the server stops.
func TestWhatIsOverIsRemovedAtEachTick(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	ticks, cleaned, done := make(chan time.Time), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		cleanAtEach(ctx, ticks, func(context.Context) error {
			cleaned <- struct{}{}
			return errors.New("not all removed")
		})
	}()
	<-cleaned
	for range 2 {
		ticks <- time.Time{}
		<-cleaned
	}
	stop()
	<-done
}
