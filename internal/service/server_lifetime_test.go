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
	"github.com/varveio/varve/internal/storage"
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
// starts, of a storage that the record does not have. It removes it while it
// serves.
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
}

// aged gives every file and folder of inventories in home a time two hours ago.
func aged(t *testing.T, home Home) {
	t.Helper()
	lastWritten(t, home.InventoriesDirectory(), time.Now().Add(-2*swathlist.AbandonedStagingAge))
}

// swept opens a server over home and has it remove what is left, twice, as at
// its start and at a tick. It returns what it logged.
func swept(t *testing.T, home Home) string {
	t.Helper()
	var log bytes.Buffer
	selected, err := OpenServer(t.Context(), home, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := selected.Close(); err != nil {
			t.Error(err)
		}
	}()
	selected.backend.Lister.(*storage.InventoryLister).LoggingTo(slog.New(slog.NewTextHandler(&log, nil)))
	for range 2 {
		if err := selected.cleanLeft(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return log.String()
}

// TestAServerRemovesWhatACommitLeft starts a server beside the files of a commit
// that failed, as one leaves them that stopped before it removed them, and beside
// a copy that was never whole. It removes them once they are an hour old, without another commit to that storage. The
// inventory in use, as old, stays.
func TestAServerRemovesWhatACommitLeft(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	used := fixture.send(t, listing, true)["id"].(string)
	broken := t.TempDir()
	writeFile(t, filepath.Join(broken, "manifest.json"), "{}")
	left := failed(t, fixture.record.Handler, fixture.drop(t, "scratch", "upload", "client", broken), nil, "INVALID_INVENTORY", nil)["id"].(string)
	folder := filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id)
	if err := os.CopyFS(filepath.Join(folder, left), os.DirFS(listing)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(folder, left+".owner"), "")
	young := sortedFolders([]string{used, left})
	if swept(t, fixture.record.home); !slices.Equal(sortedFolders(fixture.folders(t)), young) {
		t.Errorf("the storage's folder holds %q, want %q, as nothing is an hour old", fixture.folders(t), young)
	}
	writeFile(t, filepath.Join(folder, ".received-10-aa", "manifest.json"), "{}")
	aged(t, fixture.record.home)
	if log := swept(t, fixture.record.home); !slices.Equal(fixture.folders(t), []string{used}) || log != "" {
		t.Errorf("the storage's folder holds %q, want %q; the log says %s", fixture.folders(t), []string{used}, log)
	}
}

// TestAServerKeepsFilesThatItsRecordDoesNotKnow starts a server over the files of
// a home whose record is not the one that names them. It removes none, however
// old, and says once that it leaves them.
func TestAServerKeepsFilesThatItsRecordDoesNotKnow(t *testing.T) {
	fixture := newSendFixture(t)
	listing := fixture.list(t)
	fixture.send(t, listing, true)
	recordFolder := func(home Home) string { return filepath.Dir(home.DatabasePath()) }
	older := filepath.Join(t.TempDir(), "older")
	if err := os.CopyFS(older, os.DirFS(recordFolder(fixture.record.home))); err != nil {
		t.Fatal(err)
	}
	fixture.send(t, listing, true)
	staged := filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, ".received-10-aa")
	writeFile(t, filepath.Join(staged, "manifest.json"), "{}")

	for _, test := range []struct {
		name string
		// put makes the record of home another one.
		put func(t *testing.T, home Home) error
		// knows says that the record has the storage, and the first inventory.
		knows bool
		log   string
	}{
		{"no record", func(*testing.T, Home) error { return nil }, false, "storage_count=1 inventory_count=0"},
		{"another record", func(t *testing.T, home Home) error {
			return os.CopyFS(recordFolder(home), os.DirFS(recordFolder(newSendFixture(t).record.home)))
		}, false, "storage_count=1 inventory_count=0"},
		{"an older copy of the record", func(_ *testing.T, home Home) error {
			return os.CopyFS(recordFolder(home), os.DirFS(older))
		}, true, "storage_count=0 inventory_count=1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := Home(filepath.Join(t.TempDir(), "home"))
			if err := os.CopyFS(home.InventoriesDirectory(), os.DirFS(fixture.record.home.InventoriesDirectory())); err != nil {
				t.Fatal(err)
			}
			if err := test.put(t, home); err != nil {
				t.Fatal(err)
			}
			aged(t, home)
			names := func() []string {
				entries, err := os.ReadDir(filepath.Join(home.InventoriesDirectory(), fixture.id))
				if err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, entry := range entries {
					// What a stopped copy staged is no listing that any record named.
					if !test.knows || !strings.HasPrefix(entry.Name(), ".received-") {
						names = append(names, entry.Name())
					}
				}
				return names
			}
			before := names()
			log := swept(t, home)
			if after := names(); !slices.Equal(after, before) {
				t.Errorf("the storage's folder holds %q, want %q", after, before)
			}
			if strings.Count(log, "\n") != 1 || !strings.Contains(log, test.log) {
				t.Errorf("the log says %q, want one line with %s", log, test.log)
			}
		})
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
