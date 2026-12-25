// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin || windows

package listingread

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// heldBucketRanges holds a successfully armed read until cancellation.
type heldBucketRanges struct {
	*bucketRanges
	armed chan struct{}
}

func (ranges heldBucketRanges) arm(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error) {
	capture, err := ranges.bucketRanges.arm(ctx, path, listed, prepare)
	if err == nil {
		close(ranges.armed)
		<-ctx.Done()
	}
	return capture, err
}

func TestCaptureRangeCancellationLetsRemovalProceed(t *testing.T) {
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	handle := fixtureHandle(t, files.Folder())
	handle.Managed = true
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })
	ranges := heldBucketRanges{bucketRanges: &bucketRanges{bucketObserver: &bucketObserver{}}, armed: make(chan struct{})}
	observer := &versionObserver{
		versionRanges: ranges,
		inventories:   browser,
		binding:       binding,
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type answer struct {
		captured bool
		err      error
	}
	answered := make(chan answer, 1)
	go func() {
		captured, err := observer.CaptureRange(ctx, id, "bulk/", storage.InventoryInUse{Handle: &handle}, storage.CaptureWhole)
		answered <- answer{captured, err}
	}()
	select {
	case <-ranges.armed:
		cancel()
	case result := <-answered:
		t.Fatalf("CaptureRange returned before arming: %+v (declined: %v)", result, observer.declined)
	case <-time.After(30 * time.Second):
		t.Fatal("CaptureRange did not reach the arm barrier")
	}
	if result := <-answered; result.captured || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("CaptureRange = %+v, want false and context.Canceled", result)
	}

	if observer.armed != nil || ranges.capture != nil {
		t.Error("cancellation left a range armed")
	}
	if refs := browser.open[id.String()].refs; refs != 0 {
		t.Errorf("cancellation left %d inventory leases held", refs)
	}
	if err := browser.Close(); err != nil {
		t.Fatal(err)
	}

	removed := make(chan error, 1)
	go func() { removed <- swathlist.RemoveInventoryFiles(t.Context(), files, 1) }()
	select {
	case err := <-removed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("inventory removal blocked after CaptureRange cancellation")
	}
}

// TestCaptureRangeRefusesALaterVersionThanItWasAskedFor arms the read of a
// folder against a version of the inventory in use whose manifest is gone,
// the record naming a later one: the read is not armed on the later
// version, whose rows the version it would write was not built on, and
// the refresh is told the version changed, to read again.
func TestCaptureRangeRefusesALaterVersionThanItWasAskedFor(t *testing.T) {
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_test")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(swathtest.Dataset(t, swathtest.S3Objects))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	current := fixtureHandle(t, files.Folder())
	current.Managed, current.InventoryID = true, &extid.Payload{1}
	replaced := current
	replaced.ManifestSHA256 = strings.Repeat("0", 64)
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket", Options: map[string]string{"region": "us-east-1", "path_style": "false"}})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: current})
	t.Cleanup(func() { _ = browser.Close() })
	observer := &versionObserver{
		versionRanges: &bucketRanges{bucketObserver: &bucketObserver{}},
		inventories:   browser,
		binding:       binding,
	}

	captured, err := observer.CaptureRange(t.Context(), id, "bulk/", storage.InventoryInUse{Handle: &replaced}, storage.CaptureWhole)
	if captured || !errors.Is(err, storage.ErrInventoryVersionChanged) {
		t.Fatalf("CaptureRange = %t, %v; want false and the version changed", captured, err)
	}
}
