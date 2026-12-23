// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"math/rand"
	"slices"
	"sort"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// The walk's per-parent owner cache gives every entry the owner and the
// listed marks markListed gives, in key order and out of it, for Buckets and
// Filesystems.
func TestGroupOwnersMatchMarkListed(t *testing.T) {
	cases := map[string]struct {
		id         extid.StorageID
		registered []string
		matched    []string
		keys       []string
	}{
		"bucket": {
			id:         extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}},
			registered: []string{"", "a/", "a/b/", "a/b/c.txt", "d/e/", "f"},
			matched:    []string{"a/", "a/b/c.txt", "d/e/"},
			keys: []string{"a/b/c.txt", "a/b/d.txt", "a/b/e/f.txt", "a/g.txt", "a/h/i.txt",
				"d/e/j.txt", "d/k.txt", "f", "f/", "f/l.txt", "m.txt", "a/b/", "d//n.txt"},
		},
		"filesystem": {
			id:         extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}},
			registered: []string{"", "a", "a/b", "a/b/c.txt", "d/e", "f"},
			matched:    []string{"a", "a/b/c.txt", "d/e"},
			keys: []string{"a/b/c.txt", "a/b/d.txt", "a/b/e/f.txt", "a/g.txt", "a/h/i.txt",
				"d/e/j.txt", "d/k.txt", "f", "f/l.txt", "m.txt", "a/b/", "d/e/"},
		},
	}
	for name, test := range cases {
		orders := map[string][]string{"sorted": append([]string(nil), test.keys...)}
		sort.Strings(orders["sorted"])
		shuffled := append([]string(nil), test.keys...)
		rand.New(rand.NewSource(1)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		orders["shuffled"] = shuffled

		for order, keys := range orders {
			t.Run(name+"/"+order, func(t *testing.T) {
				want, got := ownFigures(test.registered, test.matched), ownFigures(test.registered, test.matched)
				owners := groupOwners{id: test.id, own: got}
				for _, key := range keys {
					entry := listing.Entry{Key: []byte(key), Kind: listing.KindObject}
					wantOwner, wantRegistered := markListed(test.id, want, entry)
					gotOwner, gotRegistered := owners.mark(entry)
					if gotOwner != wantOwner || gotRegistered != wantRegistered {
						t.Fatalf("%q: mark = %q %v, markListed = %q %v", key, gotOwner, gotRegistered, wantOwner, wantRegistered)
					}
				}
				for path, figure := range want {
					if figure != nil && figure.Listed != got[path].Listed {
						t.Fatalf("%q: Listed = %v, markListed gives %v", path, got[path].Listed, figure.Listed)
					}
				}
			})
		}
	}
}

// ownFigures registers every path and gives a figure to the matched ones, as
// groupListing's own map does.
func ownFigures(registered, matched []string) map[string]*storage.GroupOwn {
	own := map[string]*storage.GroupOwn{}
	for _, path := range registered {
		own[path] = nil
	}
	for _, path := range matched {
		own[path] = &storage.GroupOwn{}
	}
	return own
}

// The registered paths below an unread gap are those every path's
// ancestry gives, found by search in sorted order: a sibling that shares
// the gap's name as a prefix is not one of them.
func TestMatchesBelowAGap(t *testing.T) {
	fs := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	for _, test := range []struct {
		id      extid.StorageID
		matches []string
		parent  string
		want    []string
	}{
		{fs, []string{"", "a", "a b", "a/b", "a/b/c", "a0", "ab"}, "a", []string{"a/b", "a/b/c"}},
		{fs, []string{"", "a", "a/b"}, "", []string{"a", "a/b"}},
		{fs, []string{"a", "b"}, "c", []string{}},
		{bucket, []string{"", "a/", "a/b/", "a/c", "ab/"}, "a/", []string{"a/b/", "a/c"}},
		{bucket, []string{"a/", "a/b/"}, "a", nil},
	} {
		got := matchesBelow(test.id, test.matches, test.parent)
		if len(got) != len(test.want) || (len(got) > 0 && !slices.Equal(got, test.want)) {
			t.Errorf("below %q of %q: %q, want %q", test.parent, test.matches, got, test.want)
		}
	}
}
