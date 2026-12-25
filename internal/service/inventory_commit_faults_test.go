// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestTheCopyCheckedIsTheOneRecorded puts another folder in the place of the
// copy. While the copy is checked, that changes nothing. Before the copy is
// published, nothing is recorded, and the same handle is taken again.
func TestTheCopyCheckedIsTheOneRecorded(t *testing.T) {
	t.Run("while it is checked", func(t *testing.T) {
		fixture := newCommitFixture(t)
		handler := fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
			return faultInbox{ListingInbox: inbox, read: func(read func() (storage.ImportedListing, error)) (storage.ImportedListing, error) {
				copied := fixture.putAside(t)
				writeFile(t, filepath.Join(copied, "manifest.json"), "another")
				listing, err := read()
				if err := errors.Join(os.RemoveAll(copied), os.Rename(copied+".aside", copied)); err != nil {
					t.Error(err)
				}
				return listing, err
			}}
		})
		committed(t, handler, fixture.listing(t, "run"), nil, true)
	})
	t.Run("before it is published", func(t *testing.T) {
		fixture := newCommitFixture(t)
		at := fixture.listing(t, "run")
		var other string
		handler := fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
			return faultInbox{ListingInbox: inbox, keep: func(_ extid.Payload, keep func() error) error {
				other = fixture.putAside(t)
				writeFile(t, filepath.Join(other, "manifest.json"), "another")
				return keep()
			}}
		})
		refused(t, handler, at, nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "not_a_regular_file"})
		if ids := fixture.inventories(t, "scratch"); len(ids) != 0 {
			t.Errorf("there are the inventories %q, want none", ids)
		}
		for _, name := range fixture.left(t, fixture.id) {
			if strings.HasPrefix(name, "inv_") {
				t.Errorf("%s was published", name)
			}
		}
		if content, err := os.ReadFile(filepath.Join(other, "manifest.json")); err != nil || string(content) != "another" {
			t.Errorf("the other folder's file = %q, %v, want it left", content, err)
		}
		committed(t, fixture.record.Handler, at, nil, true)
	})
}

// TestALinkInTheRecordRefusesACommit puts a link in the place of each folder
// of the record that a copy goes through. Nothing is made where the link leads,
// neither a file nor a folder.
func TestALinkInTheRecordRefusesACommit(t *testing.T) {
	for _, name := range []string{"inventories", "the storage's folder", "the copy, before it is published"} {
		t.Run(name, func(t *testing.T) {
			fixture := newCommitFixture(t)
			at := fixture.listing(t, "run")
			elsewhere := t.TempDir()
			inventories := fixture.record.home.InventoriesDirectory()
			handler := fixture.record.Handler
			var link string
			switch name {
			case "inventories":
				link = inventories
			case "the storage's folder":
				if err := os.MkdirAll(inventories, 0o700); err != nil {
					t.Fatal(err)
				}
				link = filepath.Join(inventories, fixture.id)
			default:
				handler = fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
					return faultInbox{ListingInbox: inbox, keep: func(_ extid.Payload, keep func() error) error {
						testtemp.DirectoryLink(t, elsewhere, fixture.putAside(t))
						return keep()
					}}
				})
			}
			if link != "" {
				testtemp.DirectoryLink(t, elsewhere, link)
			}
			refused(t, handler, at, nil, http.StatusBadRequest, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "not_a_regular_file"})
			if ids := fixture.inventories(t, "scratch"); len(ids) != 0 {
				t.Errorf("there are the inventories %q, want none", ids)
			}
			if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
				t.Errorf("where the link leads there are %v, %v, want nothing", entries, err)
			}
			if slices.ContainsFunc(fixture.left(t, fixture.id), func(name string) bool { return strings.HasPrefix(name, "inv_") }) {
				t.Errorf("a copy was published: %q", fixture.left(t, fixture.id))
			}
			if files := fixture.dropOffFiles(t); len(files) == 0 {
				t.Error("the drop-off lost its files")
			}
			if link != "" {
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
			}
			committed(t, fixture.record.Handler, at, nil, true)
		})
	}
}

// TestADiskThatDoesNotTakeTheCopyIsUnavailable has the disk refuse the
// inventory's owner file, and then its folder. A name that is taken stands in
// for a full disk: neither can be made. A disk that takes the copy once the
// commit's time is over is a timeout.
func TestADiskThatDoesNotTakeTheCopyIsUnavailable(t *testing.T) {
	for _, test := range []struct {
		name, suffix string
		late         bool
		status       int
		code         string
	}{
		{"the owner file", ".owner", false, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"the folder", "", false, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"in time", "", true, http.StatusRequestTimeout, "INVALID_REQUEST"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				fixture := newCommitFixture(t)
				at := fixture.listing(t, "run")
				var want []string
				handler := fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
					return faultInbox{ListingInbox: inbox, keep: func(id extid.Payload, keep func() error) error {
						if test.late {
							<-time.After(3 * time.Hour)
							return keep()
						}
						want = []string{extid.NewInventoryID(id).String() + test.suffix}
						writeFile(t, filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, want[0], "held"), "x")
						return keep()
					}}
				})
				refused(t, handler, at, nil, test.status, test.code, nil)
				if ids, left := fixture.inventories(t, "scratch"), fixture.left(t, fixture.id); len(ids) != 0 || !slices.Equal(left, want) {
					t.Errorf("there are the inventories %q and the files %q, want none and what was there, %q", ids, left, want)
				}
				committed(t, fixture.record.Handler, at, nil, true)
			})
		})
	}
}

// cutOff commits at with a store that stops the server by a panic: its turn and
// its locks are given back, as by a process that ends, and nothing else.
func (fixture commitFixture) cutOff(t *testing.T, at namedListing, store eventStore) {
	t.Helper()
	const stopped = "the server stops"
	stop := func(before func()) func() {
		return func() {
			if before != nil {
				before()
			}
			panic(stopped)
		}
	}
	if store.inserted != nil {
		store.inserted = stop(store.inserted)
	} else {
		store.insert = func(context.Context) error { stop(nil)(); return nil }
	}
	id, err := extid.ParseStorageID(fixture.id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if caught := recover(); caught != stopped {
			t.Fatalf("the commit ended with %v, want the server stopped", caught)
		}
	}()
	_, err = fixture.receiver(store, nil).Commit(t.Context(), fixture.record.backend.DropOffs, id, storage.InventoryCommitRequest{Handle: at.handle, ManifestSHA256: strings.TrimPrefix(at.digest, "sha256:"), Use: true})
	t.Fatalf("Commit = %v, want the server stopped", err)
}

// TestAHandleCutOffWhileRecordingIsNotValid stops the server around the write
// of the row. The handle is spent, also when the inventory was deleted before
// anything looked at the drop-off, and when there never was one.
func TestAHandleCutOffWhileRecordingIsNotValid(t *testing.T) {
	for _, written := range []bool{true, false} {
		t.Run(fmt.Sprintf("written %t", written), func(t *testing.T) {
			fixture := newCommitFixture(t)
			at := fixture.drop(t, "scratch", "upload", "imported", fixture.list(t))
			store := eventStore{Store: fixture.record.store}
			if written {
				store.inserted = func() {
					ids := fixture.inventories(t, "scratch")
					if len(ids) != 1 {
						t.Errorf("there are the inventories %q, want the one written", ids)
						return
					}
					mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/inventories/"+ids[0], "", http.StatusOK)
				}
			}
			fixture.cutOff(t, at, store)

			status, answer := upload(t, fixture.record.Handler, at, "late", "x")
			wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
			refused(t, fixture.record.Handler, at, nil, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
			if ids := fixture.inventories(t, "scratch"); len(ids) != 0 {
				t.Errorf("there are the inventories %q, want none", ids)
			}
			if files := fixture.dropOffFiles(t); len(files) != 0 {
				t.Errorf("after a cleanup the drop-off still has %q", files)
			}
		})
	}
}

// TestAWriteThatFailed fails the write of the row. The same commit is taken
// again. But the handle is spent when the record could not be asked what was
// written. A timeout of the store's own is the server's failure, and never the
// 408 of a commit whose time ran out. Nor is a write that the commit's own time
// ended, when the store cannot tell what it did.
func TestAWriteThatFailed(t *testing.T) {
	const timedOut, unreadable = true, true
	rejected := apierr.New(apierr.CodeInvalidRequest, "the store refuses the row", nil)
	busy := apierr.New(apierr.CodeUnavailable, "the store is busy", nil)
	untold := apierr.Wrap(apierr.CodeUnavailable, "the store cannot tell whether the row was written", nil, context.DeadlineExceeded)
	untoldFault := apierr.Wrap(apierr.CodeInternal, "the row could not be written", nil, context.DeadlineExceeded)
	for _, test := range []struct {
		name                 string
		failure              error
		timedOut, unreadable bool
		status               int
		code                 string
	}{
		{"the store refuses the row", rejected, false, false, http.StatusBadRequest, "INVALID_REQUEST"},
		{"the store is busy", busy, false, false, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"the store's network timed out", fmt.Errorf("write: %w", os.ErrDeadlineExceeded), false, false, http.StatusInternalServerError, "INTERNAL"},
		{"the store's own deadline passed", fmt.Errorf("write: %w", context.DeadlineExceeded), false, false, http.StatusInternalServerError, "INTERNAL"},
		{"the store says nothing more", errLostAcknowledgement, false, unreadable, http.StatusInternalServerError, "INTERNAL"},
		{"the time ends an untold write", untold, timedOut, false, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"the time ends a write answered INTERNAL", untoldFault, timedOut, false, http.StatusInternalServerError, "INTERNAL"},
		{"the time ends an untold write, then no read", untold, timedOut, unreadable, http.StatusServiceUnavailable, "UNAVAILABLE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bothWaysTimed(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				var unread error
				read := func(context.Context) error { return unread }
				store := eventStore{Store: fixture.record.store, insert: func(ctx context.Context) error {
					if test.timedOut {
						<-ctx.Done()
					}
					if test.unreadable {
						unread = errors.New("the record could not be read")
					}
					return test.failure
				}}
				// The row is looked for by its ID, and a location's by its place.
				if fixture.inPlace {
					store.find = read
				} else {
					store.usable = read
				}
				began := time.Now()
				refused(t, fixture.over(t, store, nil), at, nil, test.status, test.code, nil)
				if took := time.Since(began); test.timedOut && took != 2*time.Hour {
					t.Errorf("the commit took %s, want 2h", took)
				}
				if ids := fixture.inventories(t, at.storage); len(ids) != 0 {
					t.Errorf("there are the inventories %q, want none", ids)
				}
				if !fixture.inPlace {
					if files := fixture.dropOffFiles(t); (len(files) == 0) != test.unreadable {
						t.Errorf("after a cleanup the drop-off has %q", files)
					}
				}
				if fixture.inPlace || !test.unreadable {
					committed(t, fixture.record.Handler, at, nil, true)
					return
				}
				refused(t, fixture.record.Handler, at, nil, http.StatusBadRequest, "INVALID_REQUEST", badHandleDetails)
			})
		})
	}
}

// TestARowThatCannotBeReadBackIsAnsweredByARepeat writes the row, and then
// neither says so nor can be asked. The commit fails, its copy is kept, and
// the same commit answers the inventory once the record can be read.
func TestARowThatCannotBeReadBackIsAnsweredByARepeat(t *testing.T) {
	fixture := newCommitFixture(t)
	at := fixture.listing(t, "run")
	var unread error
	store := eventStore{Store: fixture.record.store, lost: errLostAcknowledgement, usable: func(context.Context) error { return unread }, inserted: func() {
		unread = errors.New("the record could not be read")
	}}
	refused(t, fixture.over(t, store, nil), at, nil, http.StatusInternalServerError, "INTERNAL", nil)
	repeat := committed(t, fixture.record.Handler, at, nil, false)
	if repeat["in_use"] != false || useErrorOf(repeat) != "use_not_finished" {
		t.Errorf("the repeat = %v, want use_not_finished", repeat)
	}
	if got, want := fixture.folders(t), []string{repeat["id"].(string)}; !slices.Equal(got, want) {
		t.Errorf("the storage's folder holds %q, want %q", got, want)
	}
}

// TestACommitThatEndsAsItsCopyIsReadRecordsNothing ends in the host's release
// of the last read of the copy (listingread.Options.Admit), which succeeded.
// Its client leaves then, or the release panics. No file is left, and the same
// commit is taken.
func TestACommitThatEndsAsItsCopyIsReadRecordsNothing(t *testing.T) {
	const lastRead = 2
	for _, test := range []struct {
		name   string
		status int
		code   string
		panics bool
	}{{"its client leaves", 499, "CANCELED", false}, {"the release panics", http.StatusInternalServerError, "INTERNAL", true}} {
		t.Run(test.name, func(t *testing.T) {
			ctx, leave := context.WithCancel(t.Context())
			defer leave()
			var reads atomic.Int32
			fixture := commitFixture{sendFixture: newSendFixtureOver(t, newWiredRecordReading(t, listingread.Options{Admit: storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
				if reads.Add(1) != lastRead {
					return ctx, func() {}, nil
				}
				return ctx, func() {
					if test.panics {
						panic("the host's release")
					}
					leave()
					<-ctx.Done()
				}, nil
			})}))}
			at := fixture.listing(t, "run")
			status, answer := commit(ctx, t, fixture.record.Handler, at, nil)
			wantRefusal(t, status, answer, test.status, test.code, nil)
			if reads.Load() != lastRead {
				t.Errorf("the commit ended after %d reads, want %d", reads.Load(), lastRead)
			}
			fixture.wantNothing(t, "scratch", fixture.id)
			committed(t, fixture.record.Handler, at, nil, true)
		})
	}
}

// TestARepeatThatCannotBeLookedUpIsNotRefused repeats a commit that succeeded
// while the record cannot be read. The answer is the record's failure. It is
// not that the handle is not valid, after which a client would send the listing
// again. The same commit answers the inventory once the record can be read.
func TestARepeatThatCannotBeLookedUpIsNotRefused(t *testing.T) {
	fixture := newCommitFixture(t)
	at := fixture.listing(t, "run")
	id := committed(t, fixture.record.Handler, at, nil, true)["id"].(string)
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{apierr.New(apierr.CodeUnavailable, "the store is busy", nil), http.StatusServiceUnavailable, "UNAVAILABLE"},
		{errors.New("the record could not be read"), http.StatusInternalServerError, "INTERNAL"},
	} {
		refused(t, fixture.over(t, eventStore{Store: fixture.record.store, find: func(context.Context) error { return test.err }}, nil), at, nil, test.status, test.code, nil)
	}
	if ids := fixture.inventories(t, "scratch"); !slices.Equal(ids, []string{id}) {
		t.Errorf("there are the inventories %q, want %s alone", ids, id)
	}
	if repeat := committed(t, fixture.record.Handler, at, nil, false); repeat["id"] != id {
		t.Errorf("the repeat = %v, want %s", repeat, id)
	}
}

// TestAnEarlierWriteIsAnsweredThoughItIsDeleted has an earlier write of the
// handle reach the record just before the commit's own, and its inventory
// deleted once the store has answered it. The commit answers that inventory, as
// the store did, and keeps no copy.
func TestAnEarlierWriteIsAnsweredThoughItIsDeleted(t *testing.T) {
	fixture := newCommitFixture(t)
	at := fixture.listing(t, "run")
	var earlier string
	handler := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error {
		earlier = fixture.recorded(t, at)
		return nil
	}, inserted: func() {
		mustCall(t, fixture.record.Handler, http.MethodDelete, "/api/v1/inventories/"+earlier, "", http.StatusOK)
	}}, nil)
	if inventory := committed(t, handler, at, nil, false); inventory["id"] != earlier || inventory["in_use"] != false {
		t.Errorf("commitInventory = %v, want %s, not in use", inventory, earlier)
	}
	fixture.wantNothing(t, "scratch", fixture.id)
}

// TestARepeatDeletesNothing has nine inventories that are not in use, one more
// than are kept, since the last one's write was made once its commit had
// failed. A repeat of its handle and one of the oldest's answer them, and all
// nine stay. The next commit that records one leaves the newest eight.
func TestARepeatDeletesNothing(t *testing.T) {
	fixture := newCommitFixture(t)
	listing := fixture.list(t)
	var ats []namedListing
	var ids []string
	for range 8 {
		at := fixture.drop(t, "scratch", "upload", "client", listing)
		ats, ids = append(ats, at), append(ids, committed(t, fixture.record.Handler, at, unused, true)["id"].(string))
	}
	var late func() error
	lost := fixture.over(t, uncertainStore{Store: fixture.record.store, insert: func(_ context.Context, row storage.ExternalInventory, write func() error) error {
		late, ids = write, append(ids, extid.NewInventoryID(row.ID).String())
		return errLostAcknowledgement
	}}, nil)
	at := fixture.drop(t, "scratch", "upload", "client", listing)
	refused(t, lost, at, unused, http.StatusInternalServerError, "INTERNAL", nil)
	if err := late(); err != nil {
		t.Fatal(err)
	}
	fixture.holds(t, "once the late write is made", ids...)

	for repeated, id := range map[namedListing]string{at: ids[8], ats[0]: ids[0]} {
		if inventory := committed(t, fixture.record.Handler, repeated, unused, false); inventory["id"] != id {
			t.Errorf("the repeat = %v, want %s", inventory, id)
		}
		fixture.holds(t, "after a repeat", ids...)
	}
	tenth := committed(t, fixture.record.Handler, fixture.drop(t, "scratch", "upload", "client", listing), unused, true)["id"].(string)
	fixture.holds(t, "after a tenth", append(slices.Clone(ids[2:]), tenth)...)
}

// TestARepeatWhileTheInventoryIsPutInUse repeats a commit that has recorded its
// inventory and is putting it in use, which then fails. Both answer the
// inventory, which stays.
func TestARepeatWhileTheInventoryIsPutInUse(t *testing.T) {
	fixture := newCommitFixture(t)
	at := fixture.listing(t, "run")
	var given map[string]any
	handler := fixture.over(t, eventStore{Store: fixture.record.store, use: func(context.Context) error {
		given = committed(t, fixture.record.Handler, at, nil, false)
		return errors.New("the record could not be written")
	}}, nil)
	first := committed(t, handler, at, nil, true)
	if given["id"] != first["id"] || given["in_use"] != false || useErrorOf(given) != "use_not_finished" || useErrorOf(first) != "use_not_finished" {
		t.Errorf("the repeat = %v and the commit = %v, want one inventory whose use did not finish", given, first)
	}
	fixture.holds(t, "after both", first["id"].(string))
}
