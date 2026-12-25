// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/observation"
)

// TestClientEntryHoldsWhatTheRecordHolds checks the entry of a client's
// observation against what the record holds of a live read: a file, an
// object and an object beside a prefix each give their length, which the
// record requires of them; only a file gives space on disk.
func TestClientEntryHoldsWhatTheRecordHolds(t *testing.T) {
	size := int64(3)
	for _, test := range []struct {
		name  string
		kind  observation.Kind
		entry ExactRecord
		field string
	}{
		{"a file with its length", observation.KindFile, ExactRecord{SizeBytes: &size, AllocatedBytes: &size}, ""},
		{"an object with its length", observation.KindObject, ExactRecord{SizeBytes: &size}, ""},
		{"a file without a length", observation.KindFile, ExactRecord{AllocatedBytes: &size}, "e.size_bytes"},
		{"an object without a length", observation.KindObject, ExactRecord{}, "e.size_bytes"},
		{"an object beside a prefix without a length", observation.KindObjectAndPrefix, ExactRecord{}, "e.size_bytes"},
		{"an object with space on disk", observation.KindObject, ExactRecord{SizeBytes: &size, AllocatedBytes: &size}, "e.allocated_bytes"},
	} {
		err := checkClientEntry("e", test.kind, test.entry)
		var refusal *apierr.Error
		errors.As(err, &refusal)
		switch {
		case test.field == "" && err != nil:
			t.Errorf("%s = %v, want it taken", test.name, err)
		case test.field != "" && (refusal == nil || refusal.Details()["field"] != test.field):
			t.Errorf("%s = %v, want INVALID_REQUEST naming %s", test.name, err, test.field)
		}
	}
}
