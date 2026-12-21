// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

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
