// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/testtemp"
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

// TestAServerRemovesInventoriesThatTheRecordDoesNotName starts a server beside the
// files of an inventory that the record no longer names, as a commit leaves them
// that stopped between the record's write and the removal. It removes them once
// they are an hour old, without another commit to that storage.
func TestAServerRemovesInventoriesThatTheRecordDoesNotName(t *testing.T) {
	fixture := newSendFixture(t)
	listing := fixture.list(t)
	used := fixture.send(t, listing, true)["id"].(string)
	hours := time.Now().Add(-2 * swathlist.AbandonedStagingAge)
	if err := os.Chtimes(filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, used+".owner"), hours, hours); err != nil {
		t.Fatal(err)
	}
	fixture.keptListing(t, listing, hours)
	young := fixture.keptListing(t, listing, time.Now())

	selected, err := OpenServer(t.Context(), fixture.record.home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := selected.cleanLeft(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := sortedFolders(fixture.folders(t)), sortedFolders([]string{used, young}); !slices.Equal(got, want) {
		t.Errorf("the storage's folder holds %q, want %q", got, want)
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

// TestAServerLogsARecordFailure adds a Filesystem, through a server's
// handler, to a record that cannot be written: the default logger, where
// varve serve's lines go, has the one record-failure line.
func TestAServerLogsARecordFailure(t *testing.T) {
	if testtemp.IsRoot() {
		t.Skip("root can write a read-only record")
	}
	home := Home(filepath.Join(t.TempDir(), "home"))
	created, err := OpenServerWith(t.Context(), home, "test", nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home.DatabasePath(), 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home.DatabasePath(), 0o600) })
	selected, err := OpenServerWith(t.Context(), home, "test", nil, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = selected.Close() })

	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	client, err := apiclient.Local(selected.Handler())
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.AddStorageWithResponse(t.Context(), apiv1.CreateStorageRequest{Filesystem: &apiv1.NewFilesystem{Path: t.TempDir()}})

	var failure *apierr.Error
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || len(lines) != 1 ||
		!strings.Contains(lines[0], "level=ERROR") || !strings.Contains(lines[0], `msg="record failure"`) {
		t.Fatalf("error %v, log %q", err, log.String())
	}
}
