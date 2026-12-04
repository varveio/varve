// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// listingFiles is the storage.ListingFilesRemover of the home: it removes
// what the built-in lister wrote in the home's inventories folder, by the
// lister's own names and without following a link (swathlist). Its home
// is the lister's root (listingRoot), so that a symbolic link in the
// home's own path does not refuse the removal.
type listingFiles struct {
	home Home
}

// listingRoot is home with every symbolic link in its path resolved, once,
// when the backend is composed: the one root from which the lister writes
// and listingFiles removes. Below it, both refuse a symbolic link. A home
// that cannot be resolved is its own root, as the lister opened it before.
func listingRoot(home Home) Home {
	resolved, err := resolveHomeDirectory(string(home))
	if err != nil {
		return home
	}
	return Home(resolved)
}

// RemoveListings removes what the lister wrote for each listing, and
// reports every failure.
func (files listingFiles) RemoveListings(ctx context.Context, listings []storage.ListingFiles) error {
	var errs []error
	for _, listing := range listings {
		inventoryFiles := swathlist.NewInventoryFiles(files.home.InventoriesDirectory(), listing.StorageID.String(), extid.NewInventoryID(listing.InventoryID).String())
		errs = append(errs, swathlist.RemoveInventoryFiles(ctx, inventoryFiles, listing.Attempts))
	}
	return errors.Join(errs...)
}

// RemoveStorageFolder removes the storage's folder of inventories when it
// holds nothing.
func (files listingFiles) RemoveStorageFolder(_ context.Context, storageID extid.StorageID) error {
	return swathlist.RemoveStorageFolder(files.home.InventoriesDirectory(), storageID.String())
}
