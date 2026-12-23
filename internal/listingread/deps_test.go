// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestReadsDependOnNoRecordOrComposition fails if the listing read engine,
// outside its tests, depends on the SQLite adapter, on the service that
// composes it or on the server, or on a package below any of them
// (swathtest.RefuseDependencies): it reads the record through storage's
// interfaces and is composed by service. Its tests may build their
// fixtures over any of them.
func TestReadsDependOnNoRecordOrComposition(t *testing.T) {
	swathtest.RefuseDependencies(t, "github.com/varveio/varve/internal/listingread",
		"github.com/varveio/varve/internal/sqlite",
		"github.com/varveio/varve/internal/service",
		"github.com/varveio/varve/internal/server")
}
