// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/storage"
)

func volumeIDColumns(id *storage.VolumeID) (kind, value any) {
	if id == nil {
		return nil, nil
	}

	return string(id.Kind), id.Value
}

func volumeIDFromColumns(kind, value any) *storage.VolumeID {
	name, knownKind := nullableString(kind)
	uuid, knownValue := nullableString(value)
	if !knownKind || !knownValue {
		return nil
	}

	return &storage.VolumeID{Kind: swathlocal.VolumeIDKind(name), Value: uuid}
}
