// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/du"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/swathsource"
)

// replacedKeys are the keys one folder refresh replaced in the inventory,
// as swath names them (refresh.Result.Replaced): every key that begins
// with the walked directory's, and keys replaced alone.
type replacedKeys struct {
	// scope is the walked directory's key, "a/b/".
	scope string

	// exact are the keys replaced alone, "a", "a/" and "a/b": a row at one
	// of them is replaced, and none under it.
	exact []string
}

// replacedIn reads the keys a version of a Filesystem's folder replaced
// from the key ranges swath names: a range of one key is an exact key,
// and a range of every key that begins with a directory's key is the
// walked directory's. Any other range, or a second directory's, is an
// error: the figures would not know which rows it holds.
func replacedIn(ranges []reader.RefreshedRange) (replacedKeys, error) {
	keys := replacedKeys{}
	walked := false
	for _, replaced := range ranges {
		start := string(replaced.StartKey)
		switch {
		case bytes.Equal(replaced.EndKey, append([]byte(start), 0)):
			keys.exact = append(keys.exact, start)
		case !walked && isDirectoryRange(replaced):
			keys.scope, walked = start, true
		default:
			return replacedKeys{}, fmt.Errorf("local: a replaced key range from %q to %q is no folder's", replaced.StartKey, replaced.EndKey)
		}
	}

	if !walked {
		return replacedKeys{}, errors.New("local: no replaced key range is the walked folder's")
	}
	return keys, nil
}

// isDirectoryRange reports whether replaced is every key that begins with
// a directory's key, "a/b/": it ends at that key with its last "/" made
// the next byte, "a/b0".
func isDirectoryRange(replaced reader.RefreshedRange) bool {
	start := replaced.StartKey
	if !bytes.HasSuffix(start, []byte("/")) {
		return false
	}
	end := append(bytes.Clone(start[:len(start)-1]), '/'+1)
	return bytes.Equal(replaced.EndKey, end)
}

// replacedRows is what one version of an inventory holds at the keys a
// refresh of a folder or prefix replaces: in the version being replaced,
// the rows the refresh hides; in the new one, the rows of its patch. It is
// their sums for each directory or prefix they are at or under, and what
// settling a saved figure by them needs to know of the rows themselves.
type replacedRows struct {
	// sums are the rows' du totals for each directory asked about, by its
	// key; the root's, "", sums every row.
	sums map[string]du.Totals

	// listedRootDevice is the device inferred from this version's
	// inventory rows, without opening the live root.
	listedRootDevice *uint64

	// linked counts the rows, other than directories', with more than one
	// link or an unknown number: a file counted once among several names
	// is not counted by its rows alone.
	linked int64

	// offDevice counts the rows not known to be on the listing root's
	// device: a reader of the listing stops at such a directory.
	offDevice int64

	// unresolved counts the rows whose kind the listing did not read.
	unresolved int64

	// limited is a tally that stopped at its limit on hard-linked files.
	limited bool

	// incomplete is a fold that did not read every row at the keys.
	incomplete bool
}

// errTallyStopped ends a walk whose tally stopped at its limit.
var errTallyStopped = errors.New("local: the tally of replaced rows stopped at its limit")

// tallyReplaced reads what a Filesystem's listing, listed, holds at keys
// and sums it by du's rules for each of directories, keys ending in "/"
// and "" for the root, as a refresh's tally sums a walk
// (localfs.ObserveInventory). rootDevice is the listing root's device,
// nil when unknown. It costs the rows read, those of the walked directory.
func tallyReplaced(ctx context.Context, listed swathsource.Lister, keys replacedKeys, directories []string, rootDevice *uint64, maxLinkedFiles int) (replacedRows, error) {
	tally, err := du.New(du.Options{Prefixes: directories, MaxInodes: maxLinkedFiles})
	if err != nil {
		return replacedRows{}, err
	}
	rows := replacedRows{}
	var counted []listing.Entry
	add := func(entries []listing.Entry) error {
		counted = counted[:0]
		for _, entry := range entries {
			rows.note(entry, rootDevice)
			if entry.Kind != listing.KindFile {
				entry.Size = nil
			}
			counted = append(counted, entry)
		}

		err := tally.Add(counted)
		if errors.Is(err, du.ErrInodeLimit) {
			rows.limited = true
			return errTallyStopped
		}
		return err
	}

	err = addExactKeys(ctx, listed, keys, add)
	if err == nil {
		err = addSubtree(ctx, listed, keys.scope, &rows, add)
	}
	if err != nil && !errors.Is(err, errTallyStopped) {
		return replacedRows{}, err
	}

	rows.sums = make(map[string]du.Totals, len(directories))
	for _, sum := range tally.Result() {
		rows.sums[sum.Prefix] = sum
	}
	return rows, nil
}

// addExactKeys adds the row at each key replaced alone. A lookup of a key
// without a trailing "/" also answers with a directory's row, at its
// directory key; that row is added at its own key alone, or with the
// walked directory's subtree.
func addExactKeys(ctx context.Context, listed swathsource.Lister, keys replacedKeys, add func([]listing.Entry) error) error {
	for _, key := range keys.exact {
		found, err := listed.Lookup(ctx, []byte(key))
		if err != nil {
			return err
		}
		if found.State != listing.LookupPresent || found.Entry == nil || string(found.Entry.Key) != key {
			continue
		}
		if err := add([]listing.Entry{*found.Entry}); err != nil {
			return err
		}
	}
	return nil
}

// addSubtree adds the walked directory's own row and every row under it. A
// listing that holds no directory there has none.
func addSubtree(ctx context.Context, listed swathsource.Lister, scope string, rows *replacedRows, add func([]listing.Entry) error) error {
	summary, err := listed.Walk(ctx, listing.WalkRequest{Prefix: []byte(scope), Workers: 1}, func(batch listing.WalkBatch) error {
		rows.unresolved += int64(len(batch.Unread))
		return add(batch.Entries)
	})
	if summary.Entries == 0 && (errors.Is(err, listing.ErrNotFound) || errors.Is(err, listing.ErrNotDirectory)) {
		return nil
	}
	return err
}

// note records what settling by the rows needs to know of entry.
func (rows *replacedRows) note(entry listing.Entry, rootDevice *uint64) {
	if entry.Kind == listing.KindUnknown {
		rows.unresolved++
	}
	if entry.Kind != listing.KindDir && (entry.Links == nil || *entry.Links != 1) {
		rows.linked++
	}
	if !sameDevice(entry.Device, rootDevice) {
		rows.offDevice++
	}
}

// under is the rows' sums at or under the directory at key.
func (rows replacedRows) under(key string) du.Totals {
	return rows.sums[key]
}
