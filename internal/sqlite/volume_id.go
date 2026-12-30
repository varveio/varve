// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"database/sql"

	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/storage"
)

func volumeIDColumns(id *storage.VolumeID) (kind, value sql.NullString) {
	if id == nil {
		return sql.NullString{}, sql.NullString{}
	}

	return storedText(string(id.Kind)), storedText(id.Value)
}

func volumeIDFromColumns(kind, value sql.NullString) *storage.VolumeID {
	if !kind.Valid || !value.Valid {
		return nil
	}

	return &storage.VolumeID{Kind: swathlocal.VolumeIDKind(kind.String), Value: value.String}
}
