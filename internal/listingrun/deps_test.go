// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestRunnerDependsOnNoRecordOrComposition fails if the runner, outside
// its tests, depends on the SQLite adapter, on the service that composes
// it or on the server, or on a package below any of them
// (swathtest.RefuseDependencies): a composition over another store runs
// listings with it. Its tests may build their fixtures over any of them.
func TestRunnerDependsOnNoRecordOrComposition(t *testing.T) {
	swathtest.RefuseDependencies(t, "github.com/varveio/varve/internal/listingrun",
		"github.com/varveio/varve/internal/sqlite",
		"github.com/varveio/varve/internal/service",
		"github.com/varveio/varve/internal/server")
}
