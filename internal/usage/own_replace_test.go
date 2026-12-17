// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"testing"
	"time"
)

// TestReplaceOwnTellsTheNewestTime replaces the part of own figures that
// holds every object modified last: the sum's newest time is told where
// what replaces it is as new or has an object with no time, and not where
// it is older.
func TestReplaceOwnTellsTheNewestTime(t *testing.T) {
	at := func(day int) *time.Time { return new(time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC)) }
	figures := func(objects int64, newest *time.Time, files int64) OwnFigures {
		return OwnFigures{Measure: Measure{Objects: objects, Bytes: 10 * objects}, Newest: newest, NewestFiles: files}
	}
	own, part := figures(3, at(9), 1), figures(1, at(9), 1)
	tests := []struct {
		name   string
		with   OwnFigures
		change OwnChange
		newest *time.Time
		files  int64
	}{
		{"newer", figures(2, at(10), 2), OwnExact, at(10), 2},
		{"as new", figures(1, at(9), 1), OwnExact, at(9), 1},
		{"with no time", figures(1, nil, 0), OwnExact, nil, 0},
		{"older", figures(1, at(5), 1), OwnUnknown, nil, 0},
		{"nothing", OwnFigures{}, OwnUnknown, nil, 0},
	}
	for _, test := range tests {
		got, change := ReplaceOwn(own, part, test.with)
		if change != test.change {
			t.Errorf("%s: change %d, want %d", test.name, change, test.change)
			continue
		}
		if change != OwnExact {
			continue
		}
		if got.Objects != 2+test.with.Objects || (got.Newest == nil) != (test.newest == nil) || got.Newest != nil && !got.Newest.Equal(*test.newest) || got.NewestFiles != test.files {
			t.Errorf("%s: %+v, want %d objects, newest %v with %d files", test.name, got, 2+test.with.Objects, test.newest, test.files)
		}
	}
}
