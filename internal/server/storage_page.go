// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// The contract's page size of a list: LimitParam.
const (
	defaultStorageLimit = 100
	maxStorageLimit     = 1000
)

func storagePageLimit(requested *int) (int, error) {
	if requested == nil {
		return defaultStorageLimit, nil
	}
	if *requested < 1 || *requested > maxStorageLimit {
		return 0, invalidMember("limit", fmt.Sprintf("is not from 1 to %d", maxStorageLimit))
	}

	return *requested, nil
}

// storageList is what a cursor of listStorage binds: the operation, the
// kind it is filtered to, "" for none, and the limit.
func storageList(kind apiv1.StorageKind, limit int) listRequest {
	return listRequest{Operation: "listStorage", Filter: string(kind), Limit: limit}
}

// The key of a storage in listStorage's order: a Filesystem without a slug
// is keyed by its ID after unnamedKey, every other storage by its slug after
// namedKey, so that the first come first, in ID order, and the rest in slug
// order. The ID's text sorts as its bytes do.
const (
	unnamedKey = "0:"
	namedKey   = "1:"
)

func storageKey(item apiv1.Storage) string {
	if item.Slug == nil {
		return unnamedKey + item.ID
	}

	return namedKey + *item.Slug
}

// issuedStorageKey reports whether key is one storageKey gives.
func issuedStorageKey(key string) bool {
	if id, ok := strings.CutPrefix(key, unnamedKey); ok {
		parsed, err := extid.ParseStorageID(id)
		return err == nil && parsed.Type == extid.Filesystem && parsed.String() == id
	}
	if slug, ok := strings.CutPrefix(key, namedKey); ok {
		return storage.ValidSlug(slug)
	}

	return false
}

// storagePage is the page of items, sorted by storageKey, after the key
// after, "" for the first page.
func storagePage(sorted []apiv1.Storage, kind apiv1.StorageKind, after string, limit int) apiv1.StoragePage {
	page := apiv1.StoragePage{Items: []apiv1.Storage{}, Total: int64(len(sorted))}
	for _, item := range sorted {
		if after != "" && storageKey(item) <= after {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = storageList(kind, limit).next(storageKey(page.Items[limit-1]))
			break
		}
		page.Items = append(page.Items, item)
	}

	return page
}
