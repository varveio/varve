// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// InventoryHandleRecord is a Filesystem's or Bucket's pointer to an attached
// browse-eligible Swath inventory. Location is a local directory or remote
// directory URI. Snapshot seals remote object identities and is empty for
// local handles. RefreshFrom is the resource's refresh preference stored with
// the handle.
type InventoryHandleRecord struct {
	// VolumeID is the observed volume identity, or nil when unavailable.
	VolumeID *VolumeID

	// UnreadEntriesOnly counts unread entries when they alone truncated coverage.
	UnreadEntriesOnly *int64

	InventoryID    *extid.Payload
	ScopePrefix    string // Empty for a whole-storage listing.
	Location       string
	PublishedAt    time.Time
	ManifestSHA256 string
	AttachedAt     time.Time
	Snapshot       []byte
	RefreshFrom    RefreshFrom

	// Space is the space of the filesystem holding a Filesystem listing's
	// root, as the listing measured it, or nil when it recorded none.
	Space *usage.FilesystemSpace

	// Managed reports that the handle names a managed inventory, whose
	// files are Varve's own: only such an inventory has versions, each a
	// manifest named by its SHA-256 that a refresh has swath write into its
	// folder. It is read with the handle and never written through it.
	Managed bool

	// ListingFinishedAt is when the listing of the inventory in use ended
	// (its listing_finished_at), as its record holds it; nil when the
	// handle names no recorded inventory or the record holds no such time.
	// It is read with the handle and never written through it.
	ListingFinishedAt *time.Time
}

// RefreshFrom is where a refresh of a resource with an attached inventory
// reads its evidence.
type RefreshFrom string

const (
	// RefreshFromInventory reads the attached Swath inventory run.
	RefreshFromInventory RefreshFrom = "inventory"
	// RefreshFromLive lists the provider, or walks the tree.
	RefreshFromLive RefreshFrom = "live"
)

// InventoryHandleOwner is what decides the refresh preference a publication
// of a resource's handle stores: its kind, the machine of a Filesystem
// whose tree is elsewhere, and whether it already has a handle.
type InventoryHandleOwner struct {
	Filesystem bool
	Machine    *string
	Attached   bool
}

// PublishedRefreshFrom is the refresh preference a publication of owner's
// handle stores, given the one requested; nil keeps the handle's own. A
// Bucket takes the requested one, and its first handle the inventory. A
// Filesystem on this machine takes the requested one too, but its first
// handle defaults to live: its tree is at hand, and a walk reads it as it
// is now. A Filesystem on another machine always stores the inventory, the
// only source this record can read it from.
func PublishedRefreshFrom(owner InventoryHandleOwner, requested *RefreshFrom) *RefreshFrom {
	preference := RefreshFromLive
	switch {
	case !owner.Filesystem:
		return requested
	case owner.Machine != nil:
		preference = RefreshFromInventory
	case requested != nil || owner.Attached:
		return requested
	}

	return &preference
}

// ErrInventoryNotAttached reports that a resource has no inventory handle.
var ErrInventoryNotAttached = errors.New("storage resource has no attached inventory")

func inventoryScopePrefix(record InventoryRecord) string {
	if record.ScopePrefix == nil {
		return ""
	}
	return *record.ScopePrefix
}
