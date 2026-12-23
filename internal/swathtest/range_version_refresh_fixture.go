// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package swathtest

import "github.com/varveio/varve/internal/storage"

// VersionRefresh is what one refresh of a path, run by a Refresher as
// refreshPath runs it, did with the inventory in use: the version it
// offered the record, nil when it wrote its read into none, and the debug
// record of the inventory version (logVersion).
type VersionRefresh struct {
	Version *storage.InventoryVersionUpdate
	Result  storage.PathRefreshResult
	Err     error
	Log     string
}
