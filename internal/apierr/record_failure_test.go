// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apierr

import (
	"errors"
	"fmt"
	"testing"
)

// TestRecordFailureMarksItsCause marks a cause, wraps it as an adapter
// and a caller would, and checks that the failure is found through every
// wrapping, reads and unwraps as its cause, and that nothing else is
// taken for one.
func TestRecordFailureMarksItsCause(t *testing.T) {
	if RecordFailure(nil) != nil {
		t.Fatal("RecordFailure(nil) is not nil")
	}

	cause := errors.New("disk I/O error")
	marked := RecordFailure(cause)
	if marked.Error() != cause.Error() || !errors.Is(marked, cause) {
		t.Fatalf("RecordFailure(%v) reads %q and does not unwrap to its cause", cause, marked)
	}

	wrapped := fmt.Errorf("add a Filesystem: %w", Wrap(CodeUnavailable, "check the record's disk", nil, marked))
	if !IsRecordFailure(wrapped) || !errors.Is(wrapped, cause) {
		t.Fatalf("IsRecordFailure(%v) = false or its cause is lost", wrapped)
	}

	for _, err := range []error{nil, cause, Wrap(CodeUnavailable, "store is busy", nil, cause)} {
		if IsRecordFailure(err) {
			t.Errorf("IsRecordFailure(%v) = true", err)
		}
	}
}
