// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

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

// TestNothingWrittenKeepsItsError marks a failure without changing what it says.
func TestNothingWrittenKeepsItsError(t *testing.T) {
	if got := NothingWritten(nil); got != nil {
		t.Fatalf("NothingWritten(nil) = %v, want nil", got)
	}
	cause := errors.New("acquire database connection: timed out")
	busy := apierr.Wrap(apierr.CodeUnavailable, "the database is busy; try again", nil, apierr.RecordFailure(cause))
	marked := NothingWritten(busy)
	var refused *apierr.Error
	if !errors.As(marked, &refused) || refused.Code() != apierr.CodeUnavailable || !apierr.IsRecordFailure(marked) ||
		!errors.Is(marked, ErrNothingWritten) || !errors.Is(marked, cause) || marked.Error() != busy.Error() {
		t.Fatalf("NothingWritten(%v) = %v, want the same error, marked", busy, marked)
	}
}
