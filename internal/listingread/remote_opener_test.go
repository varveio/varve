// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/objfile"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathremote"
	"github.com/varveio/varve/internal/swathtest"
)

type dirObjOpener struct {
	root string
}

type dirObjFile struct {
	data []byte
	id   string
}

func (o *dirObjOpener) Open(_ context.Context, name string) (objfile.Object, error) {
	raw, err := os.ReadFile(filepath.Join(o.root, filepath.FromSlash(name)))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return &dirObjFile{data: raw, id: hex.EncodeToString(sum[:])}, nil
}

func (o *dirObjOpener) OpenSized(ctx context.Context, name string, size int64) (objfile.Object, error) {
	obj, err := o.Open(ctx, name)
	if err != nil {
		return nil, err
	}
	if obj.Size() != size {
		return nil, &objfile.SizeMismatchError{Name: name, Expected: size, Actual: obj.Size()}
	}
	return obj, nil
}

func (f *dirObjFile) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fs.ErrInvalid
	}
	if off >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *dirObjFile) Size() int64                             { return int64(len(f.data)) }
func (f *dirObjFile) Identity() string                        { return f.id }
func (f *dirObjFile) Close() error                            { return nil }
func (f *dirObjFile) WithContext(context.Context) io.ReaderAt { return f }

// trackingObjOpener wraps an objfile.Opener to measure peak concurrent part
// opens and prove received remote part checks stay within receivedWalkWorkers.
type trackingObjOpener struct {
	inner     objfile.Opener
	hold      time.Duration
	active    atomic.Int32
	peak      atomic.Int32
	partOpens atomic.Int32
}

func (o *trackingObjOpener) track(name string) func() {
	if !strings.HasSuffix(name, ".parquet") {
		return func() {}
	}
	o.partOpens.Add(1)
	cur := o.active.Add(1)
	for {
		prev := o.peak.Load()
		if cur <= prev || o.peak.CompareAndSwap(prev, cur) {
			break
		}
	}
	time.Sleep(o.hold)
	return func() { o.active.Add(-1) }
}

func (o *trackingObjOpener) Open(ctx context.Context, name string) (objfile.Object, error) {
	done := o.track(name)
	defer done()
	return o.inner.Open(ctx, name)
}

func (o *trackingObjOpener) OpenSized(ctx context.Context, name string, size int64) (objfile.Object, error) {
	done := o.track(name)
	defer done()
	return o.inner.OpenSized(ctx, name, size)
}

// TestRemoteReceivedListingEnforcesReceivedLimits verifies that opening a
// remote received inventory enforces receivedLimitsWithin and
// receivedWalkWorkers, and that OpenRemote is used on opens and rechecks.
func TestRemoteReceivedListingEnforcesReceivedLimits(t *testing.T) {
	disk := t.TempDir()
	if err := os.WriteFile(filepath.Join(disk, "f"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{Source: disk, Output: dir, OneFileSystem: true, Metadata: "stat", Stderr: io.Discard}); err != nil {
		t.Fatal(err)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, seekparquet.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	digest := func(raw []byte) string {
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}

	const remoteLoc = "gs://managed-store/datasets/run/"
	var openerCalls atomic.Int32
	openRemote := func(_ context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathremote.ObjectSource, error) {
		if location != remoteLoc {
			return nil, nil
		}
		openerCalls.Add(1)
		return swathremote.OpenObjectsFrom(&dirObjOpener{root: dir}, remoteLoc, nil, snapshot, cache)
	}

	seedSrc, err := openRemote(t.Context(), remoteLoc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := seedSrc.ReadManifest(t.Context(), 1<<20); err != nil {
		t.Fatal(err)
	}
	snap, err := seedSrc.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	_ = seedSrc.Close()

	handle := storage.InventoryHandleRecord{
		Location:       remoteLoc,
		ManifestSHA256: digest(manifest),
		Snapshot:       snap,
		Received:       true,
	}
	reads := DatasetReads{OpenRemote: openRemote}
	opened, err := openRecordedDataset(t.Context(), handle, nil, reads)
	if err != nil {
		t.Fatalf("openRecordedDataset(remote received): %v", err)
	}
	if opened.walkWorkers != receivedWalkWorkers {
		t.Errorf("walkWorkers = %d, want %d", opened.walkWorkers, receivedWalkWorkers)
	}
	_ = opened.Close()

	beforeRecheck := openerCalls.Load()
	if err := recheckManifest(t.Context(), handle, reads); err != nil {
		t.Fatalf("recheckManifest(remote): %v", err)
	}
	if openerCalls.Load() <= beforeRecheck {
		t.Fatalf("recheckManifest did not invoke OpenRemote (calls=%d)", openerCalls.Load())
	}

	// Pad manifest past MaxReceivedManifestBytes: remote external opens, remote received refuses.
	padded := append(bytes.TrimRight(manifest, "\n"), bytes.Repeat([]byte(" "), swathlist.MaxReceivedManifestBytes)...)
	if err := os.WriteFile(filepath.Join(dir, seekparquet.ManifestName), padded, 0o600); err != nil {
		t.Fatal(err)
	}
	seedPadded, err := openRemote(t.Context(), remoteLoc, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := seedPadded.ReadManifest(t.Context(), int64(len(padded))+16); err != nil {
		t.Fatal(err)
	}
	paddedSnap, err := seedPadded.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	_ = seedPadded.Close()

	external := storage.InventoryHandleRecord{
		Location:       remoteLoc,
		ManifestSHA256: digest(padded),
		Snapshot:       paddedSnap,
	}
	extOpened, err := openRecordedDataset(t.Context(), external, nil, reads)
	if err != nil {
		t.Fatalf("openRecordedDataset(remote external padded): %v", err)
	}
	_ = extOpened.Close()

	received := external
	received.Received = true
	_, err = openRecordedDataset(t.Context(), received, nil, reads)
	var limitErr *seekparquet.LimitError
	if !errors.As(err, &limitErr) || limitErr.Limit != seekparquet.LimitManifestBytes {
		t.Fatalf("openRecordedDataset(remote received padded) = %v, want LimitManifestBytes", err)
	}
}

// TestReadReceivedRemoteAndImportUseOpenRemote verifies that both
// Reads.Importer().ReadListing and Reads.ReadReceivedRemote consult
// Options.OpenRemote and produce pinned snapshots, and that ReadReceivedRemote
// walks every row of a Bucket listing (summing SizeBytes) whereas
// Importer().ReadListing uses stated figures.
func TestReadReceivedRemoteAndImportUseOpenRemote(t *testing.T) {
	dir := swathtest.Dataset(t, swathtest.S3Objects)
	const remoteLoc = "gs://managed-store/datasets/s3-run/"

	var openerCalls atomic.Int32
	reads := New(nil, Options{
		OpenRemote: func(_ context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathremote.ObjectSource, error) {
			if location != remoteLoc {
				return nil, nil
			}
			openerCalls.Add(1)
			return swathremote.OpenObjectsFrom(&dirObjOpener{root: dir}, remoteLoc, nil, snapshot, cache)
		},
	})

	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{
		Provider:  storage.BucketProviderS3,
		Namespace: "aws",
		Name:      "fixture-bucket",
		Options:   map[string]string{"region": "us-east-1", "path_style": "false"},
	})
	if err != nil {
		t.Fatal(err)
	}

	imported, err := reads.Importer().ReadListing(t.Context(), remoteLoc, binding, func(storage.ImportedListing) error { return nil })
	if err != nil {
		t.Fatalf("Importer().ReadListing = %v", err)
	}
	if openerCalls.Load() == 0 {
		t.Fatal("Importer().ReadListing did not invoke OpenRemote")
	}
	if len(imported.Snapshot) == 0 {
		t.Fatal("Importer().ReadListing returned empty Snapshot")
	}
	if imported.SizeBytes != nil {
		t.Errorf("Importer().ReadListing SizeBytes = %v, want nil (stated figures)", *imported.SizeBytes)
	}

	beforeReceived := openerCalls.Load()
	received, err := reads.ReadReceivedRemote(t.Context(), remoteLoc, binding, func(got storage.ImportedListing) error {
		if len(got.Files) == 0 {
			return errors.New("expected Files populated before check")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadReceivedRemote = %v", err)
	}
	if openerCalls.Load() <= beforeReceived {
		t.Fatal("ReadReceivedRemote did not invoke OpenRemote")
	}
	if len(received.Snapshot) == 0 {
		t.Fatal("ReadReceivedRemote returned empty Snapshot")
	}
	if received.SizeBytes == nil || *received.SizeBytes <= 0 {
		t.Errorf("ReadReceivedRemote SizeBytes = %v, want positive summed size", received.SizeBytes)
	}
}

// TestReadReceivedRemoteBoundsPartCheckConcurrency verifies that
// ReadReceivedRemote caps concurrent part validation to receivedWalkWorkers
// rather than launching partChecks (64) concurrent part datasets.
func TestReadReceivedRemoteBoundsPartCheckConcurrency(t *testing.T) {
	disk := t.TempDir()
	for i := range 8 {
		name := fmt.Sprintf("f%02d.txt", i)
		if err := os.WriteFile(filepath.Join(disk, name), []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(t.Context(), swath.ListOptions{
		Source:        disk,
		Output:        dir,
		OneFileSystem: true,
		Metadata:      "stat",
		PartMaxRows:   1,
		Stderr:        io.Discard,
	}); err != nil {
		t.Fatal(err)
	}

	const remoteLoc = "gs://managed-store/datasets/multi-part/"
	tracker := &trackingObjOpener{inner: &dirObjOpener{root: dir}, hold: 15 * time.Millisecond}
	reads := New(nil, Options{
		OpenRemote: func(_ context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathremote.ObjectSource, error) {
			if location != remoteLoc {
				return nil, nil
			}
			return swathremote.OpenObjectsFrom(tracker, remoteLoc, nil, snapshot, cache)
		},
	})

	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(disk))
	if err != nil {
		t.Fatal(err)
	}
	got, err := reads.ReadReceivedRemote(t.Context(), remoteLoc, binding, func(storage.ImportedListing) error { return nil })
	if err != nil {
		t.Fatalf("ReadReceivedRemote(multi-part) = %v", err)
	}
	if len(got.Files) < 6 {
		t.Fatalf("expected >= 6 parts in fixture, got %d", len(got.Files))
	}
	if tracker.partOpens.Load() < int32(len(got.Files)) {
		t.Fatalf("partOpens = %d, want >= %d", tracker.partOpens.Load(), len(got.Files))
	}
	if peak := tracker.peak.Load(); peak > receivedWalkWorkers {
		t.Fatalf("peak concurrent part opens = %d, want <= %d", peak, receivedWalkWorkers)
	}
}

// unsignedRefreshRepo is a minimal RefreshRepository stub used to drive
// storage.Refresher.ObserveRegistration with RegistrationRead{Anonymous: true}.
type unsignedRefreshRepo struct {
	storage.RefreshRepository
	binding   storage.RefreshBinding
	inUse     storage.InventoryInUse
	published *storage.ObservationRecord
}

func (r *unsignedRefreshRepo) ClaimRegistrationObservation(_ context.Context, _ extid.StorageID, _ string, _ storage.RegistrationKey, _ bool) (storage.FirstObservationClaim, error) {
	return storage.FirstObservationClaim{
		RegistrationKey: 1,
		Generation:      1,
		Attached:        r.inUse.Handle != nil,
		Handle:          *r.inUse.Handle,
	}, nil
}

func (r *unsignedRefreshRepo) InventoryInUse(_ context.Context, _ extid.StorageID) (storage.InventoryInUse, bool, error) {
	return r.inUse, true, nil
}

func (r *unsignedRefreshRepo) GetInventoryHandle(_ context.Context, _ extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return *r.inUse.Handle, true, nil
}

func (r *unsignedRefreshRepo) InventoryAttachmentBinding(_ context.Context, _ extid.StorageID) (storage.RefreshBinding, error) {
	return r.binding, nil
}

func (r *unsignedRefreshRepo) InventoryListingBinding(_ context.Context, _ extid.StorageID) (storage.RefreshBinding, error) {
	return r.binding, nil
}

func (r *unsignedRefreshRepo) PublishRegistrationObservation(_ context.Context, _ extid.StorageID, _ string, _ storage.FirstObservationClaim, record storage.ObservationRecord, _ bool) (bool, error) {
	cp := record
	r.published = &cp
	return true, nil
}

// TestOpenRemoteEnforcesUnsignedExternalReads verifies that an unsigned
// registration read (RegistrationRead{Anonymous: true}) bypasses OpenRemote
// for external inventories so a credentialed opener cannot leak credentials,
// while still consulting OpenRemote for managed/received remote inventories.
func TestOpenRemoteEnforcesUnsignedExternalReads(t *testing.T) {
	dir := swathtest.Dataset(t, swathtest.S3Objects)
	swathtest.ServeS3(t, dir)

	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{
		Provider:  storage.BucketProviderS3,
		Namespace: "aws",
		Name:      "fixture-bucket",
		Options:   map[string]string{"region": "us-east-1", "path_style": "false"},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	invID := extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	bucketID := testBucketStorageID()

	// 1) External S3 inventory: unsigned read must NOT call OpenRemote.
	seedReads := New(nil, Options{})
	extImported, err := seedReads.Importer().ReadListing(t.Context(), "s3://datasets/run/", binding, func(storage.ImportedListing) error { return nil })
	if err != nil {
		t.Fatalf("seed external import: %v", err)
	}
	extHandle := storage.InventoryHandleRecord{
		InventoryID:    &invID,
		Location:       "s3://datasets/run/",
		PublishedAt:    *extImported.PublishedAt,
		ManifestSHA256: extImported.ManifestSHA256,
		AttachedAt:     now,
		Snapshot:       extImported.Snapshot,
	}
	extRepo := &unsignedRefreshRepo{
		binding: binding,
		inUse: storage.InventoryInUse{
			ID:                invID,
			Completed:         true,
			ListingStartedAt:  extImported.ListingStartedAt,
			ListingFinishedAt: extImported.ListingFinishedAt,
			Handle:            &extHandle,
		},
	}

	var extOpenerCalls atomic.Int32
	extReads := New(extRepo, Options{
		OpenRemote: func(_ context.Context, _ string, _ []byte, _ *objfile.ByteCache) (*swathremote.ObjectSource, error) {
			extOpenerCalls.Add(1)
			return nil, errors.New("credentialed OpenRemote must not be called on unsigned external reads")
		},
	})
	defer extReads.Close()
	extRefresher := storage.NewRefresher(extRepo, extReads.Resolver("test"), nil, nil)
	got, err := extRefresher.ObserveRegistration(t.Context(), bucketID, "a/", 0, storage.RegistrationRead{Anonymous: true})
	if err != nil {
		t.Fatalf("ObserveRegistration(external, anonymous) = %v", err)
	}
	if got == nil {
		t.Fatal("ObserveRegistration(external, anonymous) published nil observation")
	}
	if extOpenerCalls.Load() != 0 {
		t.Fatalf("OpenRemote called %d times on unsigned external read, want 0", extOpenerCalls.Load())
	}

	// 2) Managed remote inventory: unsigned registration read DOES consult OpenRemote.
	const managedLoc = "gs://managed-store/datasets/s3-run/"
	var managedOpenerCalls atomic.Int32
	managedOpener := func(_ context.Context, location string, snapshot []byte, cache *objfile.ByteCache) (*swathremote.ObjectSource, error) {
		if location != managedLoc {
			return nil, nil
		}
		managedOpenerCalls.Add(1)
		return swathremote.OpenObjectsFrom(&dirObjOpener{root: dir}, managedLoc, nil, snapshot, cache)
	}
	managedSeedReads := New(nil, Options{OpenRemote: managedOpener})
	managedImported, err := managedSeedReads.Importer().ReadListing(t.Context(), managedLoc, binding, func(storage.ImportedListing) error { return nil })
	if err != nil {
		t.Fatalf("seed managed import: %v", err)
	}
	managedHandle := storage.InventoryHandleRecord{
		InventoryID:    &invID,
		Location:       managedLoc,
		PublishedAt:    *managedImported.PublishedAt,
		ManifestSHA256: managedImported.ManifestSHA256,
		AttachedAt:     now,
		Snapshot:       managedImported.Snapshot,
		Managed:        true,
	}
	managedRepo := &unsignedRefreshRepo{
		binding: binding,
		inUse: storage.InventoryInUse{
			ID:                invID,
			Completed:         true,
			ListingStartedAt:  managedImported.ListingStartedAt,
			ListingFinishedAt: managedImported.ListingFinishedAt,
			Handle:            &managedHandle,
		},
	}
	beforeManaged := managedOpenerCalls.Load()
	managedReads := New(managedRepo, Options{OpenRemote: managedOpener})
	defer managedReads.Close()
	managedRefresher := storage.NewRefresher(managedRepo, managedReads.Resolver("test"), nil, nil)
	gotManaged, err := managedRefresher.ObserveRegistration(t.Context(), bucketID, "a/", 0, storage.RegistrationRead{Anonymous: true})
	if err != nil {
		t.Fatalf("ObserveRegistration(managed remote, anonymous) = %v", err)
	}
	if gotManaged == nil {
		t.Fatal("ObserveRegistration(managed remote, anonymous) published nil observation")
	}
	if managedOpenerCalls.Load() <= beforeManaged {
		t.Fatal("OpenRemote was not called for managed remote inventory during anonymous registration read")
	}
}
