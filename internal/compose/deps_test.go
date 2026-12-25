// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package compose_test

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestComposeDependsOnNoSQLiteOrService fails if internal/compose, outside
// its tests, depends on the SQLite adapter, any SQLite driver, or
// internal/service: compose wires Varve's domain over store interfaces so
// hosts backed by other stores can share it without linking SQLite.
func TestComposeDependsOnNoSQLiteOrService(t *testing.T) {
	swathtest.RefuseDependencies(t, "github.com/varveio/varve/internal/compose",
		"github.com/varveio/varve/internal/sqlite",
		"github.com/varveio/varve/internal/service",
		"modernc.org/sqlite",
		"github.com/mattn/go-sqlite3",
		"github.com/ncruces/go-sqlite3",
	)
}
