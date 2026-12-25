// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package listingread_test

import (
	"strings"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
)

// refreshOptions shape one refresh: beforeWalk, when set, changes the tree
// once as the walk of the read written into the inventory starts; refuse,
// when set, is the record's answer to the version offered, which is then
// not published, as a refresh stopped before its transaction is; observed,
// when set, is given the observer the resolver bound, from which a test
// reads why the read was written into no version (TestVersionObserver.Declined).
type refreshOptions struct {
	request    storage.PathRefreshRequest
	beforeWalk func()
	refuse     error
	observed   func(*listingread.TestVersionObserver)
}

// refreshInto refreshes path in the storage id of lister through a
// Refresher over the record, with a resolver built as the composition
// builds it, under the record's limits. It fails the test on an error
// unless options refuse the version.
func refreshInto(t *testing.T, lister *listerRecord, id extid.StorageID, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	var log strings.Builder
	resolver := listingread.NewTestRefreshResolver(t, lister.Store, lister.limits, &log, options.observed, options.beforeWalk)
	return swathtest.RefreshInto(t, lister.Store, resolver, lister.Backend.Service, id, path, options.request, options.refuse, &log)
}

// refreshInto is refreshInto of path in the record's Filesystem.
func (record versionedRecord) refreshInto(t *testing.T, path string, options refreshOptions) swathtest.VersionRefresh {
	t.Helper()
	return refreshInto(t, &listerRecord{ListerRecord: record.Lister, limits: record.limits}, record.ID, path, options)
}
