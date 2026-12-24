// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"errors"
	"strings"

	"github.com/varveio/varve/internal/extid"
)

// OwnerKind is the word for the kind of owner, as a record's resource_kind
// column and a message state it.
func OwnerKind(owner extid.Type) string {
	switch owner {
	case extid.Bucket:
		return "bucket"
	case extid.Machine:
		return "machine"
	default:
		return "filesystem"
	}
}

// StorageIDOfKind is the ID of the Filesystem or Bucket that a record holds
// under kind (OwnerKind) and payload. It refuses any other kind.
func StorageIDOfKind(kind string, payload []byte) (extid.StorageID, error) {
	if len(payload) != len(extid.Payload{}) {
		return extid.StorageID{}, errors.New("database contains invalid storage ID")
	}
	id := extid.StorageID{ID: extid.ID{Payload: extid.Payload(payload)}}
	switch kind {
	case "filesystem":
		id.Type = extid.Filesystem
	case "bucket":
		id.Type = extid.Bucket
	default:
		return extid.StorageID{}, errors.New("database contains invalid storage kind")
	}
	return id, nil
}

// CompareOwners orders the owners of paths as a list of paths does: by kind
// word (OwnerKind), then by ID bytes.
func CompareOwners(left, right extid.StorageOrMachineID) int {
	if order := strings.Compare(OwnerKind(left.Type), OwnerKind(right.Type)); order != 0 {
		return order
	}
	return bytes.Compare(left.Payload[:], right.Payload[:])
}
