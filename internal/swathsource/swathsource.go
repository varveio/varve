// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathsource asks swath's listing questions (Page, Lookup and
// Walk) of one Filesystem or Bucket, from its attached inventory or from
// the resource as it is now, through one interface that both swath backends
// satisfy. Only an inventory also summarizes.
package swathsource

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/reader/view"
	"github.com/varveio/swath/source"
	_ "github.com/varveio/swath/source/all"
	"github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/storage"
)

// Lister is the one listing contract varve asks of a storage resource, live
// or from an inventory. Its answers, evidence and error classes are those of
// swath's listing package; Close releases what the lister holds.
type Lister interface {
	Page(ctx context.Context, request listing.PageRequest) (listing.Page, error)
	Lookup(ctx context.Context, key []byte) (listing.LookupResult, error)
	Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error)
	Close() error
}

// Inventory is the Lister of an attached inventory, which also sums what
// lies at or under each of several targets.
type Inventory interface {
	Lister
	Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error)
}

var (
	_ Lister    = (*source.Source)(nil)
	_ Inventory = (*view.Inventory)(nil)
	_ Inventory = mountsKept{}
)

// OpenInventory returns the lister of dataset, a resource's attached
// inventory, opened and admitted by the caller, who closes it after the
// lister's last call. It reads nothing live. A nested mount a partial
// refresh recorded among its places, while held (HeldMounts), is no place
// it could not read (mountsKept), and a converted report answers as a listing
// does (reportInventory).
func OpenInventory(dataset *reader.Dataset) (Inventory, error) {
	inventory, err := view.Open(dataset)
	if err != nil {
		return nil, err
	}
	metadata := dataset.Metadata()
	return openReport(mountsKept{gapInventory: inventory, mounts: HeldMounts(metadata), reread: rereadPlaces(metadata)}, metadata), nil
}

// OpenBoundedInventory is OpenInventory with its walks and summaries
// bounded to workers workers (BoundWorkers).
func OpenBoundedInventory(dataset *reader.Dataset, workers int) (Inventory, error) {
	inventory, err := OpenInventory(dataset)
	if err != nil {
		return nil, err
	}
	return BoundWorkers(inventory, workers), nil
}

// BoundWorkers is inventory whose every Walk and Summarize uses at most
// workers workers, whatever it asks; with zero workers it is inventory. Each
// worker decodes its own pages, so the bound is one on memory. Gaps is
// inventory's.
func BoundWorkers(inventory Inventory, workers int) Inventory {
	if workers <= 0 {
		return inventory
	}
	bounded := boundedWorkers{Inventory: inventory, workers: workers}
	if gaps, ok := inventory.(gapInventory); ok {
		return boundedGaps{boundedWorkers: bounded, gaps: gaps}
	}
	return bounded
}

// boundedGaps is the boundedWorkers of an inventory that says where its gaps lie.
type boundedGaps struct {
	boundedWorkers
	gaps gapInventory
}

func (inventory boundedGaps) Gaps(key []byte, subtree bool) (view.Gaps, error) {
	return inventory.gaps.Gaps(key, subtree)
}

// boundedWorkers is an Inventory with BoundWorkers's bound.
type boundedWorkers struct {
	Inventory
	workers int
}

func (inventory boundedWorkers) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	request.Workers = inventory.bound(request.Workers)
	return inventory.Inventory.Walk(ctx, request, emit)
}

func (inventory boundedWorkers) Summarize(ctx context.Context, targets []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	options.Workers = inventory.bound(options.Workers)
	return inventory.Inventory.Summarize(ctx, targets, options)
}

// bound is asked, a number of workers whose zero is one for each
// processor, or the inventory's workers where fewer.
func (inventory boundedWorkers) bound(asked int) int {
	if asked == 0 || asked > inventory.workers {
		return inventory.workers
	}
	return asked
}

// Request names the resource Open lists live.
type Request struct {
	// Bucket is a Bucket's provider binding, for a live Bucket lister.
	Bucket *storage.BucketRecord

	// Anonymous reads Bucket without any credential, whatever the
	// server's environment or the Bucket's profile holds.
	Anonymous bool

	// Root is a Filesystem's root directory, for a live Filesystem lister.
	// The caller opens it without following links, owns it, and keeps
	// it open until the lister's Close returns.
	Root *os.File
}

// Open returns a live lister of exactly one of request's Bucket or Root. A
// live S3 Bucket lister reads through the Bucket's AWS profile, else its
// cloud account's; without one, and for GCS and Azure, it takes its
// credentials from the server's environment only, as swath finds them, and
// Varve holds none; an Anonymous one uses none. Open lists nothing; the
// caller closes the lister.
func Open(ctx context.Context, request Request) (Lister, error) {
	switch {
	case request.Bucket != nil && request.Root == nil:
		return lister(openBucket(ctx, *request.Bucket, request.Anonymous))
	case request.Root != nil && request.Bucket == nil:
		return lister(local.Open(request.Root))
	default:
		return nil, errors.New("swathsource: a live lister needs exactly one of a Bucket or a Filesystem root")
	}
}

// lister returns an opened source as a Lister, and a nil Lister, never a
// nil pointer inside one, when opening it failed.
func lister(opened *source.Source, err error) (Lister, error) {
	if err != nil {
		return nil, err
	}
	return opened, nil
}

// openBucket opens bucket's live source from its stored provider binding,
// through its address, without credentials when anonymous. A host that
// does not resolve fails it before swath is asked (CheckHost).
func openBucket(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (*source.Source, error) {
	location, options, err := bucket.Source(anonymous, os.Getenv(storage.GCSEmulatorVariable))
	if err != nil {
		return nil, err
	}
	if err := CheckHost(ctx, bucket); err != nil {
		return nil, err
	}

	return source.Open(ctx, location, options)
}

// WalkRefused reports whether bucket is an S3 Bucket at a Cloudflare R2
// endpoint: one whose host is under r2.cloudflarestorage.com, as swath reads
// an endpoint's host, or whose compat option says r2. R2 does not list keys in byte order, so swath walks
// no key range of it and walks it folder by folder, sorting each folder.
// Varve writes no live walk of such a Bucket into an inventory.
func WalkRefused(bucket storage.BucketRecord) bool {
	if bucket.Provider != storage.BucketProviderS3 || bucket.Endpoint() == "" {
		return false
	}
	if bucket.Options["compat"] == "r2" {
		return true
	}

	host := bucket.Endpoint()
	if endpoint := parsedEndpoint(host); endpoint != nil && endpoint.Host != "" {
		host = endpoint.Hostname()
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return strings.HasSuffix(host, ".r2.cloudflarestorage.com")
}
