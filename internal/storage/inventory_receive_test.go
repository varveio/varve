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
