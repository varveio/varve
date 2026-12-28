// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/testtemp"
)

// TestDeclinesPatchGroups verifies decision (c): group 1 (damaged/incompatible
// stored inventory) and group 3 (inventory takes no version here) decline with
// a fixed reason word; group 2 (read/write failure, disk full, drop-off read
// failure, closed browser, or unknown error) returns an error instead.
func TestDeclinesPatchGroups(t *testing.T) {
	diskFullErr := errors.New("disk full")
	if runtime.GOOS != "windows" {
		diskFullErr = syscall.ENOSPC
	}
	cases := []struct {
		name        string
		err         error
		wantDecline bool
		wantWord    string
	}{
		// Group 1: bad stored inventory data.
		{"unsupported feature", &seekparquet.UnsupportedError{Code: "unsupported_encoding", Detail: "codec LZO"}, true, "damaged_inventory"},
		{"seekparquet refusal", &seekparquet.RefusalError{Code: seekparquet.CodeMissingPart, Part: "data/part-0.parquet"}, true, "damaged_inventory"},
		{"inventory part fault during apply", errInventoryPartFault{err: errors.New("bad base part")}, true, "damaged_inventory"},
		{"not a listing", storage.ErrNotAListing, true, "damaged_inventory"},
		{"listing invalid request", listing.ErrInvalidRequest, true, "damaged_inventory"},
		{"du overflow", du.ErrOverflow, true, "damaged_inventory"},
		{"figure inconsistent", errFigureInconsistent, true, "damaged_inventory"},
		{"reader limit", &seekparquet.LimitError{Limit: seekparquet.LimitPageBytes}, true, "damaged_inventory"},
		{"index limit", &seekparquet.LimitError{Limit: seekparquet.LimitIndexMemory}, true, "inventory_limit"},
		{"storage index limit", storage.ErrIndexLimit, true, "inventory_limit"},
		{"existing part conflict", fs.ErrExist, true, "part_conflict"},
		{"incompatible dataset", refresh.ErrIncompatibleDataset, true, "incompatible_inventory"},
		// Group 3: nothing failed.
		{"not versioned", errNotVersioned, true, "not_versioned"},
		{"refresh source refused", refusedRefreshSource("names", nil), true, "not_versioned"},
		{"no prefix", errNoPrefix, true, "not_versioned"},
		{"no versions platform", swathlist.ErrNoVersions, true, "not_versioned"},
		{"lock missing", errLockMissing{err: fs.ErrNotExist}, true, "inventory_missing"},
		{"manifest missing", errManifestMissing, true, "inventory_missing"},
		{"dataset missing", errDatasetMissing, true, "inventory_missing"},
		{"inventory deleted", errInventoryDeleted{err: invalidBucketChildrenCursor()}, true, "inventory_missing"},
		{"own output moved", errOwnOutputMoved, true, "own_output"},
		{"own output held", errOwnOutputHeld, true, "own_output"},
		{"read not whole", errReadNotWhole, true, "read_not_whole"},
		{"swath incomplete walk", refresh.ErrIncompleteWalk, true, "read_not_whole"},
		// Group 2: server read/write failure.
		{"drop-off read failure", errDropOffRead{err: errors.New("eio")}, false, ""},
		{"browser closed", errBrowserClosed, false, ""},
		{"disk full", diskFullErr, false, ""},
		{"unclassified io error", &fs.PathError{Op: "read", Path: "/x", Err: errors.New("io error")}, false, ""},
		{"manifest permission", errManifestPermission, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "disk full" && runtime.GOOS == "windows" {
				t.Skip("uses Unix ENOSPC sentinel")
			}
			word, declined := declinesPatch(tc.err)
			if declined != tc.wantDecline || word != tc.wantWord {
				t.Errorf("declinesPatch(%v) = (%q, %t), want (%q, %t)", tc.err, word, declined, tc.wantWord, tc.wantDecline)
			}
		})
	}
}

// patchFixture stages a managed local Bucket inventory and generates a real
// refresh patch against it via ArmPatch.
type patchFixture struct {
	id         extid.StorageID
	files      swathlist.InventoryFiles
	handle     storage.InventoryHandleRecord
	binding    storage.RefreshBinding
	browser    *inventoryBrowser
	resolver   *refreshObserverResolver
	base       *storage.InventoryBase
	patchDir   string
	patchBytes []byte
	patch      refresh.Patch
}

func newBucketPatchFixture(t *testing.T) *patchFixture {
	t.Helper()
	id := testBucketStorageID()
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_patch")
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
	binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{
		Provider: storage.BucketProviderS3, Namespace: "aws", Name: "fixture-bucket",
		Options: map[string]string{"region": "us-east-1", "path_style": "false"},
	})
	if err != nil {
		t.Fatal(err)
	}
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })
	resolver := newRefreshObserverResolver("test", browser, resolverOptions{})
	base, err := resolver.OfferInventoryBase(t.Context(), id, binding, "bulk/", storage.InventoryInUse{ID: extid.Payload{9}, Completed: true, Handle: &handle})
	if err != nil || base == nil {
		t.Fatalf("OfferInventoryBase = (%+v, %v)", base, err)
	}

	// Build a valid patch JSON + parts via ReadPatch against a local filesystem
	// fixture? For S3Objects, create a valid empty-range patch or read from a
	// real local filesystem fixture; here we construct a valid Swath patch with
	// ArmPatch on a local directory inventory so it has real Parquet parts.
	return &patchFixture{id: id, files: files, handle: handle, binding: binding, browser: browser, resolver: resolver, base: base}
}

func newFilesystemPatchFixture(t *testing.T) *patchFixture {
	t.Helper()
	tree := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "sub", "one.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{5}}}
	files := swathlist.NewInventoryFiles(t.TempDir(), id.String(), "inv_fs")
	if err := os.MkdirAll(files.Folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	listed := filepath.Join(t.TempDir(), "listing")
	res, err := swath.List(t.Context(), swath.ListOptions{
		Source:        tree,
		Output:        listed,
		OneFileSystem: true,
		Metadata:      "stat",
		Stdout:        io.Discard,
		Stderr:        io.Discard,
	})
	if err != nil || res.Status != swath.ListCompleted {
		t.Fatalf("swath.List = (%+v, %v)", res, err)
	}
	if err := os.CopyFS(files.Folder(), os.DirFS(listed)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.OwnerPath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	binding, err := storage.NewFilesystemRefreshBinding(storage.FormatFilesystemLocator(tree))
	if err != nil {
		t.Fatal(err)
	}
	binding = binding.OnAnotherMachine()
	src, err := bindingInventorySource(binding)
	if err != nil {
		t.Fatal(err)
	}
	openedListing, err := openSwathListing(t.Context(), files.Folder(), src, DatasetReads{})
	if err != nil {
		t.Fatal(err)
	}
	handle := storage.InventoryHandleRecord{
		Location:       files.Folder(),
		PublishedAt:    openedListing.published,
		ManifestSHA256: openedListing.manifest,
		Managed:        true,
	}
	_ = openedListing.Close()
	browser := newInventoryBrowser(staticHandleReader{handle: handle})
	t.Cleanup(func() { _ = browser.Close() })
	resolver := newRefreshObserverResolver("test", browser, resolverOptions{})
	base, err := resolver.OfferInventoryBase(t.Context(), id, binding, "sub", storage.InventoryInUse{ID: extid.Payload{7}, Completed: true, Handle: &handle})
	if err != nil || base == nil {
		t.Fatalf("OfferInventoryBase = (%+v, %v)", base, err)
	}

	// Mutate tree/sub and walk it with ArmPatch to produce a real patch + part.
	if err := os.WriteFile(filepath.Join(tree, "sub", "two.txt"), []byte("world!"), 0o644); err != nil {
		t.Fatal(err)
	}
	patchDir := t.TempDir()
	bound, err := localfs.NewSource("test").Bind(storage.FormatFilesystemLocator(tree))
	if err != nil {
		t.Fatal(err)
	}
	written, err := ArmPatch(bound, "sub", base.Manifest, base.BaseListsFolder, storage.CaptureWhole, patchDir)
	if err != nil {
		t.Fatalf("ArmPatch = %v", err)
	}
	if _, err := observation.ObserveMany(t.Context(), bound, observation.Target{Path: "sub"}, []string{"sub"}, observation.Limits{}); err != nil {
		t.Fatalf("ObserveMany = %v", err)
	}
	raw, err := written()
	if err != nil || len(raw) == 0 {
		t.Fatalf("written = (%d bytes, %v)", len(raw), err)
	}
	var decoded refresh.Patch
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Parts) == 0 {
		t.Fatal("expected at least one patch part")
	}
	return &patchFixture{
		id: id, files: files, handle: handle, binding: binding,
		browser: browser, resolver: resolver, base: base,
		patchDir: patchDir, patchBytes: raw, patch: decoded,
	}
}

func (f *patchFixture) openDirPart(name string) (*os.File, error) {
	dir, err := localfs.OpenFolder(f.patchDir)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.OpenPath(name)
}

func wantPatchAPIError(t *testing.T, err error, wantCode apierr.Code, wantReason, wantPart string) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		t.Fatalf("err = %v, want *apierr.Error %s (%s)", err, wantCode, wantReason)
	}
	if failure.Code() != wantCode {
		t.Errorf("code = %s, want %s (%v)", failure.Code(), wantCode, err)
	}
	if wantReason != "" {
		if got := failure.Details()["reason"]; got != wantReason {
			t.Errorf("reason = %v, want %q (details: %v)", got, wantReason, failure.Details())
		}
		if got := failure.Details()["field"]; got != "handle" {
			t.Errorf("field = %v, want handle", got)
		}
	}
	if wantPart != "" {
		if got := failure.Details()["part"]; got != wantPart {
			t.Errorf("part = %v, want %q", got, wantPart)
		}
	}
}

// TestPatchRefusalOrderAndReasons verifies I1 before C14, C15 before C16 (even
// with a wrong base), C16 before C17 (even with a missing part), C17 order
// (missing vs mismatch and symlink as part_missing), and I2 (Reserve UNAVAILABLE
// before copying parts).
func TestPatchRefusalOrderAndReasons(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	inv := func(f *patchFixture) storage.InventoryInUse {
		return storage.InventoryInUse{ID: extid.Payload{7}, Completed: true, Handle: &f.handle}
	}
	runCapture := func(t *testing.T, f *patchFixture, patch storage.ReceivedPatch) error {
		t.Helper()
		w := f.resolver.PatchWriter(f.id, f.binding, patch)
		defer func() { _ = w.(io.Closer).Close() }()
		_, err := w.CaptureRange(t.Context(), f.id, "sub", inv(f), storage.CaptureWhole)
		return err
	}

	t.Run("C15 before C16 with wrong base", func(t *testing.T) {
		f := newFilesystemPatchFixture(t)
		part := f.patch.Parts[0]
		cases := []struct {
			name   string
			mutate func(*refresh.Patch)
		}{
			{"null parts", func(p *refresh.Patch) { p.Parts = nil }},
			{"bad part path", func(p *refresh.Patch) { p.Parts = []refresh.PatchPart{{Path: "data/bad.parquet", SHA256: part.SHA256}} }},
			{"bad part sha256", func(p *refresh.Patch) { p.Parts = []refresh.PatchPart{{Path: part.Path, SHA256: "not-hex"}} }},
			{"duplicate part", func(p *refresh.Patch) { p.Parts = []refresh.PatchPart{part, part} }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				bad := f.patch
				bad.BaseManifestSHA256 = strings.Repeat("0", 64) // wrong base (C16)
				tc.mutate(&bad)
				raw, _ := json.Marshal(bad)
				err := runCapture(t, f, storage.ReceivedPatch{
					ReadManifest: func() ([]byte, error) { return raw, nil },
					OpenPart:     f.openDirPart,
					BeganAt:      now.Add(-time.Minute), EndedAt: now,
				})
				wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonNotAPatch, "")
			})
		}
	})

	t.Run("C16 wrong base before missing part", func(t *testing.T) {
		f := newFilesystemPatchFixture(t)
		bad := f.patch
		bad.BaseManifestSHA256 = strings.Repeat("0", 64)
		raw, _ := json.Marshal(bad)
		err := runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return raw, nil },
			OpenPart:     func(string) (*os.File, error) { return nil, fs.ErrNotExist },
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonOtherRead, "")
	})

	t.Run("C16 wrong range and disallowed places", func(t *testing.T) {
		f := newFilesystemPatchFixture(t)
		badPrefix := f.patch
		badPrefix.Prefix = []byte("other/")
		rawPrefix, _ := json.Marshal(badPrefix)
		err := runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return rawPrefix, nil },
			OpenPart:     f.openDirPart,
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonOtherRead, "")

		badPlaces := f.patch
		badPlaces.Ranges = append([]reader.RefreshedRange(nil), f.patch.Ranges...)
		badPlaces.Ranges[0].Unread = []reader.Unread{{Key: []byte("sub/secret"), Reason: reader.UnreadPermissionDenied}}
		rawPlaces, _ := json.Marshal(badPlaces)
		err = runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return rawPlaces, nil },
			OpenPart:     f.openDirPart,
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonNotAPatch, "")
	})

	t.Run("C17 missing part, mismatch, and link as part_missing", func(t *testing.T) {
		f := newFilesystemPatchFixture(t)
		partPath := f.patch.Parts[0].Path

		// Missing part.
		err := runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return f.patchBytes, nil },
			OpenPart:     func(string) (*os.File, error) { return nil, fs.ErrNotExist },
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonPartMissing, partPath)

		// Symlink in part's place is part_missing and never read.
		err = runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return f.patchBytes, nil },
			OpenPart:     func(string) (*os.File, error) { return nil, localfs.ErrNotRegularFile },
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonPartMissing, partPath)

		// Wrong bytes for part -> part_mismatch.
		wrongFile := filepath.Join(t.TempDir(), "wrong.parquet")
		if err := os.WriteFile(wrongFile, []byte("not the right bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		err = runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return f.patchBytes, nil },
			OpenPart:     func(string) (*os.File, error) { return os.Open(wrongFile) },
			BeganAt:      now.Add(-time.Minute), EndedAt: now,
		})
		wantPatchAPIError(t, err, apierr.CodeInvalidRequest, storage.PatchReasonPartMismatch, partPath)
	})

	t.Run("I1 lock failure precedes C14 missing patch.json", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("uses Unix symlink to trigger ErrVersionLock")
		}
		f := newFilesystemPatchFixture(t)
		if err := os.Remove(f.files.OwnerPath()); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "t")
		if err := os.WriteFile(target, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, f.files.OwnerPath()); err != nil {
			t.Fatal(err)
		}
		manifestCalled := false
		err := runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) {
				manifestCalled = true
				return nil, &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch}
			},
			OpenPart: f.openDirPart,
			BeganAt:  now.Add(-time.Minute), EndedAt: now,
		})
		if manifestCalled {
			t.Error("ReadManifest was called despite lock failure")
		}
		wantPatchAPIError(t, err, apierr.CodeUnavailable, "", "")
	})

	t.Run("I2 Reserve UNAVAILABLE refuses before copying any part", func(t *testing.T) {
		f := newFilesystemPatchFixture(t)
		var reservedBytes int64
		err := runCapture(t, f, storage.ReceivedPatch{
			ReadManifest: func() ([]byte, error) { return f.patchBytes, nil },
			OpenPart:     f.openDirPart,
			Reserve: func(_ context.Context, size int64) error {
				reservedBytes = size
				return apierr.New(apierr.CodeUnavailable, "no room", nil)
			},
			BeganAt: now.Add(-time.Minute), EndedAt: now,
		})
		if reservedBytes <= 0 {
			t.Errorf("Reserve called with %d bytes, want > 0", reservedBytes)
		}
		wantPatchAPIError(t, err, apierr.CodeUnavailable, "", "")
	})
}

// TestApplyPatchFromHeldDropOffWithRenamedFiles verifies applying a real patch
// staged at a real dropoff.DropOffs even after the files folder is renamed and
// replaced while held.
func TestApplyPatchFromHeldDropOffWithRenamedFiles(t *testing.T) {
	f := newFilesystemPatchFixture(t)
	dropDir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Microsecond)
	drops := dropoff.New(dropoff.Options{
		Folder: dropDir,
		Offers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: dropoff.UploadMaxBytes}},
		Now:    func() time.Time { return now },
		Over:   func(context.Context, extid.StorageID, string) (bool, error) { return false, nil },
	})
	t.Cleanup(drops.Close)

	planDigest := strings.Repeat("c", 64)
	made, err := drops.Reserve(t.Context(), dropoff.Reservation{
		Storage:         f.id,
		Kind:            dropoff.Upload,
		PlanTokenDigest: planDigest,
		ExpiresAt:       now.Add(time.Hour),
		Check:           func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := drops.Put(t.Context(), dropoff.File{
		Storage: f.id, Handle: made.Handle, Name: storage.PatchManifestName,
		Body: bytes.NewReader(f.patchBytes), Check: func(context.Context) error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	for _, part := range f.patch.Parts {
		data, err := os.ReadFile(filepath.Join(f.patchDir, filepath.FromSlash(part.Path)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := drops.Put(t.Context(), dropoff.File{
			Storage: f.id, Handle: made.Handle, Name: part.Path,
			Body: bytes.NewReader(data), Check: func(context.Context) error { return nil },
		}); err != nil {
			t.Fatal(err)
		}
	}

	held, err := drops.Open(t.Context(), storage.DropOffOpening{
		Storage: f.id, Handle: made.Handle, PlanTokenDigest: planDigest,
		Check: func(context.Context, storage.InventoryOrigin) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	// Rename files while held and plant corrupt files at the path.
	hsum := sha256.Sum256([]byte(made.Handle))
	filesPath := filepath.Join(dropDir, f.id.String(), hex.EncodeToString(hsum[:16]), "files")
	if err := os.Rename(filesPath, filepath.Join(t.TempDir(), "away")); err == nil {
		if err := os.MkdirAll(filesPath, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filesPath, storage.PatchManifestName), []byte("corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		testtemp.SkipOpenFolderRename(t, err)
	}

	patchSum := sha256.Sum256(f.patchBytes)
	received := storage.ReceivedPatch{
		ReadManifest: func() ([]byte, error) {
			file, err := held.OpenFile(storage.PatchManifestName)
			if err != nil {
				return nil, err
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil {
				return nil, err
			}
			got := sha256.Sum256(data)
			if got != patchSum {
				return nil, &storage.PatchRefusal{Reason: storage.PatchReasonDigestMismatch}
			}
			return data, nil
		},
		OpenPart: held.OpenFile,
		Reserve:  held.Reserve,
		BeganAt:  now.Add(-time.Minute),
		EndedAt:  now,
	}

	w := f.resolver.PatchWriter(f.id, f.binding, received)
	defer func() { _ = w.(io.Closer).Close() }()
	inUse := storage.InventoryInUse{ID: extid.Payload{7}, Completed: true, Handle: &f.handle}
	captured, err := w.CaptureRange(t.Context(), f.id, "sub", inUse, storage.CaptureWhole)
	if err != nil || !captured {
		t.Fatalf("CaptureRange = (%t, %v), want (true, nil)", captured, err)
	}
	read := storage.PathRead{
		StorageID: f.id, Path: "sub", Source: storage.ObservationSourceLive,
		BeganAt: now.Add(-time.Minute), EndedAt: now, ClientRead: true,
		Captured: map[string]bool{"sub": true},
		Found: map[string]storage.ObservationRecord{
			"sub": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 2, SizeBytes: new(int64(11))}},
		},
	}
	prepared, err := w.PrepareVersion(t.Context(), read, nil)
	if err != nil || prepared == nil {
		t.Fatalf("PrepareVersion = (%+v, %v), want non-nil version", prepared, err)
	}
	if prepared.ManifestSHA256 == f.base.ManifestSHA256 {
		t.Errorf("new version manifest unchanged: %s", prepared.ManifestSHA256)
	}
}

// TestClientPatchPreservesBlockedPath verifies that preparing a version from a
// client refresh patch preserves a client's Blocked path instead of remeasuring
// it from the new version's rows or declining on noneCreated, even when the
// patch's rows contain an entry at that path.
func TestClientPatchPreservesBlockedPath(t *testing.T) {
	f := newFilesystemPatchFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	received := storage.ReceivedPatch{
		ReadManifest: func() ([]byte, error) { return f.patchBytes, nil },
		OpenPart:     f.openDirPart,
		BeganAt:      now.Add(-time.Minute),
		EndedAt:      now,
	}

	w := f.resolver.PatchWriter(f.id, f.binding, received)
	defer func() { _ = w.(io.Closer).Close() }()
	inUse := storage.InventoryInUse{ID: extid.Payload{7}, Completed: true, Handle: &f.handle}
	captured, err := w.CaptureRange(t.Context(), f.id, "sub", inUse, storage.CaptureWhole)
	if err != nil || !captured {
		t.Fatalf("CaptureRange = (%t, %v), want (true, nil)", captured, err)
	}

	// sub/two.txt is present in the patch's new version rows, but the client
	// reported it blocked (not reached) and not in Found.
	read := storage.PathRead{
		StorageID: f.id, Path: "sub", Source: storage.ObservationSourceLive,
		BeganAt: now.Add(-time.Minute), EndedAt: now, ClientRead: true,
		Captured: map[string]bool{"sub": true, "sub/two.txt": true},
		Found: map[string]storage.ObservationRecord{
			"sub": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 2, SizeBytes: new(int64(11))}},
		},
		Blocked: map[string]bool{"sub/two.txt": true},
	}
	prepared, err := w.PrepareVersion(t.Context(), read, nil)
	if err != nil || prepared == nil {
		t.Fatalf("PrepareVersion = (%+v, %v), want non-nil version", prepared, err)
	}
	if !prepared.Read.Blocked["sub/two.txt"] {
		t.Fatalf("prepared.Read.Blocked = %v, want sub/two.txt preserved", prepared.Read.Blocked)
	}
	if _, found := prepared.Read.Found["sub/two.txt"]; found {
		t.Fatalf("prepared.Read.Found unexpectedly replaced blocked sub/two.txt: %+v", prepared.Read.Found["sub/two.txt"])
	}

	earlier := now.Add(-time.Hour)
	settled, err := prepared.VersionRead().SettleRegistered([]storage.RegisteredPathState{
		{Path: "sub", RegisteredAt: earlier},
		{Path: "sub/two.txt", RegisteredAt: earlier},
	})
	if err != nil {
		t.Fatalf("SettleRegistered = %v", err)
	}
	if settled.Result.UpdatedCount != 1 || settled.Result.UnchangedCount != 1 ||
		len(settled.Result.Unchanged) != 1 ||
		settled.Result.Unchanged[0] != (storage.UnchangedPath{Path: "sub/two.txt", Reason: storage.UnchangedNotReached}) {
		t.Fatalf("settled = %+v, want sub updated and sub/two.txt kept as not_reached", settled.Result)
	}
}

// TestClientPatchNormalizesRangeTimestampsToServerWindow verifies that valid
// client-reported RefreshedRange timestamps inside [BeganAt, EndedAt] are
// normalized to the server's [BeganAt, EndedAt] window before persisting into
// the new manifest so no client clock influences settlement.
func TestClientPatchNormalizesRangeTimestampsToServerWindow(t *testing.T) {
	f := newFilesystemPatchFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	began := now.Add(-time.Minute)
	ended := now

	// Rewrite patch.json ranges to a client-chosen sub-interval strictly inside
	// [began, ended] (valid, so C16 accepts it, yet shifted forward from began).
	var patch refresh.Patch
	if err := json.Unmarshal(f.patchBytes, &patch); err != nil {
		t.Fatalf("unmarshal patch.json: %v", err)
	}
	clientStart := began.Add(45 * time.Second)
	clientEnd := ended.Add(-5 * time.Second)
	for i := range patch.Ranges {
		patch.Ranges[i].ListingStartedAt = clientStart
		patch.Ranges[i].ListingFinishedAt = clientEnd
	}
	shiftedBytes, err := json.Marshal(patch)
	if err != nil {
		t.Fatalf("marshal shifted patch.json: %v", err)
	}

	received := storage.ReceivedPatch{
		ReadManifest: func() ([]byte, error) { return shiftedBytes, nil },
		OpenPart:     f.openDirPart,
		BeganAt:      began,
		EndedAt:      ended,
	}
	w := f.resolver.PatchWriter(f.id, f.binding, received)
	defer func() { _ = w.(io.Closer).Close() }()
	inUse := storage.InventoryInUse{ID: extid.Payload{7}, Completed: true, Handle: &f.handle}
	captured, err := w.CaptureRange(t.Context(), f.id, "sub", inUse, storage.CaptureWhole)
	if err != nil || !captured {
		t.Fatalf("CaptureRange = (%t, %v), want (true, nil)", captured, err)
	}
	read := storage.PathRead{
		StorageID: f.id, Path: "sub", Source: storage.ObservationSourceLive,
		BeganAt: began, EndedAt: ended, ClientRead: true,
		Captured: map[string]bool{"sub": true},
		Found: map[string]storage.ObservationRecord{
			"sub": {Kind: observation.KindDirectory, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 2, SizeBytes: new(int64(11))}},
		},
	}
	prepared, err := w.PrepareVersion(t.Context(), read, nil)
	if err != nil || prepared == nil {
		t.Fatalf("PrepareVersion = (%+v, %v), want non-nil version", prepared, err)
	}
	snap := swathtest.OpenSnapshot(t, f.handle.Location, prepared.ManifestSHA256)
	meta := snap.Metadata()
	if len(meta.RefreshedRanges) == 0 {
		t.Fatal("new manifest has no RefreshedRanges")
	}
	for _, r := range meta.RefreshedRanges {
		if !r.ListingStartedAt.Equal(began) || !r.ListingFinishedAt.Equal(ended) {
			t.Errorf("RefreshedRange %q window = [%v, %v], want server [%v, %v]", string(r.StartKey), r.ListingStartedAt, r.ListingFinishedAt, began, ended)
		}
	}
}

// TestOfferInventoryBaseAcceptsR2Buckets verifies that OfferInventoryBase
// offers a patch base for an R2 Bucket (both by *.r2.cloudflarestorage.com
// endpoint and by custom host with compat=r2) on a prefix path, while still
// declining an exact key.
func TestOfferInventoryBaseAcceptsR2Buckets(t *testing.T) {
	f := newBucketPatchFixture(t)
	inUse := storage.InventoryInUse{ID: extid.Payload{9}, Completed: true, Handle: &f.handle}

	for _, tc := range []struct {
		name    string
		options map[string]string
	}{
		{
			name: "r2.cloudflarestorage.com host",
			options: map[string]string{
				"region":       "auto",
				"endpoint_url": "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com",
				"path_style":   "true",
			},
		},
		{
			name: "custom host with compat=r2",
			options: map[string]string{
				"region":       "auto",
				"endpoint_url": "https://r2-alias.example",
				"path_style":   "true",
				"compat":       "r2",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding, err := storage.NewBucketRefreshBinding(storage.BucketRefreshBinding{
				Provider:  storage.BucketProviderS3,
				Namespace: tc.options["endpoint_url"],
				Name:      "fixture-bucket",
				Options:   tc.options,
			})
			if err != nil {
				t.Fatal(err)
			}
			base, err := f.resolver.OfferInventoryBase(t.Context(), f.id, binding, "bulk/", inUse)
			if err != nil || base == nil {
				t.Fatalf("OfferInventoryBase(bulk/) = (%+v, %v), want non-nil inventory base", base, err)
			}
			if base.ManifestSHA256 != strings.ToLower(f.handle.ManifestSHA256) {
				t.Errorf("base.ManifestSHA256 = %q, want %q", base.ManifestSHA256, strings.ToLower(f.handle.ManifestSHA256))
			}

			exactBase, err := f.resolver.OfferInventoryBase(t.Context(), f.id, binding, "bulk", inUse)
			if err != nil || exactBase != nil {
				t.Fatalf("OfferInventoryBase(exact key) = (%+v, %v), want (nil, nil)", exactBase, err)
			}
		})
	}
}
