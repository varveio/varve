// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"path/filepath"
	"testing"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/testtemp"
)

func TestStoreFolderRefusesOutsideInventories(t *testing.T) {
	home := testtemp.ResolvedDir(t)
	resource := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	location := filepath.Join(home, "inventories-copy", resource.String(), "copied-run")

	if folder, ok := storeFolder(home, resource, location); ok || folder != "" {
		t.Fatalf("storeFolder for sibling of inventories = (%q, %t), want empty and false", folder, ok)
	}
}
