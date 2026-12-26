// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestObservationObservedFrom checks that observationFromRecord maps
// ObservedFrom onto the wire Observation when present and leaves it nil and
// omitted from JSON when absent, while keeping observed_at, source and
// coverage non-null. It calls observationFromRecord directly so both the
// populated and absent-start record shapes are covered without depending on
// a store migration or reader.
func TestObservationObservedFrom(t *testing.T) {
	started := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	observed := time.Date(2026, 11, 1, 0, 1, 0, 0, time.UTC)
	size := int64(42)

	for _, test := range []struct {
		name         string
		observedFrom *time.Time
		wantJSON     string
	}{
		{
			name:         "present",
			observedFrom: &started,
			wantJSON:     `"2026-11-01T00:00:00.000000000Z"`,
		},
		{
			name:         "absent",
			observedFrom: nil,
			wantJSON:     "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := &storage.ObservationRecord{
				Kind:         observation.KindFile,
				Coverage:     observation.CoverageFull,
				Exact:        &storage.ExactRecord{Bytes: size, SizeBytes: &size},
				ObservedFrom: test.observedFrom,
				ObservedAt:   observed,
				Source:       storage.ObservationSourceLive,
			}

			got, err := observationFromRecord(record)
			if err != nil {
				t.Fatalf("observationFromRecord: %v", err)
			}

			if test.observedFrom == nil {
				if got.ObservedFrom != nil {
					t.Fatalf("ObservedFrom = %v, want nil", got.ObservedFrom)
				}
			} else if got.ObservedFrom == nil || !got.ObservedFrom.Equal(*test.observedFrom) {
				t.Fatalf("ObservedFrom = %v, want %v", got.ObservedFrom, *test.observedFrom)
			}

			if !got.ObservedAt.Equal(observed) {
				t.Fatalf("ObservedAt = %v, want %v", got.ObservedAt, observed)
			}
			if got.Source != apiv1.SourceLive {
				t.Fatalf("Source = %q, want %q", got.Source, apiv1.SourceLive)
			}
			if got.Coverage != apiv1.CoverageFull {
				t.Fatalf("Coverage = %q, want %q", got.Coverage, apiv1.CoverageFull)
			}

			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}

			rawFrom, present := fields["observed_from"]
			if test.wantJSON == "" {
				if present {
					t.Fatalf("observed_from = %s, want absent from %s", rawFrom, encoded)
				}
			} else if !present || string(rawFrom) != test.wantJSON {
				t.Fatalf("observed_from = (%v, %s), want (true, %s) in %s", present, rawFrom, test.wantJSON, encoded)
			}

			for field, want := range map[string]string{
				"observed_at": `"2026-11-01T00:01:00.000000000Z"`,
				"source":      `"live"`,
				"coverage":    `"full"`,
			} {
				if gotValue := string(fields[field]); gotValue != want {
					t.Errorf("%s = %s, want %s", field, gotValue, want)
				}
			}
		})
	}
}

// TestObservationWithUnknownLength maps an observation whose listing
// recorded space on disk and no length, for a file and for a directory
// holding one such file. The contract keeps the facts with a null
// size_bytes beside the known allocated_bytes; it is not an INTERNAL error.
// The directory's exclusions carry each count under its own member.
func TestObservationWithUnknownLength(t *testing.T) {
	allocated := int64(4096)
	observed := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	stats := &storage.StatsRecord{Count: 1, Bytes: allocated, AllocatedBytes: &allocated}

	t.Run("file", func(t *testing.T) {
		record := &storage.ObservationRecord{
			Kind:       observation.KindFile,
			Coverage:   observation.CoverageFull,
			Exact:      &storage.ExactRecord{Bytes: allocated, AllocatedBytes: &allocated},
			Stats:      stats,
			ObservedAt: observed,
			Source:     storage.ObservationSourceLive,
		}

		observation, err := observationFromRecord(record)
		if err != nil {
			t.Fatalf("observationFromRecord: %v", err)
		}
		entry := observation.Entry
		if entry == nil || entry.SizeBytes != nil || entry.AllocatedBytes == nil || *entry.AllocatedBytes != allocated {
			t.Fatalf("entry = %+v, want size_bytes null and allocated_bytes %d", entry, allocated)
		}
		subtree := observation.Subtree
		if subtree == nil || subtree.FileCount != 1 || subtree.SizeBytes != nil || subtree.AllocatedBytes == nil || *subtree.AllocatedBytes != allocated {
			t.Fatalf("subtree = %+v, want one file, size_bytes null and allocated_bytes %d", subtree, allocated)
		}
	})

	t.Run("directory", func(t *testing.T) {
		record := &storage.ObservationRecord{
			Kind:       observation.KindDirectory,
			Coverage:   observation.CoverageFull,
			Stats:      stats,
			ObservedAt: observed,
			Source:     storage.ObservationSourceLive,

			PermissionDeniedCount: 1,
			NestedMountCount:      2,
			SymlinkCount:          3,
			BudgetCount:           4,
			IOErrorCount:          5,
		}

		observation, err := observationFromRecord(record)
		if err != nil {
			t.Fatalf("observationFromRecord: %v", err)
		}
		if observation.Entry != nil {
			t.Fatalf("entry = %+v, want none for a directory", observation.Entry)
		}
		subtree := observation.Subtree
		if subtree == nil || subtree.FileCount != 1 || subtree.SizeBytes != nil || subtree.AllocatedBytes == nil || *subtree.AllocatedBytes != allocated {
			t.Fatalf("subtree = %+v, want one file, size_bytes null and allocated_bytes %d", subtree, allocated)
		}
		want := apiv1.Exclusions{PermissionDenied: 1, NestedMount: 2, Symlink: 3, OverBudget: 4, IoError: 5}
		if observation.Exclusions == nil || *observation.Exclusions != want {
			t.Fatalf("exclusions = %+v, want %+v, each count under its own member", observation.Exclusions, want)
		}
	})
}

// TestAnswersGiveInstantsToTheMicrosecond registers a file, which reads it
// live, with a clock given to the nanosecond: the registration's times are
// the clock's cut to the microsecond, and so are the read's time and,
// where the filesystem keeps nanoseconds, the file's modified time.
func TestAnswersGiveInstantsToTheMicrosecond(t *testing.T) {
	now := time.Date(2026, 11, 26, 12, 0, 0, 123456789, time.UTC)
	clocked := time.Date(2026, 11, 26, 12, 0, 0, 123456000, time.UTC)
	record := newTestRecordWithClock(t, func() time.Time { return now })
	file := filepath.Join(record.root, "atlas", "README.md")
	modified := time.Date(2026, 11, 25, 16, 48, 41, 192735911, time.UTC)
	if err := os.Chtimes(file, modified, modified); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	keptNanoseconds := info.ModTime().Equal(modified)
	client := localClient(t, record.backend)

	registered, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas/README.md"})
	if err != nil || registered.JSON201 == nil || registered.JSON201.Registration == nil {
		t.Fatalf("register = %v %s", err, registered.Body)
	}
	read, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas/README.md"})
	if err != nil || read.JSON200 == nil {
		t.Fatalf("get = %v %s", err, read.Body)
	}

	for name, path := range map[string]*apiv1.Path{"register": registered.JSON201.Registration, "get": read.JSON200} {
		if !path.RegisteredAt.Equal(clocked) || !path.UpdatedAt.Equal(clocked) {
			t.Errorf("%s: registered at %v, updated at %v, want both %v", name, path.RegisteredAt, path.UpdatedAt, clocked)
		}
		observation := path.Observation
		if observation == nil || observation.Entry == nil || observation.Entry.LastModifiedAt == nil {
			t.Fatalf("%s: observation = %+v, want the file's", name, observation)
		}
		if observed := observation.ObservedAt.Time; observed.IsZero() || observed.Nanosecond()%1000 != 0 {
			t.Errorf("%s: observed at %v, want a time to the microsecond", name, observed)
		}
		if want := time.Date(2026, 11, 25, 16, 48, 41, 192735000, time.UTC); keptNanoseconds && !observation.Entry.LastModifiedAt.Equal(want) {
			t.Errorf("%s: last modified at %v, want %v", name, observation.Entry.LastModifiedAt, want)
		}
	}
	if !keptNanoseconds {
		t.Logf("this filesystem keeps %v for %v: the modified time is not checked", info.ModTime(), modified)
	}
}
