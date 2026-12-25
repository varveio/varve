// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/usage"
)

// panickingContext is a context whose Err panics, as a read that panics
// as soon as it looks at its context does.
type panickingContext struct {
	context.Context
}

func (panickingContext) Err() error {
	panic("the read panicked")
}

// TestAReadThatPanicsGivesItsAdmissionBack admits each read under a
// context that panics once the read looks at it, before a source it
// resolves or a capture it arms holds the admission: each read panics,
// and its admission is given back once. The capture lets go of the
// inventory's versions too, so that its files can be removed.
func TestAReadThatPanicsGivesItsAdmissionBack(t *testing.T) {
	ctx := t.Context()
	directory := swathtest.Dataset(t, swathtest.S3Objects)
	handle := fixtureHandle(t, directory)
	bucket, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	bucketID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}
	home := t.TempDir()
	store, err := sqlite.Open(ctx, filepath.Join(home, "db", "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var admitted, released atomic.Int32
	admit := storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		admitted.Add(1)
		return ctx, func() { released.Add(1) }, nil
	})
	reads := New(store, Options{RecordHome: home, Admit: admit})
	t.Cleanup(func() { _ = reads.Close() })
	resolver := reads.Resolver("test")

	files := swathlist.NewInventoryFiles(t.TempDir(), bucketID.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(directory)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	managed := fixtureHandle(t, files.Folder())
	managed.Managed = true
	browser := newInventoryBrowser(staticHandleReader{handle: managed})
	t.Cleanup(func() { _ = browser.Close() })
	observer := &versionObserver{
		versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}},
		inventories:   browser,
		binding:       bucket,
		limits:        &settings{admission: admit},
	}

	panicking := panickingContext{ctx}
	for name, read := range map[string]func(){
		"inventory": func() {
			_, _ = resolver.(storage.InventoryRefreshObserverResolver).ResolveInventory(panicking, bucketID, bucket, handle)
		},
		"figures": func() {
			_, _ = reads.ReadFigures(panicking, bucketID, storage.FiguresSource{Binding: bucket, Handle: handle}, usage.FiguresRequest{})
		},
		"range capture": func() {
			_, _ = observer.CaptureRange(panicking, bucketID, "bulk/", storage.InventoryInUse{Handle: &managed}, storage.CaptureWhole)
		},
	} {
		admittedBefore, releasedBefore := admitted.Load(), released.Load()
		panicked := func() (panicked bool) {
			defer func() { panicked = recover() != nil }()
			read()
			return false
		}()
		if !panicked || admitted.Load()-admittedBefore != 1 || released.Load()-releasedBefore != 1 {
			t.Errorf("%s panicked %t, admitted %d and released %d, want one of each", name, panicked, admitted.Load()-admittedBefore, released.Load()-releasedBefore)
		}
	}

	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}
	removing, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	if err := swathlist.RemoveInventoryFiles(removing, files, 1); err != nil {
		t.Errorf("removing the files of an inventory a capture panicked on = %v, want them removed", err)
	}
}

// TestAdmittedContextBoundsTheRead verifies that a derived context
// returned by Admission.AdmitRead flows into the read and that its cause
// is returned when it ends while the caller's context stays live.
func TestAdmittedContextBoundsTheRead(t *testing.T) {
	errLimit := errors.New("read time limit")
	var released atomic.Int32
	limits := &settings{admission: storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
		limited, cancel := context.WithCancelCause(ctx)
		cancel(errLimit)
		return limited, func() { released.Add(1) }, nil
	})}

	var sawErr error
	_, err := admitted(t.Context(), limits, func(ctx context.Context) (struct{}, error) {
		sawErr = ctx.Err()
		return struct{}{}, ctx.Err()
	})
	if sawErr == nil {
		t.Fatal("read saw a live context, want the admitted context")
	}
	if !errors.Is(err, errLimit) {
		t.Errorf("admitted = %v, want the admitted context's cause", err)
	}
	if got := released.Load(); got != 1 {
		t.Errorf("released %d times, want once", got)
	}
}
