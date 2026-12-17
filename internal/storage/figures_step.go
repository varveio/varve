// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

// InventoryKind is what a Bucket's inventory in use is, as far as the
// operation that gives a registered path figures depends on it
// (FiguresStepFor).
type InventoryKind string

// The kinds of inventory in use.
const (
	// InventoryKindNone is a Bucket with no inventory in use: its paths
	// are grouped by their observations (PathGroup, subtree).
	InventoryKindNone InventoryKind = "none"
	// InventoryKindManaged is a listing of the whole Bucket that Varve
	// made, which a refresh of a folder writes into.
	InventoryKindManaged InventoryKind = "managed"
	// InventoryKindImportedWhole is an imported listing of the whole
	// Bucket, which a count reads and a refresh never writes into.
	InventoryKindImportedWhole InventoryKind = "imported_whole"
	// InventoryKindImportedPrefix is an imported listing of one key
	// prefix, which no count reads (buildFigures, outside_prefix).
	InventoryKindImportedPrefix InventoryKind = "imported_prefix"
)

// FiguresStep is the one operation that gives a registered path of a
// Bucket the figures a grouped answer has no figure of (FiguresStepFor).
type FiguresStep string

// The operations FiguresStepFor chooses.
const (
	// FiguresStepNone is no one operation: none ends with the figures.
	FiguresStepNone FiguresStep = ""
	// FiguresStepRefresh is refreshPath of the path, read live.
	FiguresStepRefresh FiguresStep = "refresh"
	// FiguresStepCount is buildFigures of its Bucket.
	FiguresStepCount FiguresStep = "count"
)

// FiguresStepFor is the one operation after which a registered path of a
// Bucket that has no figure has them, or FiguresStepNone where no one
// operation does, or where only a read of the listing could tell which.
// uncounted is a Bucket whose stored figures are not counted for the
// inventory in use and the paths registered now (uncounted_count of a
// Bucket with no figure counted, figures_not_counted). unlisted is a path
// the inventory in use may list nothing at: one registered after its
// listing ended and never refreshed (unobserved_count), or, with no
// inventory, never refreshed; with uncounted, also one refreshed after
// the listing ended, whose newer observation a count keeps, measured
// after the listing (truncated_count). Neither is a path with no
// stored figures of its own in a Bucket whose figures are counted, as a
// relinked folder: whether a count or a refresh gives it figures depends
// on what the listing holds there.
//
//   - A read-only server writes nothing: none.
//   - An uncounted Bucket: a count, of a listing of the whole Bucket,
//     where no path may be unlisted. No count reads a listing of one
//     prefix, and a count leaves an unlisted path with no figure: none.
//   - An unlisted path of a counted Bucket, or of one with no inventory:
//     a refresh, read live, where the Bucket is read live and the refresh
//     writes what it reads where the answer takes it: into a managed
//     inventory, whose stored figures it keeps, or, with no inventory,
//     into the path's observation. A refresh writes nothing into an
//     imported inventory, and a new inventory puts its figures out of
//     count until a count: none. The root is never one: its refresh lists
//     the Bucket anew, a new inventory.
//   - Any other path: none.
func FiguresStepFor(kind InventoryKind, liveListing, readOnly, uncounted, unlisted bool) FiguresStep {
	switch {
	case readOnly:
		return FiguresStepNone
	case uncounted && !unlisted && (kind == InventoryKindManaged || kind == InventoryKindImportedWhole):
		return FiguresStepCount
	case !uncounted && unlisted && liveListing && (kind == InventoryKindManaged || kind == InventoryKindNone):
		return FiguresStepRefresh
	}
	return FiguresStepNone
}
