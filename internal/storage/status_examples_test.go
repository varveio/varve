// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// TestStatusExamplesReadFails fails each read a choice makes, in turn: the
// one near the place, the one for the shared example and the one of the
// whole filter. The choice makes no read after it, and returns its error as
// it is and no example, not those read before it.
func TestStatusExamplesReadFails(t *testing.T) {
	failure := errors.New("the read failed")
	nearest := &storage.StatusPlace{StorageID: extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, Path: "runs/"}
	for _, test := range []struct {
		name    string
		nearest *storage.StatusPlace
		// reads are what the reads before the failing one answer.
		reads [][]string
	}{
		{"Near", nearest, nil},
		{"Shared", nearest, [][]string{{"runs/"}}},
		{"BroaderAfterNear", nearest, [][]string{nil}},
		{"Broader", nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := storage.StatusRequest{Examples: &storage.PathFilter{}, ExampleTags: map[string][]string{"team": {"atlas"}}}
			reads := 0
			examples, err := storage.StatusExamples(request, &storage.StatusSnapshot{Nearest: test.nearest}, func(storage.StatusExampleRead) ([]string, error) {
				reads++
				if reads <= len(test.reads) {
					return test.reads[reads-1], nil
				}
				return nil, failure
			})
			if err != failure || examples != nil || reads != len(test.reads)+1 {
				t.Errorf("StatusExamples = (%q, %v) after %d reads, want no example and the failure of read %d", examples, err, reads, len(test.reads)+1)
			}
		})
	}
}
