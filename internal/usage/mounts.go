// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"github.com/varveio/swath/reader/listing"
)

// Mount is one listing placed in a combined run at Path: "" for the run's
// root, else a key prefix ending in "/", where every key of Objects starts.
type Mount struct {
	Path    string
	Objects Scanner

	// RootAllocatedBytes is the listing root directory's own saved allocation,
	// or nil when the listing did not record it.
	RootAllocatedBytes *int64

	// BelowRoot says that the listing starts at a folder below Path, which
	// Objects supplies, as Run.BelowRoot says of a run: the entry at Path is
	// then of no listing, and no figure counts it.
	BelowRoot bool
}

// Mounted scans several listings as one run, each at its Mount's place, as
// a machine's usage report combines its Filesystems. A deeper mount owns its
// place: a listing's keys at it, the mount point's entry or a file of that
// name, and below it are left out and that mount's are counted there
// instead. Each mount root is represented even when the listing has no
// rows, but for one whose listing starts below it (BelowRoot). Compute
// supplies the combined root at the empty path. Hard-linked
// files are identified within each listing. No two mounts may share a place.
func Mounted(mounts []Mount) *MountedObjects {
	return &MountedObjects{mounts: mounts, yielded: make([]atomic.Bool, len(mounts))}
}

// MountedObjects is the Scanner Mounted returns. It notes which listings
// handed over an entry inside a scanned scope (Yielded).
type MountedObjects struct {
	mounts  []Mount
	yielded []atomic.Bool
}

// Yielded reports which mounts supplied an inventory row strictly inside
// the scope of the last successful scan.
func (objects *MountedObjects) Yielded() []bool {
	yielded := make([]bool, len(objects.yielded))
	for index := range objects.yielded {
		yielded[index] = objects.yielded[index].Load()
	}

	return yielded
}

// ScanBatches scans each mount that the scope reaches, at its place.
func (objects *MountedObjects) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(Batch) error) error {
	scope := string(prefix)
	yielded := make([]atomic.Bool, len(objects.mounts))
	rescan := false
	for index, mount := range objects.mounts {
		if err := ctx.Err(); err != nil {
			return err
		}
		inner, ok := mountScope(mount.Path, scope)
		if !ok {
			continue
		}
		shadows := objects.below(mount.Path)
		if hidden(shadows, inner) {
			continue
		}

		err := mount.Objects.ScanBatches(ctx, []byte(inner), workers, func(batch Batch) error {
			mounted := newMountedBatch(batch, mount.Path, shadows, index+1)
			if mounted.holdsBeyond(prefix) {
				yielded[index].Store(true)
			}
			return fn(mounted)
		})
		if errors.Is(err, errRescan) {
			rescan = true
			continue
		}
		if err != nil {
			return err
		}
		// The engine accounts for the combined root itself.
		if mount.Path != "" && !mount.BelowRoot && len(mount.Path) >= len(scope) {
			if err := fn(directoryBatch{key: []byte(mount.Path), mountRoot: true, allocated: mount.RootAllocatedBytes}); err != nil {
				return err
			}
		}
	}

	if rescan {
		return errRescan
	}
	for index := range yielded {
		objects.yielded[index].Store(yielded[index].Load())
	}

	return ctx.Err()
}

// UnrecordedDirectory returns a single directory with unknown allocation
// for a listing rooted at a folder whose key is relative to the storage.
func UnrecordedDirectory(key []byte) Batch {
	return directoryBatch{key: key}
}

// directoryBatch represents a listing root, which has no row in its inventory.
type directoryBatch struct {
	key       []byte
	mountRoot bool
	allocated *int64
}

func (batch directoryBatch) Len() int { return 1 }

func (batch directoryBatch) Key(int) []byte { return batch.key }

func (batch directoryBatch) Size(int) int64 { return 0 }

func (batch directoryBatch) LastModified(int) (int64, bool) { return 0, false }

func (batch directoryBatch) StorageClass(int) ([]byte, bool) { return nil, false }

func (batch directoryBatch) Kind(int) ([]byte, bool) { return entryKinds[listing.KindDir], true }

func (batch directoryBatch) Identity(int) Identity {
	return Identity{Counted: true, allocation: RootAllocation(batch.allocated), mountRoot: batch.mountRoot}
}

// RootAllocation measures a listing root's own blocks from the manifest.
// A recorded zero is known, and a missing value leaves one unmeasured entry.
func RootAllocation(allocated *int64) Allocation {
	if allocated == nil {
		return Allocation{Missing: 1}
	}

	return Allocation{Bytes: *allocated, Known: 1}
}

// mountScope is the scope of the listing at place that a combined scope
// reads: the rest of scope when place holds it, the whole listing when
// scope holds place, and nothing otherwise.
func mountScope(place, scope string) (string, bool) {
	switch {
	case strings.HasPrefix(scope, place):
		return scope[len(place):], true
	case strings.HasPrefix(place, scope):
		return "", true
	}

	return "", false
}

// below lists the places of the mounts strictly below place, relative to
// it: the keys of the listing at place that those mounts replace.
func (objects *MountedObjects) below(place string) []string {
	var shadows []string
	for _, other := range objects.mounts {
		if len(other.Path) > len(place) && strings.HasPrefix(other.Path, place) {
			shadows = append(shadows, other.Path[len(place):])
		}
	}

	return shadows
}

// hidden reports whether key is at one of the shadows, as a directory or a
// file of that name, or below it.
func hidden(shadows []string, key string) bool {
	for _, shadow := range shadows {
		if strings.HasPrefix(key, shadow) || key == strings.TrimSuffix(shadow, "/") {
			return true
		}
	}

	return false
}

// mountedBatch is a listing's batch at its place in a combined run: the
// entries no deeper mount replaces, each key prefixed with the place, and a
// hard-linked file's identity qualified with the listing. Its keys are
// valid only until the callback returns, as the batch's are.
type mountedBatch struct {
	Batch
	listing int
	kept    []int
	keys    []byte
	ends    []int
}

func newMountedBatch(batch Batch, place string, shadows []string, listing int) mountedBatch {
	mounted := mountedBatch{Batch: batch, listing: listing}
	for index := range batch.Len() {
		key := batch.Key(index)
		if hidden(shadows, string(key)) {
			continue
		}
		mounted.kept = append(mounted.kept, index)
		mounted.keys = append(append(mounted.keys, place...), key...)
		mounted.ends = append(mounted.ends, len(mounted.keys))
	}

	return mounted
}

// holdsBeyond reports whether the batch holds an entry other than scope's
// own.
func (batch mountedBatch) holdsBeyond(scope []byte) bool {
	for index := range batch.Len() {
		if !bytes.Equal(batch.Key(index), scope) {
			return true
		}
	}

	return false
}

func (batch mountedBatch) Len() int { return len(batch.kept) }

func (batch mountedBatch) Key(i int) []byte {
	start := 0
	if i > 0 {
		start = batch.ends[i-1]
	}
	return batch.keys[start:batch.ends[i]]
}

func (batch mountedBatch) Size(i int) int64 { return batch.Batch.Size(batch.kept[i]) }

func (batch mountedBatch) LastModified(i int) (int64, bool) {
	return batch.Batch.LastModified(batch.kept[i])
}

func (batch mountedBatch) StorageClass(i int) ([]byte, bool) {
	return batch.Batch.StorageClass(batch.kept[i])
}

func (batch mountedBatch) Kind(i int) ([]byte, bool) { return batch.Batch.Kind(batch.kept[i]) }

func (batch mountedBatch) Identity(i int) Identity {
	identity := batch.Batch.Identity(batch.kept[i])
	if identity.Linked {
		identity.ID.listing = batch.listing
	}
	return identity
}

func (batch mountedBatch) folderIssue(i int) FolderIssue {
	if issues, ok := batch.Batch.(interface{ folderIssue(int) FolderIssue }); ok {
		return issues.folderIssue(batch.kept[i])
	}

	return FolderReadable
}
