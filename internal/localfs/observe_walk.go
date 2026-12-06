// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/observation"
)

// sum adds up every directory plan: one walk of the addressed directory
// when it may be entered, until maxEntries entries, when it is above zero,
// stop it. A walk hands on the addressed directory's own entry, except the
// root's, whose blocks come from what this refresh knows of the root.
// An addressed directory the walk cannot open can count its own blocks
// from its lookup.
func (refresh *refreshPlans) sum(ctx context.Context, lister treeLister, maxEntries int64) error {
	if err := refresh.startTally(); err != nil {
		return err
	}

	addressed := refresh.plans[0]
	if addressed.path == "" {
		if err := refresh.addOwn(addressed); err != nil {
			return err
		}
	}
	if !refresh.walkable() {
		return refresh.addOwn(addressed)
	}

	entered, err := refresh.walk(ctx, lister, maxEntries)
	if err != nil || entered || addressed.path == "" {
		return err
	}
	return refresh.addOwn(addressed)
}

// walk lists the addressed directory once and sums its entries for the
// directory plans that contain them. It reports whether the walk entered
// the addressed directory: one it could not open truncates the addressed
// path and the paths below it.
//
// A directory on another device than the root's is handed on twice: as an
// entry, which stops the walk there (a nested mount, counted in
// exclusions.nested_mount), and as a place the walk did not enter, which
// may come first. Such a place counts as a place the walk could not read
// only when the walk never handed on its entry.
func (refresh *refreshPlans) walk(ctx context.Context, lister treeLister, maxEntries int64) (bool, error) {
	request := listing.WalkRequest{Prefix: []byte(refresh.plans[0].key)}
	var otherDevice []listing.Unread
	_, err := lister.Walk(ctx, request, func(batch listing.WalkBatch) error {
		if err := refresh.add(batch.Entries, maxEntries); err != nil {
			return err
		}
		for _, unread := range batch.Unread {
			if errors.Is(unread.Reason, listing.ErrOtherDevice) {
				otherDevice = append(otherDevice, unread)
				continue
			}
			refresh.unread(string(unread.Key), unread.Reason)
		}

		return nil
	})
	for _, unread := range otherDevice {
		if !refresh.boundaries[string(unread.Key)] {
			refresh.unread(string(unread.Key), unread.Reason)
		}
	}
	if errors.Is(err, errBudgetReached) && ctx.Err() == nil {
		refresh.settleEmpty(ctx, lister)
	}
	if err == nil {
		refresh.reachedEnd = true
		return true, nil
	}
	if ctx.Err() != nil || errors.Is(err, errBudgetReached) || !listingClass(err) {
		return true, err
	}

	// The addressed directory could not be opened for the walk: it changed,
	// or may not be read, since its lookup. A walk hands on nothing before
	// the addressed directory opens.
	refresh.unread(refresh.plans[0].key, err)
	return refresh.entries > 0, nil
}

// settleEmpty asks, after the entry limit stopped the walk and within the
// time limit, whether each folder it met and had not entered holds
// anything: the walk hands on no sign that it entered and finished an
// empty folder. One that holds nothing, and is the folder the walk met, is
// empty. One whose entry carried no whole identity, that cannot be read,
// that is another folder now, or that the time limit leaves unasked, stays
// met.
func (refresh *refreshPlans) settleEmpty(ctx context.Context, lister treeLister) {
	for key, state := range refresh.folders {
		if ctx.Err() != nil {
			return
		}
		met, known := refresh.metAs[key]
		if state == folderMet && known && holdsNothing(ctx, lister, key, met) {
			refresh.folders[key] = folderEmpty
		}
	}
}

// holdsNothing reports whether the folder at key was opened and read, is
// the folder met (its own entry of the same device, inode and space on
// disk), and has no entry below it, reading no further than its first.
func holdsNothing(ctx context.Context, lister treeLister, key string, met folderIdentity) bool {
	matched := false
	request := listing.WalkRequest{Prefix: []byte(key), Workers: 1}
	_, err := lister.Walk(ctx, request, func(batch listing.WalkBatch) error {
		if len(batch.Unread) > 0 {
			return errFolderHolds
		}
		for _, entry := range batch.Entries {
			if string(entry.Key) != key {
				return errFolderHolds
			}
			if found, ok := identityOf(entry); !ok || found != met {
				return errFolderHolds
			}
			matched = true
		}

		return nil
	})
	return err == nil && matched
}

// startTally prepares the sums of every directory plan, one on another
// device included: the walk lists such a directory without entering it.
func (refresh *refreshPlans) startTally() error {
	var prefixes []string
	for _, plan := range refresh.plans {
		if plan.meaningful && plan.kind == observation.KindDirectory {
			prefixes = append(prefixes, plan.key)
		}
	}
	tally, err := du.New(du.Options{Prefixes: prefixes, MaxInodes: refresh.maxLinkedFiles})
	if err != nil {
		return fmt.Errorf("localfs: %w", err)
	}
	refresh.tally = tally
	return nil
}

// addOwn adds a directory plan's own blocks, when they are known, as its
// own entry.
func (refresh *refreshPlans) addOwn(plan refreshPlan) error {
	if !plan.meaningful || plan.kind != observation.KindDirectory || plan.allocated == nil {
		return nil
	}

	own := listing.Entry{Key: []byte(plan.key), Kind: listing.KindDir, AllocatedBytes: plan.allocated}
	if err := refresh.tally.Add([]listing.Entry{own}); err != nil {
		return fmt.Errorf("localfs: %w", err)
	}
	return nil
}

// add sums walked entries below the addressed path until maxEntries,
// when it is above zero, have been taken, and stops the walk at the one
// after them, which it meets and does not sum. The addressed directory's
// own entry is summed and not counted. A tally that would remember more
// hard-linked files than its limit stops the walk the same way. Only a
// file's length is summed: an entry of any other kind is fed without one,
// as the inventory reader feeds it, so a subtree's size is the sum of its
// files' lengths alone.
func (refresh *refreshPlans) add(entries []listing.Entry, maxEntries int64) error {
	refresh.counted = refresh.counted[:0]
	var beyond *listing.Entry
	charged := refresh.charged
	for index, entry := range entries {
		key := string(entry.Key)
		if refresh.boundaries.HasAncestor(key) {
			continue
		}
		own := key == refresh.plans[0].key
		if !own && maxEntries > 0 && charged == maxEntries {
			beyond = &entries[index]
			break
		}
		if !own {
			charged++
		}
		if entry.Kind != listing.KindFile {
			entry.Size = nil
		}
		stopped := entry.Kind == listing.KindDir && !sameDevice(entry.Device, refresh.rootDevice)
		if stopped {
			entry.AllocatedBytes = new(int64)
		}
		if stopped || entry.Kind == listing.KindUnknown {
			refresh.boundaries.Add(key)
		}
		refresh.counted = append(refresh.counted, entry)
	}

	err := refresh.tally.Add(refresh.counted)
	switch {
	case errors.Is(err, du.ErrInodeLimit):
		return errBudgetReached
	case err != nil:
		return fmt.Errorf("localfs: %w", err)
	}
	refresh.entries += int64(len(refresh.counted))
	refresh.charged = charged
	for _, entry := range refresh.counted {
		refresh.reach(entry)
		if entry.Kind == listing.KindDir && !sameDevice(entry.Device, refresh.rootDevice) {
			refresh.unread(string(entry.Key), deviceStop(entry.Device, refresh.rootDevice))
		} else if entry.Kind == listing.KindUnknown {
			refresh.unread(string(entry.Key), errInventoryUnresolved)
		}
	}

	if beyond != nil {
		refresh.meet(*beyond)
		return errBudgetReached
	}
	return nil
}

// reach records a summed entry: the plan at its path, when there is one,
// was walked, and the folder holding it was met and entered.
func (refresh *refreshPlans) reach(entry listing.Entry) {
	if index, ok := refresh.indexes[strings.TrimSuffix(string(entry.Key), "/")]; ok {
		refresh.plans[index].walked = true
	}
	refresh.meet(entry)
}

// meet records, under a limit, an entry the walk handed on: a folder it
// has met, and the folder holding it, which it has entered.
func (refresh *refreshPlans) meet(entry listing.Entry) {
	if refresh.folders == nil {
		return
	}

	key := string(entry.Key)
	if _, known := refresh.folders[key]; entry.Kind == listing.KindDir && !known {
		refresh.folders[key] = folderMet
		refresh.recordMet(key, entry)
	}
	refresh.folders[parentKey(key)] = folderEntered
}

// recordMet keeps the identity of a folder the walk met, when its entry
// carries one whole.
func (refresh *refreshPlans) recordMet(key string, entry listing.Entry) {
	identity, ok := identityOf(entry)
	if !ok {
		return
	}
	if refresh.metAs == nil {
		refresh.metAs = make(map[string]folderIdentity)
	}
	refresh.metAs[key] = identity
}

// parentKey is the key of the folder that holds key; the root's is empty.
func parentKey(key string) string {
	trimmed := strings.TrimSuffix(key, "/")
	return trimmed[:strings.LastIndexByte(trimmed, '/')+1]
}

// unread records why a place was skipped for plans covering it. A device
// boundary does not truncate coverage and blocks any targets below it.
func (refresh *refreshPlans) unread(key string, reason error) {
	stopped := reason == errInventoryOtherDevice || reason == errInventoryUnresolved
	if refresh.folders != nil {
		refresh.folders[key] = folderEntered
		if reason == errInventoryOtherDevice {
			refresh.folders[key] = folderEmpty
		}
	}

	below := key
	if below != "" && !strings.HasSuffix(below, "/") {
		below += "/"
	}
	for index := range refresh.plans {
		plan := &refresh.plans[index]
		if stopped && plan.key != below && strings.HasPrefix(plan.key, below) {
			plan.meaningful, plan.blocked = false, true
			continue
		}
		if !plan.meaningful || plan.kind != observation.KindDirectory || stopped && plan.key == below && plan.otherDevice {
			continue
		}
		if strings.HasPrefix(key, plan.key) || strings.HasPrefix(plan.key, below) {
			plan.coverage.exclude(reason, false)
		}
	}
}

// budgetReached settles a walk its limit stopped. A plan below the
// addressed path that the walk had not handed on is not answered: its
// lookup is no part of what the walk read. A directory plan below it that
// is an empty folder, and that nothing else truncated, was read whole.
// Every other directory plan answered is truncated, its totals those the
// walk gathered, and counts as over budget the folders at or under it the
// walk met and had not entered, the addressed directory among them when
// the walk handed on nothing in it.
func (refresh *refreshPlans) budgetReached() {
	addressed := refresh.plans[0].key
	if _, met := refresh.folders[addressed]; refresh.folders != nil && refresh.walkable() && !met {
		refresh.folders[addressed] = folderMet
	}

	for index := range refresh.plans {
		plan := &refresh.plans[index]
		if index > 0 && !plan.walked {
			*plan = refreshPlan{path: plan.path, key: plan.key}
			continue
		}
		if index > 0 && !plan.coverage.truncated && refresh.folders[plan.key] == folderEmpty {
			continue
		}
		if plan.meaningful && plan.kind == observation.KindDirectory {
			plan.coverage.truncated = true
			plan.coverage.exclusions.Budget += refresh.notEntered(plan.key)
		}
	}
}

// notEntered counts the folders at or under key that the walk met and had
// not entered or gone past as unread, and that are not empty.
func (refresh *refreshPlans) notEntered(key string) int64 {
	var count int64
	for folder, state := range refresh.folders {
		if state == folderMet && strings.HasPrefix(folder, key) {
			count++
		}
	}
	return count
}
