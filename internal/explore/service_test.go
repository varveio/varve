// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"errors"
	"maps"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

func openTestStore(ctx context.Context, t *testing.T, database string) *storesqlite.Store {
	t.Helper()
	store, err := storesqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func addTestBucket(t *testing.T, service *storage.Service, bucket storage.NewBucket) extid.StorageID {
	t.Helper()
	resource, _, err := service.AddBucket(t.Context(), bucket)
	if err != nil {
		t.Fatal(err)
	}
	return resource.ID()
}

func stringPointer(value string) *string { return &value }

func wantAPIError(t *testing.T, err error, code apierr.Code, message string) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code || portable.Message() != message {
		t.Fatalf("error = %v, want %s %q", err, code, message)
	}
}

// TestNewRequiresWhatHasNoDefault verifies that explore.New refuses a nil
// store, a cursor secret shorter than storage.MinCursorSecret bytes and
// readers that do not say who reads a Bucket, and takes no other reader.
func TestNewRequiresWhatHasNoDefault(t *testing.T) {
	secret := make([]byte, storage.MinCursorSecret)
	store := struct{ explore.Store }{}
	placed := explore.Readers{Placement: func() storage.Placement { return storage.Placement{} }}
	for _, test := range []struct {
		name    string
		store   explore.Store
		readers explore.Readers
		secret  []byte
		ok      bool
	}{
		{"a store, a placement and a whole secret", store, placed, secret, true},
		{"no store", nil, placed, secret, false},
		{"no placement", store, explore.Readers{}, secret, false},
		{"a short secret", store, placed, secret[:storage.MinCursorSecret-1], false},
	} {
		svc, err := explore.New(test.store, test.readers, test.secret, nil)
		if got := err == nil && svc != nil; got != test.ok {
			t.Errorf("New with %s = (%v, %v), want accepted %t", test.name, svc, err, test.ok)
		}
	}
}

// topMarkerDisk reports every directory as the top of its own mount with no
// marker, for test fixtures that add a temporary folder as a Filesystem.
type topMarkerDisk struct{ storage.MarkerDisk }

func (topMarkerDisk) ReadTop(_ context.Context, dir string) (storage.TopMarker, error) {
	return storage.TopMarker{Directory: dir, Location: mounts.Location{Point: dir}, State: storage.MarkerAbsent}, nil
}

// TestServiceWithOnlyARecord pins the answer of each optional dependency an
// explore.Service lacks when built over a record and no readers.
func TestServiceWithOnlyARecord(t *testing.T) {
	ctx := t.Context()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	everyTop := func(_ context.Context, dir string) (mounts.Location, error) {
		return mounts.Location{Point: dir}, nil
	}
	writer := teststorage.New(store, storage.Machine{
		Files:   localfs.Inspector{},
		Locate:  everyTop,
		Markers: topMarkerDisk{},
	}, storage.Readers{}, nil, nil)
	if _, err := writer.UpdateRecordMachine(ctx, storage.MachineUpdate{Slug: stringPointer("fixture-machine")}); err != nil {
		t.Fatal(err)
	}

	live := true
	added, err := writer.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir(), LiveListing: &live})
	if err != nil {
		t.Fatal(err)
	}
	filesystem := added.Resource.ID()
	bucketID := addTestBucket(t, writer, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": "us-east-1"}, LiveListing: &live})

	unwired := teststorage.NewExplore(store, explore.Readers{}, nil)

	t.Run("storage usage report", func(t *testing.T) {
		inUse := teststorage.NewExplore(handleInUse{store}, explore.Readers{}, nil)
		_, err := inUse.Summarize(ctx, filesystem, "", explore.UsageQuery{Depth: 1})
		wantAPIError(t, err, apierr.CodeUnavailable, "storage usage report producer is unavailable")
	})

	t.Run("live Filesystem children", func(t *testing.T) {
		_, err := unwired.ListEntries(ctx, filesystem, "", explore.EntriesRequest{Limit: 100})
		wantAPIError(t, err, apierr.CodeUnavailable, "no live reader of a Filesystem is available")
	})

	t.Run("live Bucket children", func(t *testing.T) {
		_, err := unwired.ListEntries(ctx, bucketID, "", explore.EntriesRequest{Limit: 100})
		wantAPIError(t, err, apierr.CodeUnavailable, "no reader of a Bucket is available")
	})

	t.Run("path summary", func(t *testing.T) {
		if unwired.SupportsPathPatterns() {
			t.Fatal("SupportsPathPatterns() = true, want false")
		}
	})
}

// onOtherMachine is a record in which every Filesystem is on machine, which
// is not the record's own.
type onOtherMachine struct {
	explore.Store
	machine storage.MachineRef
}

func (store onOtherMachine) GetFilesystemByID(_ context.Context, id extid.Payload) (storage.FilesystemRecord, error) {
	return storage.FilesystemRecord{ID: id, CurrentLocator: "file:///srv", Machine: store.machine, LiveListing: true}, nil
}

func (onOtherMachine) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, false, nil
}

// TestALiveListingNamesTheOtherMachineByID lists live a Filesystem of
// another machine. The refusal's details are the machine's ID and the
// Filesystem's, and nothing else, as the contract's ErrorCode gives them.
func TestALiveListingNamesTheOtherMachineByID(t *testing.T) {
	machine := extid.NewMachineID(extid.Payload{0xc1})
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{0xf1}}}
	service := teststorage.NewExplore(onOtherMachine{machine: storage.MachineRef{ID: machine.Payload, Name: "rig"}}, explore.Readers{}, nil)

	live := storage.EntrySourceLive
	_, err := service.ListEntries(t.Context(), filesystem, "", explore.EntriesRequest{Source: &live, Limit: 100})
	wantAPIError(t, err, apierr.CodeFilesystemOnOtherMachine, "filesystem is on another machine")

	var refusal *apierr.Error
	errors.As(err, &refusal)
	want := map[string]any{"machine_id": machine.String(), "storage_id": filesystem.String()}
	if !maps.Equal(refusal.Details(), want) {
		t.Errorf("details = %v, want %v", refusal.Details(), want)
	}
}
