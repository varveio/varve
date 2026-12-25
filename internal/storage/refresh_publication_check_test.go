// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

func TestCheckPublications(t *testing.T) {
	of := func(kind observation.Kind) PathPublication {
		return PathPublication{Path: "a", Record: ObservationRecord{Kind: kind, Source: ObservationSourceLive}}
	}
	file, object := of(observation.KindFile), of(observation.KindObject)
	if err := CheckPublications(extid.Filesystem, []PathPublication{file, file}); err != nil {
		t.Error(err)
	}
	if err := CheckPublications(extid.Filesystem, []PathPublication{file, object}); !errors.Is(err, ErrObservationKindInvalid) {
		t.Errorf("an object in a Filesystem: %v", err)
	}
	if err := CheckRegistrationObservation(extid.Bucket, object.Record); err != nil {
		t.Error(err)
	}
	if err := CheckRegistrationObservation(extid.Bucket, file.Record); !errors.Is(err, ErrObservationKindInvalid) {
		t.Errorf("a file in a Bucket: %v", err)
	}
	object.Record.Source = "guess"
	if err := CheckRegistrationObservation(extid.Bucket, object.Record); err == nil {
		t.Error("an unknown source is accepted")
	}
}

func TestSettleRegistered(t *testing.T) {
	read := PathRead{Path: "a", Source: ObservationSourceLive, Captured: map[string]bool{"a": true, "a/b": true}}
	if _, err := read.SettleRegistered([]RegisteredPathState{{Path: "a"}, {Path: "a/b"}}); err != nil {
		t.Error(err)
	}
	for _, rows := range [][]RegisteredPathState{nil, {{Path: "a/b"}}, {{Path: "a", Automatic: true}}} {
		if _, err := read.SettleRegistered(rows); !errors.Is(err, ErrPathRecordNotFound) {
			t.Errorf("rows %v: %v", rows, err)
		}
	}
}

func TestSettleUnregisteredTargetConflictOrder(t *testing.T) {
	rows := []RegisteredPathState{{Path: "logs/"}, {Path: "logs/late/"}}
	base := PathRead{
		Path:               "logs/",
		Source:             ObservationSourceLive,
		UnregisteredTarget: true,
		RequireFull:        true,
		KeepUncaptured:     true,
		Captured:           map[string]bool{},
	}

	clientRead := base
	clientRead.ClientRead = true
	if _, err := clientRead.Settle(rows); !errors.Is(err, errPathRegisteredDuringRead) {
		t.Errorf("client read with newly manual target and late child = %v, want errPathRegisteredDuringRead", err)
	}

	serverRead := base
	serverRead.ClientRead = false
	if _, err := serverRead.Settle(rows); err == nil || errors.Is(err, errPathRegisteredDuringRead) {
		t.Errorf("server read with newly manual target and uncaptured child under require_full = %v, want INCOMPLETE_COVERAGE", err)
	}
}
