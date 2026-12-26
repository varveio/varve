// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// TestDroppedListingRefusals names the listing at a drop-off in the refusals of
// its read, whose details have no location, and a part at fault in the details
// alone.
func TestDroppedListingRefusals(t *testing.T) {
	id := extid.StorageID{Type: extid.Filesystem}
	for _, test := range []struct {
		cause   error
		message string
		reason  string
		part    string
	}{
		{ErrNotAListing, "no listing that Varve can read is at the drop-off", "not_a_listing", ""},
		{ErrIndexLimit, "the key indexes of the listing at the drop-off need more memory than a read keeps", "index_too_large", ""},
		{&ListingRefusal{Reason: InventoryPartMismatch, Part: "data/p"}, "a part of the listing at the drop-off is not the one that its manifest names", "part_mismatch", "data/p"},
	} {
		refused := refusal(t, droppedListing(id).unread(test.cause))
		want := map[string]any{"storage_id": id.String(), "location": nil, "reason": test.reason}
		if test.part != "" {
			want["part"] = test.part
		}
		if refused.Code() != apierr.CodeInvalidInventory || refused.Message() != test.message || !reflect.DeepEqual(refused.Details(), want) {
			t.Errorf("%v: %s %q %v, want INVALID_INVENTORY %q %v", test.cause, refused.Code(), refused.Message(), refused.Details(), test.message, want)
		}
	}
}

// TestAWriteIsUncertainOnlyWhenItsFailureSaysNothing classifies failures
// of a received inventory's write: a refusal of the row says nothing was
// written, and only INTERNAL, UNAVAILABLE and a failure that is no
// refusal leave the outcome open.
func TestAWriteIsUncertainOnlyWhenItsFailureSaysNothing(t *testing.T) {
	id := extid.StorageID{Type: extid.Bucket}
	for _, test := range []struct {
		name      string
		err       error
		uncertain bool
	}{
		{"INTERNAL", apierr.New(apierr.CodeInternal, "the record could not be written", nil), true},
		{"UNAVAILABLE", apierr.New(apierr.CodeUnavailable, "the record is busy", nil), true},
		{"NothingWritten UNAVAILABLE", NothingWritten(apierr.Wrap(apierr.CodeUnavailable, "the database is busy; try again", nil, apierr.RecordFailure(errors.New("acquire timed out")))), false},
		{"NothingWritten INTERNAL", NothingWritten(apierr.New(apierr.CodeInternal, "pre-commit fault", nil)), false},
		{"wrapped NothingWritten UNAVAILABLE", fmt.Errorf("insert: %w", NothingWritten(apierr.New(apierr.CodeUnavailable, "busy", nil))), false},
		{"joined NothingWritten errors", errors.Join(NothingWritten(apierr.New(apierr.CodeUnavailable, "a", nil)), NothingWritten(apierr.New(apierr.CodeUnavailable, "b", nil))), false},
		{"joined uncertain then NothingWritten stays uncertain", errors.Join(apierr.New(apierr.CodeUnavailable, "commit lost", nil), NothingWritten(apierr.New(apierr.CodeUnavailable, "acquire busy", nil))), true},
		{"joined NothingWritten then uncertain stays uncertain", errors.Join(NothingWritten(apierr.New(apierr.CodeUnavailable, "acquire busy", nil)), apierr.New(apierr.CodeUnavailable, "commit lost", nil)), true},
		{"wrapped join with uncertain sibling stays uncertain", fmt.Errorf("record: %w", errors.Join(NothingWritten(apierr.New(apierr.CodeUnavailable, "acquire busy", nil)), apierr.New(apierr.CodeInternal, "commit lost", nil))), true},
		{"multi-%w with unknown sibling stays uncertain", fmt.Errorf("%w: %w", NothingWritten(apierr.New(apierr.CodeUnavailable, "acquire busy", nil)), errors.New("connection reset")), true},
		{"a failure that is no refusal", errors.New("connection reset"), true},
		{"a wrapped INTERNAL", fmt.Errorf("insert: %w", apierr.New(apierr.CodeInternal, "lost", nil)), true},
		{"INTERNAL with a storage gone in its cause", apierr.Wrap(apierr.CodeInternal, "lost", nil, ErrStorageNotFound), true},
		{"UNAVAILABLE beside a storage gone", errors.Join(ErrStorageNotFound, apierr.New(apierr.CodeUnavailable, "busy", nil)), true},
		{"a reader that became the server", CheckClientRead(id, FilesystemRecord{}, BucketRecord{Reader: ReaderServer}), false},
		{"a storage gone", ErrStorageNotFound, false},
		{"a wrapped storage gone", fmt.Errorf("insert: %w", ErrStorageNotFound), false},
		{"STORAGE_NOT_FOUND", apierr.New(apierr.CodeStorageNotFound, "no storage", nil), false},
		{"a conflict", apierr.New(apierr.CodeStorageConflict, "the row conflicts", nil), false},
	} {
		if got := writeUncertain(test.err, ErrStorageNotFound); got != test.uncertain {
			t.Errorf("%s: uncertain %t, want %t", test.name, got, test.uncertain)
		}
	}
}

// lateTimer is a context whose deadline has passed with its timer yet to
// fire: it ends only after its deadline is asked for.
type lateTimer struct {
	context.Context
	fire func()
	done chan struct{}
}

func (ctx *lateTimer) Deadline() (time.Time, bool) {
	go ctx.fire()
	return time.Now().Add(-time.Nanosecond), true
}

func (ctx *lateTimer) Done() <-chan struct{} { return ctx.done }

func (ctx *lateTimer) Err() error {
	select {
	case <-ctx.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// TestRequestEndSeesADeadlineBeforeItsTimerFires is of the last look at a
// commit's context before its row is written.
func TestRequestEndSeesADeadlineBeforeItsTimerFires(t *testing.T) {
	done := make(chan struct{})
	ctx := &lateTimer{Context: t.Context(), done: done, fire: sync.OnceFunc(func() { close(done) })}
	defer ctx.fire()
	if err := requestEnd(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("requestEnd past the deadline = %v, want it ended", err)
	}
	if err := requestEnd(t.Context()); err != nil {
		t.Errorf("requestEnd of a live context = %v", err)
	}
}

type stubRecordStore struct {
	InventoryReceiveStore
	insertErr   error
	usableErr   error
	usableCalls int
}

func (s *stubRecordStore) InsertReceivedInventory(context.Context, ExternalInventory) (InventoryRecord, bool, error) {
	return InventoryRecord{}, false, s.insertErr
}

func (s *stubRecordStore) UsableInventory(context.Context, extid.Payload) (UsableInventory, error) {
	s.usableCalls++
	return UsableInventory{}, s.usableErr
}

type stubCopiedListing struct {
	CopiedListing
}

func (stubCopiedListing) Keep(context.Context, extid.Payload) error { return nil }

type stubRecordDropOff struct {
	DropOff
	recordingCalls   int
	notRecordedCalls int
}

func (d *stubRecordDropOff) Recording(context.Context) error {
	d.recordingCalls++
	return nil
}

func (d *stubRecordDropOff) NotRecorded(context.Context) error {
	d.notRecordedCalls++
	return nil
}

type stubListingRemover struct {
	ListingFilesRemover
	removed []ListingFiles
}

func (r *stubListingRemover) RemoveListings(_ context.Context, listings []ListingFiles) error {
	r.removed = append(r.removed, listings...)
	return nil
}

// TestNothingWrittenRestoresDropOffWithoutReadingStore tests the unexported
// InventoryReceiver.record boundary directly (so we can inject exact store
// failures without staging a full Swath listing on disk) to verify that an
// UNAVAILABLE insert error marked NothingWritten preserves its API error and
// record-failure identity while immediately removing the kept copy and clearing
// the drop-off's recording mark without calling UsableInventory, whereas an
// unmarked UNAVAILABLE error still runs afterFailedWrite and leaves the copy
// and recording mark alone when the store cannot be read.
func TestNothingWrittenRestoresDropOffWithoutReadingStore(t *testing.T) {
	if got := NothingWritten(nil); got != nil {
		t.Fatalf("NothingWritten(nil) = %v, want nil", got)
	}
	cause := errors.New("acquire database connection: timed out")
	baseErr := apierr.Wrap(apierr.CodeUnavailable, "the database is busy; try again", nil, apierr.RecordFailure(cause))
	marked := NothingWritten(baseErr)
	var apiErr *apierr.Error
	if !errors.As(marked, &apiErr) || apiErr.Code() != apierr.CodeUnavailable || !apierr.IsRecordFailure(marked) ||
		!errors.Is(marked, ErrNothingWritten) || !errors.Is(marked, cause) || marked.Error() != baseErr.Error() {
		t.Fatalf("NothingWritten(%v) lost error metadata: code=%v recordFailure=%t nothingWritten=%t cause=%t msg=%q",
			baseErr, apiErr, apierr.IsRecordFailure(marked), errors.Is(marked, ErrNothingWritten), errors.Is(marked, cause), marked.Error())
	}

	storageID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventoryID := extid.Payload{2}
	row := ExternalInventory{ID: inventoryID, StorageID: storageID}

	for _, tc := range []struct {
		name            string
		insertErr       error
		wantUsableCalls int
		wantNotRecorded int
		wantRemoved     int
		wantUncertain   bool
	}{
		{
			name:            "NothingWritten restores drop-off and removes copy without store read",
			insertErr:       marked,
			wantUsableCalls: 0,
			wantNotRecorded: 1,
			wantRemoved:     1,
			wantUncertain:   false,
		},
		{
			name:            "unmarked UNAVAILABLE probes store and preserves copy when store is unavailable",
			insertErr:       baseErr,
			wantUsableCalls: 1,
			wantNotRecorded: 0,
			wantRemoved:     0,
			wantUncertain:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &stubRecordStore{insertErr: tc.insertErr, usableErr: baseErr}
			remover := &stubListingRemover{}
			drop := &stubRecordDropOff{}
			receiver := &InventoryReceiver{store: store, remove: remover}

			got, err := receiver.record(t.Context(), stubCopiedListing{}, row, drop)
			var gotAPI *apierr.Error
			if !errors.As(err, &gotAPI) || gotAPI != baseErr || gotAPI.Code() != apierr.CodeUnavailable || !apierr.IsRecordFailure(err) {
				t.Fatalf("record err = %v, want UNAVAILABLE record failure wrapping baseErr", err)
			}
			_, isUncertain := errors.AsType[uncertainWrite](err)
			if isUncertain != tc.wantUncertain {
				t.Errorf("uncertainWrite = %t, want %t", isUncertain, tc.wantUncertain)
			}
			if tc.wantUncertain {
				if got.Cleanup == nil {
					t.Errorf("Cleanup = nil, want leave-for-sweep error when UsableInventory failed")
				}
			} else if got.Cleanup != nil {
				t.Errorf("Cleanup = %v, want nil", got.Cleanup)
			}
			if drop.recordingCalls != 1 {
				t.Errorf("Recording calls = %d, want 1", drop.recordingCalls)
			}
			if store.usableCalls != tc.wantUsableCalls {
				t.Errorf("UsableInventory calls = %d, want %d", store.usableCalls, tc.wantUsableCalls)
			}
			if drop.notRecordedCalls != tc.wantNotRecorded {
				t.Errorf("NotRecorded calls = %d, want %d", drop.notRecordedCalls, tc.wantNotRecorded)
			}
			var wantRemoved []ListingFiles
			if tc.wantRemoved > 0 {
				wantRemoved = []ListingFiles{copyOf(storageID, inventoryID)}
			}
			if !reflect.DeepEqual(remover.removed, wantRemoved) {
				t.Errorf("removed listings = %+v, want %+v", remover.removed, wantRemoved)
			}
		})
	}
}
