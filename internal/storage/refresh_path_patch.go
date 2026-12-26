// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// ErrNotRegularFile reports that an opened path is a link or non-regular file.
var ErrNotRegularFile = errors.New("not a regular file")

const (
	// PatchManifestName is the path of the Swath patch descriptor inside a
	// refresh-patch drop-off.
	PatchManifestName = "patch.json"

	// MaxPatchManifestBytes bounds patch.json in a refresh-patch drop-off.
	MaxPatchManifestBytes int64 = 16 << 20
)

// Reasons of INVALID_REQUEST for refresh patches (C14 to C18 and R4).
const (
	PatchReasonNotAPatch       = "not_a_patch"
	PatchReasonDigestMismatch  = "digest_mismatch"
	PatchReasonOtherRead       = "other_read"
	PatchReasonPartMissing     = "part_missing"
	PatchReasonPartMismatch    = "part_mismatch"
	PatchReasonNoInventoryBase = "no_inventory_base"
)

// PlanNoInventoryBase returns the INVALID_REQUEST error for a refresh plan
// that offered no inventory base (R4 and C5).
func PlanNoInventoryBase() error {
	return apierr.New(apierr.CodeInvalidRequest, "the refresh plan gave no inventory base", map[string]any{
		"field":  "plan_token",
		"reason": PatchReasonNoInventoryBase,
	})
}

// PatchRefusal is a client-fault refusal of a refresh patch at a drop-off
// (C14 to C18), carrying the contract's reason and, for part_missing and
// part_mismatch, the part's path.
type PatchRefusal struct {
	Reason  string
	Part    string
	Message string
	Err     error
}

func (refusal *PatchRefusal) Error() string {
	if refusal.Message != "" {
		return refusal.Message
	}
	if refusal.Err != nil {
		return refusal.Err.Error()
	}
	return "the drop-off holds no valid refresh patch"
}

func (refusal *PatchRefusal) Unwrap() error {
	return refusal.Err
}

// APIError turns refusal into the contract's INVALID_REQUEST error naming
// field "handle".
func (refusal *PatchRefusal) APIError() error {
	details := map[string]any{
		"field":  "handle",
		"reason": refusal.Reason,
	}
	if refusal.Part != "" {
		details["part"] = refusal.Part
	}
	return apierr.Wrap(apierr.CodeInvalidRequest, refusal.Error(), details, refusal)
}

// InventoryBase is the version that a client's read of a path may be written
// into, with its manifest. BaseListsFolder says whether its listing holds a
// folder at the path, which settles the folder a Filesystem's read walks.
type InventoryBase struct {
	InventoryVersion
	Manifest        []byte
	BaseListsFolder bool
}

// ReceivedPatch is a client's patch of the plan's InventoryBase staged at a
// held drop-off (api/v1/spec/api/completePathRefresh-patch.md).
type ReceivedPatch struct {
	// ReadManifest opens and reads patch.json from the held drop-off, verifying
	// its size and SHA-256 digest (C14). It is called after the inventory lock
	// is acquired so lock failures precede C14.
	ReadManifest func() ([]byte, error)

	// OpenPart opens a listed part from the held drop-off's files folder.
	OpenPart func(name string) (*os.File, error)

	// Reserve reserves size bytes for the patch's copy in the server's staging
	// budget before parts are copied (DropOff.Reserve). Nil skips reservation.
	Reserve func(ctx context.Context, size int64) error

	// BeganAt and EndedAt are the read's times by the server's clock, bounding
	// the walk window recorded in the new version.
	BeganAt, EndedAt time.Time

	// PathNotFolder says that the read found no folder at the path. Only then
	// may the patch be a walk of the folder that holds the path.
	PathNotFolder bool

	// HolderDropped says that a walk of that folder is declined before it is
	// written, as another path is registered in it (Refresher.registeredBeside).
	HolderDropped bool
}

// PatchVersions writes clients' path refreshes into the inventory in use.
type PatchVersions interface {
	// OfferInventoryBase is the version that a client's read of path may be
	// written into, nil when the inventory takes none. It writes nothing. An
	// inventory whose recorded version is gone is ErrInventoryVersionChanged.
	OfferInventoryBase(ctx context.Context, id extid.StorageID, binding RefreshBinding, path string, inventory InventoryInUse) (*InventoryBase, error)

	// PatchWriter is the writer whose CaptureRange checks and applies patch
	// into the inventory as a new version.
	PatchWriter(id extid.StorageID, binding RefreshBinding, patch ReceivedPatch) RangeVersionWriter
}

// patchAt builds a ReceivedPatch reading patch.json and parts from drop, a
// held drop-off. expectedSHA256 is the lowercase hex SHA-256 of patch.json
// given in patch_manifest_digest.
func patchAt(drop DropOff, expectedSHA256 string, beganAt, endedAt time.Time, pathNotFolder, holderDropped bool) ReceivedPatch {
	return ReceivedPatch{
		ReadManifest: func() ([]byte, error) {
			return readPatchManifest(drop, expectedSHA256)
		},
		OpenPart:      drop.OpenFile,
		Reserve:       drop.Reserve,
		BeganAt:       beganAt,
		EndedAt:       endedAt,
		PathNotFolder: pathNotFolder,
		HolderDropped: holderDropped,
	}
}

// readPatchManifest performs check C14 on drop: patch.json must be a regular
// file of at most MaxPatchManifestBytes whose SHA-256 matches expectedSHA256.
// Unexpected I/O errors are returned unwrapped so the caller treats them as
// server failures (group 2).
func readPatchManifest(drop DropOff, expectedSHA256 string) ([]byte, error) {
	file, err := drop.OpenFile(PatchManifestName)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrNotRegularFile) {
			return nil, &PatchRefusal{Reason: PatchReasonNotAPatch, Message: "the drop-off has no readable patch.json", Err: err}
		}
		return nil, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &PatchRefusal{Reason: PatchReasonNotAPatch, Message: "patch.json is not a regular file"}
	}
	if info.Size() > MaxPatchManifestBytes {
		return nil, &PatchRefusal{Reason: PatchReasonNotAPatch, Message: "patch.json exceeds 16 MiB"}
	}

	data, err := io.ReadAll(io.LimitReader(file, MaxPatchManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxPatchManifestBytes {
		return nil, &PatchRefusal{Reason: PatchReasonNotAPatch, Message: "patch.json exceeds 16 MiB"}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != expectedSHA256 {
		return nil, &PatchRefusal{Reason: PatchReasonDigestMismatch, Message: "patch.json does not match patch_manifest_digest"}
	}
	return data, nil
}
