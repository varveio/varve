// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package migrations holds the numbered SQL migrations of the SQLite record.
package migrations

import "embed"

// Files are the migrations, in goose's format, at the root of the file
// system.
//
//go:embed *.sql
var Files embed.FS
