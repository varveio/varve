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

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// TestTheCopyCheckedIsTheOneRecorded puts another folder in the place of the
// copy. While the copy is checked, that changes nothing. Before the copy is
// published, the inventory fails, and the same handle is taken again.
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
		failed(t, handler, at, nil, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "not_a_regular_file"})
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
			if link != "" {
				// The commit cannot show there which process carries it.
				refused(t, handler, at, nil, http.StatusServiceUnavailable, "UNAVAILABLE", nil)
				if ids := fixture.inventories(t, "scratch"); len(ids) != 0 {
					t.Errorf("there are the inventories %q, want none", ids)
				}
			} else {
				failed(t, handler, at, nil, "INVALID_INVENTORY", map[string]any{"storage_id": fixture.id, "location": nil, "reason": "not_a_regular_file"})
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
// for a full disk: neither can be made. The inventory fails, and says that the
// same commit can be made again, which is taken.
func TestADiskThatDoesNotTakeTheCopyIsUnavailable(t *testing.T) {
	for _, test := range []struct{ name, suffix string }{{"the owner file", ".owner"}, {"the folder", ""}} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newCommitFixture(t)
			at := fixture.listing(t, "run")
			var want []string
			handler := fixture.over(t, fixture.record.store, func(inbox storage.ListingInbox) storage.ListingInbox {
				return faultInbox{ListingInbox: inbox, keep: func(id extid.Payload, keep func() error) error {
					want = []string{extid.NewInventoryID(id).String() + test.suffix}
					writeFile(t, filepath.Join(fixture.record.home.InventoriesDirectory(), fixture.id, want[0], "held"), "x")
					return keep()
				}}
			})
			failure := failed(t, handler, at, nil, "UNAVAILABLE", map[string]any{})
			if message := failure["error"].(map[string]any)["message"]; message != "the server could not copy or read the listing then; commit it again" {
				t.Errorf("the message is %q", message)
			}
			if left := fixture.left(t, fixture.id); !slices.Equal(left, want) {
				t.Errorf("there are the files %q, want what was there, %q", left, want)
			}
			committed(t, fixture.record.Handler, at, nil, true)
		})
	}
}

// TestARowThatIsNotWritten fails the write that records a commit. It is
// refused as the store says, nothing is recorded and the drop-off keeps its
// files: the same commit is taken again.
func TestARowThatIsNotWritten(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure error
		status  int
		code    string
	}{
		{"the store refuses the row", apierr.New(apierr.CodeInvalidRequest, "the store refuses the row", nil), http.StatusBadRequest, "INVALID_REQUEST"},
		{"the store is busy", apierr.New(apierr.CodeUnavailable, "the store is busy", nil), http.StatusServiceUnavailable, "UNAVAILABLE"},
		{"the store's network timed out", fmt.Errorf("write: %w", os.ErrDeadlineExceeded), http.StatusInternalServerError, "INTERNAL"},
		{"the store says nothing more", errLostAcknowledgement, http.StatusInternalServerError, "INTERNAL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				at := fixture.listing(t, "run")
				handler := fixture.over(t, eventStore{Store: fixture.record.store, insert: func(context.Context) error { return test.failure }}, nil)
				refused(t, handler, at, nil, test.status, test.code, nil)
				fixture.wantNothing(t, at.storage, fixture.id)
				if files := fixture.dropOffFiles(t); !fixture.inPlace && len(files) == 0 {
					t.Error("the drop-off lost its files")
				}
				committed(t, fixture.record.Handler, at, nil, true)
			})
		})
	}
}

// TestACompletionThatFails fails the write that completes a commit. One that
// was made though its answer was lost, and one made when it is tried again,
// complete the inventory. One that the store refuses fails it, with no copy
// left, and the same commit is taken again.
func TestACompletionThatFails(t *testing.T) {
	var tries int
	for _, test := range []struct {
		name     string
		store    eventStore
		complete bool
	}{
		{"its answer is lost", eventStore{settleLost: errLostAcknowledgement}, true},
		{"it is made the second time", eventStore{settle: func(context.Context) error {
			if tries++; tries == 1 {
				return apierr.New(apierr.CodeUnavailable, "the store is busy", nil)
			}
			return nil
		}}, true},
		{"the store refuses it", eventStore{settle: func(context.Context) error {
			return apierr.New(apierr.CodeInvalidRequest, "the store refuses the row", nil)
		}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, fixture commitFixture) {
				tries = 0
				at := fixture.listing(t, "run")
				store := test.store
				store.Store = fixture.record.store
				handler := fixture.over(t, store, nil)
				if test.complete {
					if inventory := committed(t, handler, at, nil, true); inventory["in_use"] != true {
						t.Errorf("the inventory ended as %v, want it in use", inventory)
					}
					if files := fixture.dropOffFiles(t); len(files) != 0 {
						t.Errorf("the drop-off still has %q", files)
					}
					return
				}
				failed(t, handler, at, nil, "LISTING_FAILED", map[string]any{"reason": "unknown"})
				fixture.wantNoCopy(t, fixture.id)
				committed(t, fixture.record.Handler, at, nil, true)
			})
		})
	}
}

// TestACommitThatEndsAsItsCopyIsReadCompletesNothing ends in the host's release
// of the last read that checks the copy (listingread.Options.Admit), which
// succeeded. The server closes then, or the release panics. No file is left,
// and a panic leaves the same commit to be taken.
func TestACommitThatEndsAsItsCopyIsReadCompletesNothing(t *testing.T) {
	const lastRead = 2
	for _, panics := range []bool{false, true} {
		t.Run(fmt.Sprintf("panics %t", panics), func(t *testing.T) {
			var reads atomic.Int32
			released := make(chan struct{})
			fixture := commitFixture{sendFixture: newSendFixtureOver(t, newWiredRecordReading(t, listingread.Options{Admit: storage.ReadAdmission(func(ctx context.Context) (context.Context, func(), error) {
				if reads.Add(1) != lastRead {
					return ctx, func() {}, nil
				}
				return ctx, func() {
					if panics {
						panic("the host's release")
					}
					close(released)
					<-ctx.Done()
				}, nil
			})}))}
			at := fixture.listing(t, "run")
			if panics {
				failed(t, fixture.record.Handler, at, nil, "LISTING_FAILED", map[string]any{"reason": "unknown"})
				fixture.wantNoCopy(t, fixture.id)
				committed(t, fixture.record.Handler, at, nil, true)
				return
			}
			id := started(t, fixture.record.Handler, at, nil, true)["id"].(string)
			<-released
			if err := fixture.record.backend.Lister.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			if inventory := ended(t, fixture.record.Handler, id); inventory["status"] != "interrupted" || inventory["interruption_reason"] != "stopped" {
				t.Errorf("the inventory ended as %v, want it interrupted", inventory)
			}
			fixture.wantNoCopy(t, fixture.id)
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
