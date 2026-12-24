// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

func TestStorageIDOfKind(t *testing.T) {
	payload := extid.Payload{1, 2}
	for _, kind := range []extid.Type{extid.Filesystem, extid.Bucket} {
		id, err := StorageIDOfKind(OwnerKind(kind), payload[:])
		if want := (extid.StorageID{ID: extid.ID{Type: kind, Payload: payload}}); err != nil || id != want {
			t.Errorf("%s: %v, %v", OwnerKind(kind), id, err)
		}
	}
	if _, err := StorageIDOfKind(OwnerKind(extid.Machine), payload[:]); err == nil {
		t.Error("a machine is a storage")
	}
	if _, err := StorageIDOfKind("bucket", payload[:3]); err == nil {
		t.Error("a short ID is accepted")
	}
}

func TestCompareOwners(t *testing.T) {
	owner := func(kind extid.Type, first byte) extid.StorageOrMachineID {
		return extid.StorageOrMachineID{ID: extid.ID{Type: kind, Payload: extid.Payload{first}}}
	}
	want := []extid.StorageOrMachineID{owner(extid.Bucket, 2), owner(extid.Bucket, 9), owner(extid.Filesystem, 1), owner(extid.Machine, 0)}
	got := []extid.StorageOrMachineID{want[3], want[1], want[2], want[0]}
	slices.SortFunc(got, CompareOwners)
	if !slices.Equal(got, want) {
		t.Errorf("order %v, want %v", got, want)
	}
}
