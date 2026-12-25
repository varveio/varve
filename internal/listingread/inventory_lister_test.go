// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"testing"

	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/swathtest"
)

// listerRecord is a swathtest.ListerRecord paired with the record's listing
// read test limits.
type listerRecord struct {
	*swathtest.ListerRecord
	limits listingread.TestLimits
}

// openBackendWithLimits returns an OpenBackend that records the composition's
// TestLimits into *limits.
func openBackendWithLimits(limits *listingread.TestLimits) swathtest.OpenBackend {
	return func(ctx context.Context, home string) (server.Backend, func() error, error) {
		composed, backend, closeRecord, err := openComposition(ctx, Home(home), "test")
		if err == nil {
			*limits = listingread.LimitsForTest(composed.Reads)
		}
		return backend, closeRecord, err
	}
}

// openListerRecord opens the record of home, adding the Filesystem work at
// the folder work when it is not recorded yet.
func openListerRecord(t *testing.T, home Home, work string) *listerRecord {
	t.Helper()
	var limits listingread.TestLimits
	return &listerRecord{
		ListerRecord: swathtest.OpenListerRecord(t, string(home), work, openBackendWithLimits(&limits)),
		limits:       limits,
	}
}

// newListerRecord is a new record whose home is the folder home inside
// the Filesystem work, which holds two files of 6 and 5000 bytes.
func newListerRecord(t *testing.T) *listerRecord {
	t.Helper()
	var limits listingread.TestLimits
	return &listerRecord{
		ListerRecord: swathtest.NewListerRecord(t, openBackendWithLimits(&limits)),
		limits:       limits,
	}
}
