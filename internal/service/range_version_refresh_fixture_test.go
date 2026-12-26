// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package service

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshOptions shape one refresh: refuse, when set, is the record's
// answer to the version offered, which is then not published, as a refresh
// stopped before its transaction is.
type refreshOptions struct {
	request storage.PathRefreshRequest
	refuse  error

	// paths, when set, is the service the refresher asks in place of the
	// record's.
	paths storage.RefreshSupport
}

// refreshInto refreshes path in the storage id of lister through a
// Refresher over the record, with a resolver built as the composition
// builds it (listingread.Reads.Resolver). It fails the test on an error
// unless options refuse the version.
func refreshInto(t *testing.T, lister *swathtest.ListerRecord, id extid.StorageID, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	var log strings.Builder
	reads := listingread.New(lister.Store, listingread.Options{Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	t.Cleanup(func() { _ = reads.Close() })

	var paths storage.RefreshSupport = lister.Backend.Service
	if options.paths != nil {
		paths = options.paths
	}
	return swathtest.RefreshInto(t, currentKeeping{RefreshRepository: lister.Store}, reads.Resolver("test"), paths, id, path, options.request, options.refuse, &log)
}

// refreshInto is refreshInto of path in the record's Filesystem.
func (record versionedRecord) refreshInto(t *testing.T, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	return refreshInto(t, record.Lister, record.ID, path, options)
}

// settledFromSaved is, for each path above the read that update prepared,
// whether its figure was settled from its saved one (true) or measured
// again (false).
func settledFromSaved(update storage.InventoryVersionUpdate) map[string]bool {
	settled := make(map[string]bool, len(update.Ancestors))
	for _, ancestor := range update.Ancestors {
		settled[ancestor.Path] = ancestor.FromSaved
	}
	return settled
}
