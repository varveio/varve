// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/refresh"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
)

// A client refresh patch (completePathRefresh with handle) is written into the
// inventory in use by the same flow as the server's own read (versionObserver).
// Only the walk is the client's, staged at a held drop-off and applied through
// Swath's ApplyPatchRequest.PatchFiles.

// errOwnOutputHeld declines an inventory base for a client's read of a folder
// that holds the listing's own output. The client does not know those folders,
// and its walk would not leave them out.
var errOwnOutputHeld = errors.New("the folder holds the listing's own output")

// errLockMissing wraps fs.ErrNotExist from LockVersions so declinesPatch
// recognizes an inventory whose files are being removed without swallowing
// unrelated fs.ErrNotExist errors during writes.
type errLockMissing struct{ err error }

func (e errLockMissing) Error() string { return e.err.Error() }
func (e errLockMissing) Unwrap() error { return e.err }

// errInventoryPartFault marks a RefusalError met during ApplyPatch that names a
// part of the stored inventory rather than one listed in patch.json (group 1).
type errInventoryPartFault struct{ err error }

func (e errInventoryPartFault) Error() string { return e.err.Error() }
func (e errInventoryPartFault) Unwrap() error { return e.err }

// errDropOffRead marks an I/O failure reading an existing part at the drop-off
// (group 2, INTERNAL rather than a client patch refusal).
type errDropOffRead struct{ err error }

func (e errDropOffRead) Error() string { return e.err.Error() }
func (e errDropOffRead) Unwrap() error { return e.err }

// clientRanges is the storage kind's ranges for a read a client made, with no
// live source. It is armed with the client's patch in place of a walk. Without
// a patch it only finds an inventory base (OfferInventoryBase).
type clientRanges struct {
	versionRanges

	// patch is the client's, nil when the inventory base alone is found.
	patch *storage.ReceivedPatch

	// decoded holds patch.json once readPatch succeeds (C14 and C15).
	decoded refresh.Patch

	// baseListsFolder is whether the listing last armed against holds a folder
	// at the path.
	baseListsFolder bool
}

// ObserveMany refuses: a client's read is made on the client.
func (ranges *clientRanges) ObserveMany(context.Context, observation.Target, []string, observation.Limits) ([]observation.TargetResult, error) {
	return nil, errors.New("local: a client's read is made on the client, not on the server")
}

// readPatch executes checks C14 and C15 right after LockVersions (before
// admission, lease, and C16).
func (ranges *clientRanges) readPatch() error {
	raw, err := ranges.patch.ReadManifest()
	if err != nil {
		return err
	}
	var patch refresh.Patch
	if err := json.Unmarshal(raw, &patch); err != nil {
		return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json is not a readable patch", Err: err}
	}
	if err := checkPatchParts(patch); err != nil {
		return err
	}
	ranges.decoded = patch
	return nil
}

// checkPatchParts performs check C15 on a decoded refresh.Patch: parts must be
// present and non-null (empty is valid), at most reader.MaxParts, each path a
// valid patch part path (swathlist.IsPatchPartPath) with a valid 64 lowercase
// hex SHA-256 and no duplicate path.
func checkPatchParts(patch refresh.Patch) error {
	if patch.Parts == nil {
		return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json does not list parts"}
	}
	if len(patch.Parts) > reader.MaxParts {
		return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json lists too many parts"}
	}
	seen := make(map[string]struct{}, len(patch.Parts))
	for _, part := range patch.Parts {
		if !swathlist.IsPatchPartPath(part.Path) {
			return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json lists an invalid part path"}
		}
		if !isHex64(part.SHA256) {
			return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json lists a part with an invalid SHA-256"}
		}
		if _, dup := seen[part.Path]; dup {
			return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "patch.json lists a part more than once"}
		}
		seen[part.Path] = struct{}{}
	}
	return nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// arm checks C16 (base version, walked range, allowed places) and applies the
// patch into the inventory's folder (C17 and C18). Without a patch, it only
// discovers the allowed scope for OfferInventoryBase.
func (ranges *clientRanges) arm(ctx context.Context, path string, listed swathsource.Inventory, prepare *rangePrepare) (rangeCapture, error) {
	if len(prepare.ownOutput) > 0 {
		return nil, errOwnOutputHeld
	}
	allowed, held, err := ranges.scopes(ctx, path, listed, prepare)
	if err != nil {
		return nil, err
	}
	ranges.baseListsFolder = held
	if ranges.patch == nil {
		return &clientRangeCapture{prefix: allowed[0], err: errReadNotWhole}, nil
	}

	patch := ranges.decoded
	prefix := string(patch.Prefix)
	switch {
	case strings.ToLower(patch.BaseManifestSHA256) != prepare.base:
		return nil, &storage.PatchRefusal{Reason: storage.PatchReasonOtherRead, Message: "the patch is for another version of the inventory"}
	case !slices.Contains(allowed, prefix):
		return nil, &storage.PatchRefusal{Reason: storage.PatchReasonOtherRead, Message: "the patch is not a walk of the range a read of the path walks"}
	case prefix != allowed[0] && !ranges.patch.PathNotFolder:
		return nil, &storage.PatchRefusal{Reason: storage.PatchReasonOtherRead, Message: "the patch walks the folder that holds the path, which a read walks only when the path is no longer a folder"}
	case !placesAllowed(patch.Ranges, prepare):
		return nil, &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "the patch records places that a read of this path does not record"}
	case prefix != allowed[0] && ranges.patch.HolderDropped:
		return nil, errReadNotWhole
	}
	prepare.apply(ctx, patch, *ranges.patch)
	if prepare.err != nil {
		return nil, prepare.err
	}
	return &clientRangeCapture{prefix: prefix}, nil
}

func (ranges *clientRanges) disarm() {}

// placesAllowed reports whether ranges record only places prepare lets a walk
// record. That is any with allowUnread, and nested mounts alone with
// allowOtherDevice. Past swath's bound a range records those as a count of 0
// unreadable entries.
func placesAllowed(ranges []reader.RefreshedRange, prepare *rangePrepare) bool {
	if prepare.allowUnread {
		return true
	}
	for _, r := range ranges {
		if r.UnreadTruncated && (!prepare.allowOtherDevice || r.Unreadable == nil || *r.Unreadable != 0) {
			return false
		}
		for _, place := range r.Unread {
			if !prepare.allowOtherDevice || place.Reason != reader.UnreadOtherDevice {
				return false
			}
		}
	}
	return true
}

// patchFilesSource adapts a held drop-off's OpenFile and Reserve to
// seekparquet.Source for Swath's ApplyPatchRequest.PatchFiles. On the first
// Open (after Swath's admitPatch checks C16), it sums regular part sizes and
// reserves them once before any part is copied.
type patchFilesSource struct {
	open       func(name string) (*os.File, error)
	reserve    func(ctx context.Context, size int64) error
	parts      []refresh.PatchPart
	opened     bool
	reserved   bool
	reserveErr error
}

func (source *patchFilesSource) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	source.opened = true
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	if !source.reserved && source.reserve != nil {
		source.reserved = true
		if err := source.reserveAll(ctx); err != nil {
			source.reserveErr = err
			return nil, err
		}
	}
	file, err := source.open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: localfs.ErrNotRegularFile}
	}
	return folderFile{File: file, size: info.Size()}, nil
}

// reserveAll sums the sizes of all listed parts when every listed part is an
// existing regular file, and reserves the total before Swath copies any part.
// If any part is missing or irregular, reservation is skipped so C17 reports
// the exact part_missing or earlier part_mismatch.
func (source *patchFilesSource) reserveAll(ctx context.Context) error {
	var total int64
	for _, part := range source.parts {
		file, err := source.open(part.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, localfs.ErrNotRegularFile) || isNotDirOrNameTooLong(err) {
				return nil
			}
			return nil
		}
		info, statErr := file.Stat()
		_ = file.Close()
		if statErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
	}
	if total == 0 {
		return nil
	}
	return source.reserve(ctx, total)
}

// classifyApplyPatchError turns an ApplyPatch failure into the exact C16-C18
// PatchRefusal, reserve error, group-1 inventory fault, group-2 read/write
// failure, or group-3 decline.
func classifyApplyPatchError(ctx context.Context, patch refresh.Patch, received storage.ReceivedPatch, files *patchFilesSource, result refresh.Result, err error) error {
	if files.reserveErr != nil {
		return files.reserveErr
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if !errors.Is(err, refresh.ErrInvalidPatch) {
		return err
	}

	// Swath only opens PatchFiles after admitPatch succeeds (C16). If Open was
	// never called, admitPatch refused the patch ranges before reading any part.
	if !files.opened {
		return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "the patch ranges are not valid for this path", Err: err}
	}

	// A RefusalError naming a part not listed in patch.json is damage in the
	// stored inventory (group 1), not a fault of the client's patch.
	if refusal, ok := errors.AsType[*seekparquet.RefusalError](err); ok && refusal.Part != "" && !patchListsPart(patch.Parts, refusal.Part) {
		return errInventoryPartFault{err: err}
	}

	// Re-check listed parts in patch.json order to report the exact C17
	// part_missing or part_mismatch, or a group-2 drop-off read failure.
	if partErr := verifyPatchParts(ctx, patch.Parts, received.OpenPart); partErr != nil {
		return partErr
	}

	// If ApplyPatch failed opening an existing drop-off part with a system
	// error that is neither missing nor non-regular, classify as group 2.
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok &&
		!errors.Is(pathErr, fs.ErrNotExist) && !errors.Is(pathErr, localfs.ErrNotRegularFile) && !isNotDirOrNameTooLong(pathErr) {
		return errDropOffRead{err: err}
	}

	// All parts are present with matching SHA-256: C18 row/schema/limit fault.
	return &storage.PatchRefusal{Reason: storage.PatchReasonNotAPatch, Message: "the patch's rows or parts are not valid", Err: err}
}

func patchListsPart(parts []refresh.PatchPart, name string) bool {
	for _, part := range parts {
		if part.Path == name {
			return true
		}
	}
	return false
}

// verifyPatchParts verifies each part in patch.json order: missing or irregular
// files return C17 part_missing, mismatched SHA-256 returns C17 part_mismatch,
// and unexpected I/O errors return errDropOffRead (group 2).
func verifyPatchParts(ctx context.Context, parts []refresh.PatchPart, open func(string) (*os.File, error)) error {
	for _, part := range parts {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		file, err := open(part.Path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, localfs.ErrNotRegularFile) || isNotDirOrNameTooLong(err) {
				return &storage.PatchRefusal{Reason: storage.PatchReasonPartMissing, Part: part.Path, Message: fmt.Sprintf("patch part %s is missing", part.Path), Err: err}
			}
			return errDropOffRead{err: err}
		}
		info, statErr := file.Stat()
		if statErr != nil {
			_ = file.Close()
			return errDropOffRead{err: statErr}
		}
		if !info.Mode().IsRegular() {
			_ = file.Close()
			return &storage.PatchRefusal{Reason: storage.PatchReasonPartMissing, Part: part.Path, Message: fmt.Sprintf("patch part %s is not a regular file", part.Path)}
		}
		hash := sha256.New()
		_, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if copyErr != nil {
			return errDropOffRead{err: copyErr}
		}
		if closeErr != nil {
			return errDropOffRead{err: closeErr}
		}
		if hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
			return &storage.PatchRefusal{Reason: storage.PatchReasonPartMismatch, Part: part.Path, Message: fmt.Sprintf("patch part %s does not match its SHA-256", part.Path)}
		}
	}
	return nil
}

// declinesPatch classifies an error met while applying a client refresh patch
// into groups 1 and 3 (declined: publish figures alone and log a fixed reason
// word) versus group 2 (server read/write failure: return an error).
func declinesPatch(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	// Group 2 explicit sentinel: never decline a drop-off read failure or a
	// closed browser.
	var dropRead errDropOffRead
	if errors.As(err, &dropRead) || errors.Is(err, errBrowserClosed) || isDiskFull(err) {
		return "", false
	}
	// Group 1: the inventory's stored data is bad or incompatible.
	var invFault errInventoryPartFault
	switch {
	case errors.As(err, &invFault):
		return "damaged_inventory", true
	case faultInListing(err):
		return "damaged_inventory", true
	case indexLimit(err), errors.Is(err, storage.ErrIndexLimit):
		return "inventory_limit", true
	case errors.Is(err, fs.ErrExist):
		return "part_conflict", true
	case errors.Is(err, refresh.ErrIncompatibleDataset):
		return "incompatible_inventory", true
	}
	// Group 3: nothing failed; the inventory takes no version of this read.
	var lockMissing errLockMissing
	var invDeleted errInventoryDeleted
	switch {
	case errors.Is(err, errNotVersioned), errors.Is(err, errRefreshSourceRefused),
		errors.Is(err, errNoPrefix), errors.Is(err, errWalkRefused),
		errors.Is(err, swathlist.ErrNoVersions):
		return "not_versioned", true
	case errors.As(err, &lockMissing), errors.Is(err, errManifestMissing),
		errors.Is(err, errDatasetMissing), errors.As(err, &invDeleted):
		return "inventory_missing", true
	case errors.Is(err, errOwnOutputMoved), errors.Is(err, errOwnOutputHeld):
		return "own_output", true
	case errors.Is(err, errReadNotWhole), errors.Is(err, refresh.ErrIncompleteWalk):
		return "read_not_whole", true
	}
	// Group 2: any other error (I/O error, permission error, etc.).
	return "", false
}

// clientPatchError turns a group-2 failure into UNAVAILABLE (disk full, I2) or
// INTERNAL (any other read or write failure, I3).
func clientPatchError(err error) error {
	if isDiskFull(err) {
		return apierr.Wrap(apierr.CodeUnavailable, "the server's disk is full; send the completion again later", nil, err)
	}
	return apierr.Wrap(apierr.CodeInternal, "the server could not write the refresh patch into the inventory", nil, err)
}

// clientRangeCapture is the capture of a client's read. err is why the range
// was written into no version, nil when it was.
type clientRangeCapture struct {
	prefix string
	err    error
}

func (capture *clientRangeCapture) Prefix() string { return capture.prefix }

func (capture *clientRangeCapture) Err() error { return capture.err }

// clientObserver is the versionObserver of a read a client made, and its
// ranges. A Bucket's arms as the server's own read would, at a Cloudflare R2
// endpoint too (bindingBucket).
func (resolver *refreshObserverResolver) clientObserver(binding storage.RefreshBinding, patch *storage.ReceivedPatch) (*versionObserver, *clientRanges) {
	live := resolver.liveResolver
	ranges := &clientRanges{patch: patch}
	if bucket, ok := binding.Bucket(); ok {
		ranges.versionRanges = &bucketRanges{bucketObserver: &bucketObserver{version: live.version, provider: bucket.Provider, walkRefused: swathsource.WalkRefused(bindingBucket(bucket))}}
	} else {
		ranges.versionRanges = &filesystemRanges{binding: binding, version: live.version}
	}
	return &versionObserver{versionRanges: ranges, inventories: live.inventories, limits: live.limits, binding: binding, client: true}, ranges
}

// OfferInventoryBase is storage.PatchVersions.OfferInventoryBase. It arms and
// disarms the capture of the server's own read of path, in the strict mode: the
// mode changes no answer. A version that swath would take no patch of the read
// into (refresh.CheckPatchBase) is no inventory base.
func (resolver *refreshObserverResolver) OfferInventoryBase(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, path string, inventory storage.InventoryInUse) (*storage.InventoryBase, error) {
	observer, ranges := resolver.clientObserver(binding, nil)
	defer observer.Close()
	captured, err := observer.CaptureRange(ctx, id, path, inventory, storage.CaptureFolder)
	if err != nil || !captured {
		return nil, err
	}

	lease := observer.armed.lease
	manifest := lease.listing.Metadata().Manifest.Manifest
	if refresh.CheckPatchBase(manifest, []byte(observer.armed.captured.Prefix())) != nil {
		return nil, nil
	}
	return &storage.InventoryBase{
		InventoryVersion: storage.InventoryVersion{InventoryID: inventory.ID, ManifestSHA256: strings.ToLower(lease.handle.ManifestSHA256)},
		Manifest:         manifest,
		BaseListsFolder:  ranges.baseListsFolder,
	}, nil
}

// PatchWriter is storage.PatchVersions.PatchWriter.
func (resolver *refreshObserverResolver) PatchWriter(_ extid.StorageID, binding storage.RefreshBinding, patch storage.ReceivedPatch) storage.RangeVersionWriter {
	observer, _ := resolver.clientObserver(binding, &patch)
	return observer
}

var _ storage.PatchVersions = (*refreshObserverResolver)(nil)

// ArmPatch arms observer, the live observer of a read on the client, to write
// its next read's walk of path as a patch (refresh.ReadPatch). observer is a
// Filesystem's bound source, or a Bucket's that OpenLiveBucket opened. The
// patch is of the version whose manifest is base, and goes into the existing
// folder dir. baseListsFolder says the version holds a folder at path
// (storage.InventoryBase).
//
// written is the patch the walk wrote, as JSON, with its parts in dir. It is
// nil when the read wrote none: it walked no range whole, or swath refused the
// walk.
func ArmPatch(observer observation.MultiSource, path string, base []byte, baseListsFolder bool, mode storage.CaptureMode, dir string) (written func() ([]byte, error), err error) {
	prepare := &rangePrepare{
		required: mode != storage.CaptureWhole,
		unlock:   func() {},
		patch:    &patchOut{base: base, dir: dir},
	}
	var captured rangeCapture
	switch live := observer.(type) {
	case interface{ Capture(*localfs.FolderCapture) }:
		prepare.allowUnread, prepare.allowOtherDevice = recordedPlaces(mode, true)
		capture := folderCapture(prepare, baseListsFolder)
		live.Capture(capture)
		captured = capture
	case *bucketObserver:
		if capture, err := live.arm(path, prepare); err == nil {
			captured = capture
		}
	default:
		return nil, errors.New("this read cannot be written as a patch")
	}
	return func() ([]byte, error) {
		if captured == nil || captured.Err() != nil || prepare.err != nil || !prepare.prepared {
			return nil, nil
		}
		patch := prepare.patch.written
		if patch.Parts == nil {
			// The server refuses a patch.json that lists no parts at all, and
			// takes an empty list.
			patch.Parts = []refresh.PatchPart{}
		}
		return json.Marshal(patch)
	}, nil
}
