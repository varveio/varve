// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"sync"

	"github.com/varveio/swath/reader/listing"
)

// boundsChecked is how many new stopping places Settle asks the listing
// about; past it, it stops at each without asking, which changes no figure
// where nothing lies below one.
const boundsChecked = 1000

// BoundsLister is what Bounds asks a listing: what is at a directory above
// the counted scope, and whether anything lies below a place it stops at.
type BoundsLister interface {
	Lookup(ctx context.Context, key []byte) (listing.LookupResult, error)
	Page(ctx context.Context, request listing.PageRequest) (listing.Page, error)
}

// Bounds keeps boundary rows and zeros verified foreign allocations.
// A parallel walk can see descendants before the directory that excludes
// them. Settle checks for those descendants and requests a rescan if needed.
// Keep can be called from several goroutines at once, as a walk hands
// batches over; Enter and Settle run while no Keep does.
type Bounds struct {
	pager BoundsLister
	root  *uint64
	cut   map[string]struct{}

	// mu guards checked and found, which Keep adds to.
	mu      sync.Mutex
	checked map[string]struct{}
	found   [][]byte
}

// NewBounds stops counts of the listing pager reads at the directories on
// another device than root, or every directory when root is nil, as a
// refresh does when it cannot tell the root's device.
func NewBounds(pager BoundsLister, root *uint64) *Bounds {
	return &Bounds{pager: pager, root: root, cut: map[string]struct{}{}, checked: map[string]struct{}{}}
}

// Enter checks the directories from the root down to scope, a directory's
// key or "" for the root, one lookup each, before scope is counted, and
// stops at each a refresh's walk stops at. It reports whether the scope is
// reached: not when it lies below one, where a refresh reaches nothing;
// the boundary directory itself is reached.
func (bounds *Bounds) Enter(ctx context.Context, scope []byte) (bool, error) {
	for index, character := range scope {
		if character != '/' {
			continue
		}

		key := scope[:index+1]
		found, err := bounds.pager.Lookup(ctx, key)
		if err != nil {
			return false, err
		}
		if found.State != listing.LookupPresent || found.Entry.Kind != listing.KindDir || sameDevice(found.Entry.Device, bounds.root) {
			continue
		}

		bounds.cut[string(key)] = struct{}{}
		bounds.checked[string(key)] = struct{}{}
		if index+1 < len(scope) {
			return false, nil
		}
	}
	return true, nil
}

// Keep returns the entries a refresh's walk would reach, appended to kept:
// those not below a place the count stops at. It notes each directory it
// has yet to ask about, locking only for those.
func (bounds *Bounds) Keep(entries, kept []listing.Entry) []listing.Entry {
	for _, entry := range entries {
		if bounds.below(entry.Key) {
			continue
		}
		if bounds.NestedMount(entry) {
			entry.AllocatedBytes = new(int64)
		}
		kept = append(kept, entry)
		if entry.Kind == listing.KindDir && !sameDevice(entry.Device, bounds.root) {
			bounds.note(entry.Key)
		}
	}
	return kept
}

// note adds a directory to ask about, unless it has been asked about.
func (bounds *Bounds) note(key []byte) {
	bounds.mu.Lock()
	defer bounds.mu.Unlock()
	if _, known := bounds.checked[string(key)]; !known {
		bounds.checked[string(key)] = struct{}{}
		bounds.found = append(bounds.found, bytes.Clone(key))
	}
}

// NestedMount reports a directory verified to be on a different device.
func (bounds *Bounds) NestedMount(entry listing.Entry) bool {
	return bounds != nil && entry.Kind == listing.KindDir && entry.Device != nil && bounds.root != nil && *entry.Device != *bounds.root
}

// Uncertain reports a directory whose boundary cannot be classified.
func (bounds *Bounds) Uncertain(entry listing.Entry) bool {
	return bounds != nil && entry.Kind == listing.KindDir && (bounds.root == nil || entry.Device == nil)
}

// Settle asks the listing about the stopping places noted since it last
// ran, and reports whether one has entries below it, which the count has
// then wrongly taken and must take again.
func (bounds *Bounds) Settle(ctx context.Context) (bool, error) {
	found := bounds.found
	bounds.found = nil
	if len(found) > boundsChecked {
		for _, key := range found {
			bounds.cut[string(key)] = struct{}{}
		}
		return true, nil
	}

	again := false
	for _, key := range found {
		page, err := bounds.pager.Page(ctx, listing.PageRequest{Prefix: key, Limit: 1})
		if err != nil {
			return false, err
		}
		if len(page.Entries) > 0 {
			bounds.cut[string(key)] = struct{}{}
			again = true
		}
	}
	return again, nil
}

// Reaches reports whether a refresh's walk reaches key: it lies below no
// place the count stops at.
func (bounds *Bounds) Reaches(key []byte) bool {
	return !bounds.below(key)
}

// below reports whether key lies strictly below a place the count stops at.
func (bounds *Bounds) below(key []byte) bool {
	if len(bounds.cut) == 0 {
		return false
	}
	for index, character := range key[:max(len(key)-1, 0)] {
		if character != '/' {
			continue
		}
		if _, stop := bounds.cut[string(key[:index+1])]; stop {
			return true
		}
	}
	return false
}

// sameDevice reports whether device is known to be root's.
func sameDevice(device, root *uint64) bool {
	return device != nil && root != nil && *device == *root
}
