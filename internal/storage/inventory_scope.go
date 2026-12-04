// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// InventoryScopeChild returns the immediate child leading to a scoped
// listing when path is an ancestor, or an empty string when it is inside.
func InventoryScopeChild(id extid.StorageID, handle InventoryHandleRecord, path string) (string, error) {
	err := CheckInventoryScope(id, handle, path)
	if err == nil {
		return "", nil
	}
	ancestors := AncestorsFor(id.Type, handle.ScopePrefix)
	child, _ := ancestors.Next()
	for ancestor, ok := ancestors.Next(); ok; ancestor, ok = ancestors.Next() {
		if ancestor == path {
			return child, nil
		}
		child = ancestor
	}

	return "", err
}

// CheckInventoryScope requires path to be at or under the handle's scope.
func CheckInventoryScope(id extid.StorageID, handle InventoryHandleRecord, path string) error {
	scope := handle.ScopePrefix
	if scope == "" || handle.InventoryID == nil {
		return nil
	}
	if id.Type == extid.Bucket && strings.HasPrefix(path, scope) ||
		id.Type == extid.Filesystem && atOrUnder(scope, path) {
		return nil
	}
	return apierr.New(codeInventoryNotUsable, "the inventory in use does not cover the path", map[string]any{
		"storage_id":   id.String(),
		"inventory_id": extid.NewInventoryID(*handle.InventoryID).String(),
		"reason":       "outside_prefix",
		"scope_prefix": scope,
		"path":         path,
	})
}
