// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/usage"
)

// InventoryHandleRecord is a Filesystem's or Bucket's pointer to an attached
// browse-eligible Swath inventory. Location is a local directory or remote
// directory URI. Snapshot seals remote object identities and is empty for
// local handles.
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

	// Space is the space of the filesystem holding a Filesystem listing's
	// root, as the listing measured it, or nil when it recorded none.
	Space *usage.FilesystemSpace

	// Managed reports that the handle names a managed inventory, whose
	// files are Varve's own: only such an inventory has versions, each a
	// manifest named by its SHA-256 that a refresh has swath write into its
	// folder. It is read with the handle and never written through it.
	Managed bool

	// Received reports that the handle names a received inventory, which is read
	// within tighter limits. It is read with the handle and never written through
	// it.
	Received bool

	// ListingFinishedAt is when the listing of the inventory in use ended
	// (its listing_finished_at), as its record holds it; nil when the
	// handle names no recorded inventory or the record holds no such time.
	// It is read with the handle and never written through it.
	ListingFinishedAt *time.Time

	// FromReport reports that the inventory in use is a store's own report. It is
	// read with the handle and never written through it.
	FromReport bool

	// HierarchicalNamespace is InventoryResult.HierarchicalNamespace of the
	// inventory in use. It is read with the handle and never written through
	// it.
	HierarchicalNamespace *bool

	// Coverage is the coverage of the inventory in use at the version
	// ManifestSHA256 names, as its record holds it: a record reads both in
	// one snapshot, since publishing another version replaces both. It is
	// empty when the handle names no recorded inventory or the record
	// holds no result. It is read with the handle and never written
	// through it.
	Coverage InventoryCoverage
}

// FinishedAt is when the listing of the inventory in use ended, in UTC,
// and zero when the handle holds no such time. It is never the inventory's
// publication time, which comes later.
func (handle InventoryHandleRecord) FinishedAt() time.Time {
	if handle.ListingFinishedAt == nil {
		return time.Time{}
	}

	return handle.ListingFinishedAt.UTC()
}

// RefreshFrom is the refresh preference the record stores with a
// resource's inventory handle: where a refresh of the resource was to read
// its evidence. The record writes it with each handle (PublishedRefreshFrom)
// and nothing reads it.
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
// handle stores; nil keeps the handle's own, or for a first handle the
// column's default, the inventory. A Bucket keeps it. A Filesystem on this
// machine keeps it too, but its first handle stores live: its tree is at
// hand, and a walk reads it as it is now. A Filesystem on another machine
// always stores the inventory, the only source this record can read it
// from.
func PublishedRefreshFrom(owner InventoryHandleOwner) *RefreshFrom {
	var preference RefreshFrom
	switch {
	case !owner.Filesystem:
		return nil
	case owner.Machine != nil:
		preference = RefreshFromInventory
	case owner.Attached:
		return nil
	default:
		preference = RefreshFromLive
	}

	return &preference
}

// ReadOnlyRemoteInventory is the reason, in the details of READ_ONLY, for
// a read-only server's refusal to read an inventory kept in an object
// store, given with its storage_id and inventory_id.
const ReadOnlyRemoteInventory = "remote_inventory"

func inventoryScopePrefix(record InventoryRecord) string {
	if record.ScopePrefix == nil {
		return ""
	}
	return *record.ScopePrefix
}
