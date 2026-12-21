// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestServiceWithOnlyARecord pins the answer of each optional dependency a
// service lacks when it is built over a record and nothing else. A second,
// wired service over the same record adds the Filesystem it reads.
func TestServiceWithOnlyARecord(t *testing.T) {
	ctx := context.Background()
	wired := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	unwired := teststorage.New(storeOf(t, wired), storage.Machine{}, storage.Readers{}, nil, nil)

	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, "target", filepath.Join(folder, "link"))

	// The record's machine is named here, so no host name can take a slug
	// the fixture needs.
	if _, err := wired.UpdateRecordMachine(ctx, storage.MachineUpdate{Slug: stringPointer("fixture-machine")}); err != nil {
		t.Fatal(err)
	}

	// The folder's "link" is a symbolic link, which a look at the path
	// refuses; the Filesystem expects no marker, so a live read reaches its
	// children source.
	live := true
	added, err := wired.AddFilesystem(ctx, storage.NewFilesystem{Folder: folder, LiveListing: &live})
	if err != nil {
		t.Fatal(err)
	}
	filesystem := added.Resource.ID()

	bucketID := addTestBucket(t, unwired, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Region: stringPointer("us-east-1"), LiveListing: &live})

	t.Run("storage usage report", func(t *testing.T) {
		inUse := teststorage.New(handleInUse{storeOf(t, wired)}, storage.Machine{}, storage.Readers{}, nil, nil)
		_, err := inUse.Summarize(ctx, filesystem, "", storage.UsageQuery{Depth: 1})
		wantAPIError(t, err, apierr.CodeUnavailable, "storage usage report producer is unavailable")
	})

	t.Run("machine markers", func(t *testing.T) {
		_, err := unwired.MachineMarkers(ctx)
		wantAPIError(t, err, apierr.CodeCapabilityUnavailable, "this server does not read markers")
	})

	t.Run("live Filesystem children", func(t *testing.T) {
		_, err := unwired.ListEntries(ctx, filesystem, "", storage.EntriesRequest{Limit: 100})
		wantAPIError(t, err, apierr.CodeUnavailable, "no live reader of a Filesystem is available")
	})

	t.Run("live Bucket children", func(t *testing.T) {
		_, err := unwired.ListEntries(ctx, bucketID, "", storage.EntriesRequest{Limit: 100})
		wantAPIError(t, err, apierr.CodeUnavailable, "no reader of a Bucket is available")
	})

	t.Run("path summary", func(t *testing.T) {
		if unwired.SupportsPathPatterns() {
			t.Fatal("SupportsPathPatterns() = true, want false")
		}
	})

	t.Run("path write", func(t *testing.T) {
		written, err := unwired.CreatePath(ctx, filesystem, "link", storage.PathPatch{})
		if err != nil || written.Path != "link" || !written.Created {
			t.Fatalf("CreatePath(link) = (%+v, %v), want link registered as given", written, err)
		}
	})

	t.Run("storage removal", func(t *testing.T) {
		// With no listing files the service leaves the Bucket's folder of
		// inventories as it is, even when it is empty.
		home := t.TempDir()
		inventories := filepath.Join(home, "inventories", bucketID.String())
		if err := os.MkdirAll(inventories, 0o755); err != nil {
			t.Fatal(err)
		}

		removal, err := unwired.RemoveStorage(ctx, storage.StorageRef{ID: &bucketID}, home, false)
		if err != nil || removal.CleanupError != nil || removal.Resource.ID() != bucketID {
			t.Fatalf("RemoveStorage = (%+v, %v), want %s removed with no cleanup error", removal, err, bucketID)
		}

		if _, err := os.Stat(inventories); err != nil {
			t.Fatalf("the Bucket's folder of inventories after removal: %v", err)
		}
		if _, err := storeOf(t, wired).GetBucketByID(ctx, bucketID.Payload); !errors.Is(err, storage.ErrBucketNotFound) {
			t.Fatalf("the Bucket after removal: %v, want ErrBucketNotFound", err)
		}
	})
}

// wantAPIError fails unless err is the portable error code with message.
func wantAPIError(t *testing.T, err error, code apierr.Code, message string) {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != code || portable.Message() != message {
		t.Fatalf("error = %v, want %s %q", err, code, message)
	}
}
