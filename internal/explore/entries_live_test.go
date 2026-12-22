// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// snapshotRepository answers each read of a Filesystem with the next of
// its snapshots, and the last one to every read after those.
type snapshotRepository struct {
	Store
	snapshots []storage.FilesystemRecord
	reads     int
}

func (repository *snapshotRepository) GetFilesystemByID(context.Context, extid.Payload) (storage.FilesystemRecord, error) {
	index := min(repository.reads, len(repository.snapshots)-1)
	repository.reads++
	return repository.snapshots[index], nil
}

// absentMarkerDisk finds no marker at any directory and records each one
// it opened.
type absentMarkerDisk struct {
	opened []string
}

func (disk *absentMarkerDisk) OpenReadTop(_ context.Context, directory string) (*os.File, storage.TopMarker, error) {
	disk.opened = append(disk.opened, directory)
	return nil, storage.TopMarker{}, storage.ErrDirectoryUnreachable
}

// recordingChildren records each folder it is asked to list.
type recordingChildren struct {
	listed []string
}

func (children *recordingChildren) ListFilesystemChildren(_ context.Context, root *os.File, _ storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	children.listed = append(children.listed, root.Name())
	return storage.FilesystemContentsResult{}, nil
}

// TestALiveListingChecksTheRecordItReads reads a Filesystem that expects
// its marker at the original mount. Every subsequent read sees a moved
// Filesystem with no marker expected. The listing checks the original
// mount, finds no marker there and reads nothing.
func TestALiveListingChecksTheRecordItReads(t *testing.T) {
	original := testtemp.NewDisk(t)
	destination := testtemp.NewDisk(t)

	old := storage.FilesystemRecord{
		CurrentLocator:  original.Address.String(),
		OnRecordMachine: true,
		LiveListing:     true,
		MarkerExpected:  true,
	}
	moved := old
	moved.CurrentLocator = destination.Address.String()
	moved.MarkerExpected = false

	repository := &snapshotRepository{snapshots: []storage.FilesystemRecord{old, moved}}
	disk := &absentMarkerDisk{}
	children := &recordingChildren{}
	service := newTestService(repository, Readers{Roots: disk, Children: children}, nil)

	_, err := service.liveFilesystemLevel(context.Background(), filesystemStorageID(old.ID), "", 0)

	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeFilesystemNotReachable {
		t.Fatalf("live listing error = %v, want FILESYSTEM_NOT_REACHABLE", err)
	}
	if len(children.listed) != 0 {
		t.Fatalf("live listing read %v, want no read", children.listed)
	}
	if len(disk.opened) != 1 || disk.opened[0] != original.Path {
		t.Fatalf("marker checked at %v, want [%q]", disk.opened, original.Path)
	}
}

// markerWriteRepository answers the first read of a Filesystem with the
// record as captured, then runs written once, the commit of a marker
// write landing between the capture and the check, and answers every read
// after that with the written record.
type markerWriteRepository struct {
	Store
	captured storage.FilesystemRecord
	written  func() storage.FilesystemRecord
	after    *storage.FilesystemRecord
}

func (repository *markerWriteRepository) GetFilesystemByID(context.Context, extid.Payload) (storage.FilesystemRecord, error) {
	if repository.after != nil {
		return *repository.after, nil
	}

	record := repository.written()
	repository.after = &record
	return repository.captured, nil
}

// unmountingDisk finds the marker at the top of its mount until the volume
// is unmounted, then the bare mountpoint folder on the root mount.
type unmountingDisk struct {
	id        string
	unmounted bool
	opened    []string
}

func (disk *unmountingDisk) OpenReadTop(_ context.Context, directory string) (*os.File, storage.TopMarker, error) {
	disk.opened = append(disk.opened, directory)
	if disk.unmounted {
		return nil, storage.TopMarker{Directory: directory, Location: mounts.Location{Point: "/", Path: directory[1:]}}, nil
	}
	return nil, storage.TopMarker{Directory: directory, State: storage.MarkerNamed, ID: disk.id}, nil
}

// TestALiveListingRequiresAMarkerWrittenAfterItsCapture captures a record
// that expects no marker; a marker write for it then commits and its
// volume is unmounted before the check. The listing reads the expectation
// again, checks the marker at the captured place, finds the bare
// mountpoint there and reads nothing.
func TestALiveListingRequiresAMarkerWrittenAfterItsCapture(t *testing.T) {
	original := testtemp.NewDisk(t)

	captured := storage.FilesystemRecord{
		CurrentLocator:  original.Address.String(),
		OnRecordMachine: true,
		LiveListing:     true,
	}
	disk := &unmountingDisk{id: filesystemStorageID(captured.ID).String()}
	wrote := false
	repository := &markerWriteRepository{
		captured: captured,
		written: func() storage.FilesystemRecord {
			wrote = true
			disk.unmounted = true
			record := captured
			record.MarkerExpected = true
			return record
		},
	}
	children := &recordingChildren{}
	service := newTestService(repository, Readers{Roots: disk, Children: children}, nil)

	_, err := service.liveFilesystemLevel(context.Background(), filesystemStorageID(captured.ID), "", 0)

	if !wrote {
		t.Fatal("the marker write never landed between capture and check")
	}
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeFilesystemNotReachable {
		t.Fatalf("live listing error = %v, want FILESYSTEM_NOT_REACHABLE", err)
	}
	if len(children.listed) != 0 {
		t.Fatalf("live listing read %v, want no read", children.listed)
	}
	if len(disk.opened) != 1 || disk.opened[0] != original.Path {
		t.Fatalf("marker checked at %v, want [%q]", disk.opened, original.Path)
	}
}

// TestLiveListingRejectsAnUnmountedUnmarkedDisk checks that the directory
// under a mount cannot supply a plausible empty live answer.
func TestLiveListingRejectsAnUnmountedUnmarkedDisk(t *testing.T) {
	original := testtemp.NewDisk(t)
	record := storage.FilesystemRecord{CurrentLocator: original.Address.String(), OnRecordMachine: true, LiveListing: true}
	disk := &unmountingDisk{unmounted: true}
	repository := &markerWriteRepository{captured: record, written: func() storage.FilesystemRecord { return record }}
	children := &recordingChildren{}
	service := newTestService(repository, Readers{Roots: disk, Children: children}, nil)

	_, err := service.liveFilesystemLevel(t.Context(), filesystemStorageID(record.ID), "", 0)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeFilesystemNotReachable || len(children.listed) != 0 {
		t.Fatalf("unmounted disk: err = %v, reads = %v; want reachability refusal before reading", err, children.listed)
	}
}

// stalledLiveRoot waits at the root check until its context ends.
type stalledLiveRoot struct {
	entered chan<- struct{}
}

func (disk stalledLiveRoot) OpenReadTop(ctx context.Context, _ string) (*os.File, storage.TopMarker, error) {
	close(disk.entered)
	<-ctx.Done()
	return nil, storage.TopMarker{}, ctx.Err()
}

func TestLiveListingStopsWaitingForAStalledRoot(t *testing.T) {
	for _, test := range []struct {
		name   string
		budget time.Duration
	}{
		{name: "budget", budget: 50 * time.Millisecond},
		{name: "canceled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := testtemp.NewDisk(t)
			record := storage.FilesystemRecord{CurrentLocator: root.Address.String(), OnRecordMachine: true, LiveListing: true}
			repository := &snapshotRepository{snapshots: []storage.FilesystemRecord{record}}
			entered := make(chan struct{})
			children := &recordingChildren{}
			service := newTestService(repository, Readers{Roots: stalledLiveRoot{entered: entered}, Children: children}, nil)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type result struct {
				page level
				err  error
			}
			done := make(chan result, 1)
			go func() {
				page, err := service.liveFilesystemLevel(ctx, filesystemStorageID(record.ID), "", test.budget)
				done <- result{page: page, err: err}
			}()

			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the root check never began")
			}
			if test.budget == 0 {
				cancel()
			}

			select {
			case got := <-done:
				if test.budget == 0 {
					if !errors.Is(got.err, context.Canceled) {
						t.Fatalf("live listing error = %v, want cancellation", got.err)
					}
				} else if got.err != nil || !got.page.truncated || len(got.page.entries) != 0 {
					t.Fatalf("live listing = %#v, %v, want a truncated empty page", got.page, got.err)
				}
				if len(children.listed) != 0 {
					t.Fatalf("live listing read %v before checking the root", children.listed)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the live listing did not stop waiting for the root")
			}
		})
	}
}
