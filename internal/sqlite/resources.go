// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// ListResources reads every Filesystem and Bucket with its root's
// description and tags, in one snapshot. The order is not defined.
func (store *Store) ListResources(ctx context.Context) ([]storage.Resource, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	resources, err := listResources(ctx, queries)
	if err != nil {
		return nil, err
	}
	if err := addRoots(ctx, queries, resources); err != nil {
		return nil, err
	}

	for _, resource := range resources {
		if err := store.addInventoryHandle(ctx, queries, resource); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, classify(err)
	}
	result := make([]storage.Resource, 0, len(resources))
	for _, resource := range resources {
		result = append(result, *resource)
	}

	return result, nil
}

// GetResource reads one Filesystem or Bucket with its root's description
// and tags, in one snapshot. One the record does not hold is
// storage.ErrFilesystemNotFound or storage.ErrBucketNotFound.
func (store *Store) GetResource(ctx context.Context, id extid.StorageID) (storage.Resource, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return storage.Resource{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	resource, err := getResource(ctx, queries, id)
	if err != nil {
		return storage.Resource{}, err
	}
	if err := addRoot(ctx, queries, id, &resource); err != nil {
		return storage.Resource{}, err
	}

	if err := store.addInventoryHandle(ctx, queries, &resource); err != nil {
		return storage.Resource{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.Resource{}, classify(err)
	}

	return resource, nil
}

// addInventoryHandle reads the selected listing in the resource's transaction.
func (store *Store) addInventoryHandle(ctx context.Context, queries *sqlcgen.Queries, resource *storage.Resource) error {
	var selected *extid.Payload
	if resource.Filesystem != nil {
		selected = resource.Filesystem.InventoryID
	} else {
		selected = resource.Bucket.InventoryID
	}
	if selected == nil {
		return nil
	}

	id := resource.ID()
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return err
	}
	row, err := queries.GetInventoryHandle(ctx, storagePK)
	if err != nil {
		return classify(err)
	}
	// A store opened directly can read resource metadata without a listing home.
	if row.Managed && store.listingHome == "" {
		return nil
	}

	handle, err := inventoryHandleRecord(ctx, queries, row, id, store.listingHome)
	if err != nil {
		return err
	}

	resource.InventoryHandle = &handle
	return nil
}

// listResources reads every Filesystem and Bucket, keyed by ID.
func listResources(ctx context.Context, queries *sqlcgen.Queries) (map[extid.StorageID]*storage.Resource, error) {
	resources := map[extid.StorageID]*storage.Resource{}

	filesystems, err := queries.ListFilesystems(ctx)
	if err != nil {
		return nil, classify(err)
	}
	for _, row := range filesystems {
		record, err := filesystemRecord(filesystemRow(row))
		if err != nil {
			return nil, err
		}
		resource := &storage.Resource{Filesystem: &record, Tags: map[string]string{}}
		resources[resource.ID()] = resource
	}

	buckets, err := queries.ListBuckets(ctx)
	if err != nil {
		return nil, classify(err)
	}
	for _, row := range buckets {
		record, err := bucketRecord(bucketRow(row))
		if err != nil {
			return nil, err
		}
		resource := &storage.Resource{Bucket: &record, Tags: map[string]string{}}
		resources[resource.ID()] = resource
	}

	return resources, nil
}

// addRoots adds each resource's root description and tags.
func addRoots(ctx context.Context, queries *sqlcgen.Queries, resources map[extid.StorageID]*storage.Resource) error {
	roots, err := queries.ListStorageRoots(ctx)
	if err != nil {
		return classify(err)
	}
	for _, row := range roots {
		resource, err := resourceOf(resources, row.ResourceKind, row.StorageID)
		if err != nil {
			return err
		}
		if err := setRoot(resource, row.Description, row.UpdatedAt); err != nil {
			return err
		}
	}

	tags, err := queries.ListStorageRootTags(ctx)
	if err != nil {
		return classify(err)
	}
	for _, row := range tags {
		resource, err := resourceOf(resources, row.ResourceKind, row.StorageID)
		if err != nil {
			return err
		}
		resource.Tags[row.Key] = row.Value
	}

	return nil
}

func resourceOf(resources map[extid.StorageID]*storage.Resource, kind string, payload []byte) (*storage.Resource, error) {
	id, err := storageID(kind, payload)
	if err != nil {
		return nil, err
	}
	resource, ok := resources[id]
	if !ok {
		return nil, fmt.Errorf("database holds a root of %s without its storage", id)
	}

	return resource, nil
}

func getResource(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (storage.Resource, error) {
	switch id.Type {
	case extid.Filesystem:
		row, err := queries.GetFilesystemByID(ctx, id.Payload[:])
		if err != nil {
			return storage.Resource{}, recordError(err)
		}
		record, err := filesystemRecord(filesystemRow(row))
		if err != nil {
			return storage.Resource{}, err
		}
		return storage.Resource{Filesystem: &record, Tags: map[string]string{}}, nil
	case extid.Bucket:
		row, err := queries.GetBucketByID(ctx, id.Payload[:])
		if err != nil {
			return storage.Resource{}, bucketRecordError(err)
		}
		record, err := bucketRecord(bucketRow(row))
		if err != nil {
			return storage.Resource{}, err
		}
		return storage.Resource{Bucket: &record, Tags: map[string]string{}}, nil
	default:
		return storage.Resource{}, storage.ErrStorageNotFound
	}
}

// addRoot adds one resource's root description and tags.
func addRoot(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, resource *storage.Resource) error {
	kind := resourceKind(id)
	root, err := queries.GetStorageRoot(ctx, sqlcgen.GetStorageRootParams{ResourceKind: kind, StorageID: id.Payload[:]})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return classify(err)
	}
	if err := setRoot(resource, root.Description, root.UpdatedAt); err != nil {
		return err
	}

	tags, err := queries.ListStorageRootTagsOf(ctx, sqlcgen.ListStorageRootTagsOfParams{ResourceKind: kind, StorageID: id.Payload[:]})
	if err != nil {
		return classify(err)
	}
	for _, row := range tags {
		resource.Tags[row.Key] = row.Value
	}

	return nil
}

func setRoot(resource *storage.Resource, description any, updatedAt string) error {
	if value, ok := nullableString(description); ok {
		resource.Description = &value
	}
	at, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return fmt.Errorf("parse root update time: %w", err)
	}
	resource.RootUpdatedAt = at

	return nil
}

// UpdateStorage finds the Filesystem or Bucket ref names and applies change
// to it in one write transaction: the storage, the cloud account change
// reads and every write are of one snapshot. It writes only what differs,
// with the time now, and nothing when nothing does; a refusal writes
// nothing. A new slug rewrites varve.storage_slug on the folders that carry
// the storage's varve.storage_id. It answers the storage read back in the
// same transaction.
func (store *Store) UpdateStorage(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange) (storage.Resource, error) {
	return store.UpdateStorageSelecting(ctx, ref, now, change, nil)
}

// UpdateStorageSelecting is UpdateStorage that also changes the inventory
// in use in the same transaction, after the storage's own members: selection
// puts its prepared inventory in use (UseInventory), or with a nil Use
// takes the one in use out of use (ClearInventory); nil leaves it. A
// use is tried again as retryUse says.
func (store *Store) UpdateStorageSelecting(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange, selection *storage.InventorySelection) (storage.Resource, error) {
	return store.updateStorageWithSelection(ctx, ref, now, change, selection, nil)
}

// UpdateStorageWithAzurePricing writes the named container's patch and
// propagates its pricing within the same transaction.
func (store *Store) UpdateStorageWithAzurePricing(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange, selection *storage.InventorySelection, copyPricing storage.AzurePricingChange) (storage.Resource, error) {
	return store.updateStorageWithSelection(ctx, ref, now, change, selection, copyPricing)
}

func (store *Store) updateStorageWithSelection(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange, selection *storage.InventorySelection, copyPricing storage.AzurePricingChange) (storage.Resource, error) {
	var prepared *storage.InventoryUse
	if selection != nil {
		prepared = selection.Use
	}

	var updated storage.Resource
	err := retryUse(ctx, prepared, func(use *storage.InventoryUse) error {
		selecting := selection
		if use != nil {
			selecting = &storage.InventorySelection{Use: use, Kept: selection.Kept}
		}
		var err error
		updated, err = store.updateStorageTransaction(ctx, ref, now, change, selecting, copyPricing)
		return err
	})
	return updated, err
}

func (store *Store) updateStorageTransaction(ctx context.Context, ref storage.StorageRef, now time.Time, change storage.StorageChange, selection *storage.InventorySelection, copyPricing storage.AzurePricingChange) (storage.Resource, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return storage.Resource{}, classify(err)
	}
	defer func() { _ = tx.Rollback() }()

	queries := sqlcgen.New(tx)
	id, err := resolveStorageRef(ctx, queries, ref)
	if err != nil {
		return storage.Resource{}, err
	}
	current, err := readResource(ctx, queries, id)
	if err != nil {
		return storage.Resource{}, err
	}
	// A second read shares no pointer, slice or map with current.
	proposed, err := readResource(ctx, queries, id)
	if err != nil {
		return storage.Resource{}, err
	}

	changed, err := change(proposed, recordLookup(ctx, queries))
	if err != nil {
		return storage.Resource{}, err
	}
	if err := writeStorageChange(ctx, queries, current, changed, formatTime(now)); err != nil {
		return storage.Resource{}, err
	}
	if copyPricing != nil {
		if err := writeAzureAccountPricing(ctx, queries, *changed.Bucket, formatTime(now), copyPricing); err != nil {
			return storage.Resource{}, err
		}
	}
	if err := writeSelection(ctx, queries, id, selection, now); err != nil {
		return storage.Resource{}, err
	}

	updated, err := readResource(ctx, queries, id)
	if err != nil {
		return storage.Resource{}, err
	}
	if err := store.addInventoryHandle(ctx, queries, &updated); err != nil {
		return storage.Resource{}, err
	}

	if err := tx.Commit(); err != nil {
		return storage.Resource{}, classify(err)
	}

	return updated, nil
}

// writeAzureAccountPricing updates the other containers of the account
// through the binding writer used for the named container.
func writeAzureAccountPricing(ctx context.Context, queries *sqlcgen.Queries, named storage.BucketRecord, stamp string, copyPricing storage.AzurePricingChange) error {
	ids, err := queries.ListSiblingBucketIDs(ctx, sqlcgen.ListSiblingBucketIDsParams{
		Provider:  string(named.Provider),
		Namespace: named.Namespace,
		StorageID: named.ID[:],
	})
	if err != nil {
		return classify(err)
	}

	for _, id := range ids {
		row, err := queries.GetBucketByID(ctx, id)
		if err != nil {
			return bucketRecordError(err)
		}
		sibling, err := bucketRecord(bucketRow(row))
		if err != nil {
			return err
		}
		changed, err := copyPricing(named, sibling)
		if err != nil {
			return err
		}
		if storage.SameBucketSettings(sibling, changed) {
			continue
		}
		if err := changeBucketBinding(ctx, queries, changed, stamp); err != nil {
			return err
		}
	}

	return nil
}

// writeSelection changes the storage id's inventory in use as selection
// says, inside the caller's transaction. A use prepared for another
// storage than the one the update found is refused.
func writeSelection(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, selection *storage.InventorySelection, now time.Time) error {
	switch {
	case selection == nil:
		return nil
	case selection.Kept != nil:
		return checkKept(ctx, queries, id, *selection.Kept)
	case selection.Use == nil:
		_, err := ClearInventory(ctx, queries, id)
		return err
	case selection.Use.StorageID != id:
		return storage.InventoryNotUsable(id, selection.Use.InventoryID, storage.UseRefusedOtherStorage, nil)
	}

	_, err := UseInventory(ctx, queries, *selection.Use, now)
	return err
}

// checkKept checks, inside the caller's transaction, that the inventory a
// patch found in use is there, can be the storage id's, and is still in
// use: storage.ErrInventoryNotFound, INVENTORY_NOT_USABLE or
// storage.ErrSelectionChanged otherwise.
func checkKept(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, kept extid.Payload) error {
	inventory, err := usableInventory(ctx, queries, kept)
	if err != nil {
		return err
	}
	if err := storage.CheckUsable(id, inventory.Record); err != nil {
		return err
	}
	if !inventory.Record.InUse {
		return storage.ErrSelectionChanged
	}
	return nil
}

// recordLookup reads the record in the snapshot of the transaction queries
// is bound to.
func recordLookup(ctx context.Context, queries *sqlcgen.Queries) storage.RecordLookup {
	return storage.RecordLookup{
		CloudAccount: func(account extid.Payload) (storage.CloudAccountRecord, error) {
			row, err := queries.GetCloudAccountByID(ctx, account[:])
			if err != nil {
				return storage.CloudAccountRecord{}, cloudAccountError(err)
			}
			return cloudAccountRecord(row.CloudAccount, row.BucketCount)
		},
		Filesystem: func(id extid.Payload) (storage.FilesystemRecord, error) {
			return filesystemByID(ctx, queries, id)
		},
		FilesystemAt: func(locator string) (storage.FilesystemRecord, bool, error) {
			found, ok, err := filesystemAtPlace(ctx, queries, locator)
			if err != nil || !ok {
				return storage.FilesystemRecord{}, false, err
			}
			return *found.Filesystem, true, nil
		},
		FilesystemLocators: func() ([]string, error) {
			locators, err := queries.ListFilesystemLocators(ctx)
			return locators, classify(err)
		},
	}
}

// resolveStorageRef is the ID of the storage ref names. A slug that names
// a machine, or nothing, is storage.ErrStorageNotFound.
func resolveStorageRef(ctx context.Context, queries *sqlcgen.Queries, ref storage.StorageRef) (extid.StorageID, error) {
	if ref.ID != nil {
		return *ref.ID, nil
	}

	row, err := queries.GetStorageResourceBySlug(ctx, ref.Slug)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.ResourceKind == "machine" {
		return extid.StorageID{}, storage.ErrStorageNotFound
	}
	if err != nil {
		return extid.StorageID{}, classify(err)
	}

	return storageID(row.ResourceKind, row.StorageID)
}

// readResource reads one Filesystem or Bucket with its root.
func readResource(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (storage.Resource, error) {
	resource, err := getResource(ctx, queries, id)
	if err != nil {
		return storage.Resource{}, err
	}
	if err := addRoot(ctx, queries, id, &resource); err != nil {
		return storage.Resource{}, err
	}

	return resource, nil
}

// writeStorageChange writes what differs between current and changed: the
// slug, with the own folders that carry it; the live-listing and
// inventory-retention settings; a Filesystem's place and that it requires
// its marker; a Bucket's settings and cloud account; and the root's
// description and tags. Which storage it is, and a Filesystem's machine,
// never change here.
func writeStorageChange(ctx context.Context, queries *sqlcgen.Queries, current, changed storage.Resource, stamp string) error {
	if err := checkStorageIdentity(current, changed); err != nil {
		return err
	}

	id := current.ID()
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return err
	}

	oldSlug, _ := current.Slug()
	newSlug, _ := changed.Slug()
	if newSlug != oldSlug {
		if err := renameStorage(ctx, queries, id, newSlug, stamp); err != nil {
			return err
		}
	}
	if changed.LiveListing() != current.LiveListing() {
		err := queries.SetStorageLiveListing(ctx, sqlcgen.SetStorageLiveListingParams{
			LiveListing:  sqliteBool(changed.LiveListing()),
			UpdatedAt:    stamp,
			ResourceKind: resourceKind(id),
			StorageID:    id.Payload[:],
		})
		if err != nil {
			return classify(err)
		}
	}
	if changed.InventoryRetention() != current.InventoryRetention() {
		err := queries.SetStorageInventoryRetention(ctx, sqlcgen.SetStorageInventoryRetentionParams{
			InventoryRetention: string(changed.InventoryRetention()),
			UpdatedAt:          stamp,
			ResourceKind:       resourceKind(id),
			StorageID:          id.Payload[:],
		})
		if err != nil {
			return classify(err)
		}
	}
	if current.Filesystem != nil && !sameFilesystemPlace(*current.Filesystem, *changed.Filesystem) {
		if err := setFilesystemPlace(ctx, queries, *current.Filesystem, *changed.Filesystem, stamp); err != nil {
			return err
		}
	}
	if current.Bucket != nil && !storage.SameBucketSettings(*current.Bucket, *changed.Bucket) {
		if err := changeBucketBinding(ctx, queries, *changed.Bucket, stamp); err != nil {
			return err
		}
	}

	return writeStorageRoot(ctx, queries, storagePK, current, changed, stamp)
}

// checkStorageIdentity refuses a change of what says which storage this is:
// its ID and kind, a Bucket's provider, namespace, name and endpoint, and a
// Filesystem's machine. A Filesystem that requires its marker keeps
// requiring it.
func checkStorageIdentity(current, changed storage.Resource) error {
	if (changed.Filesystem == nil) != (current.Filesystem == nil) || changed.ID() != current.ID() {
		return errors.New("update storage: a storage's ID and kind do not change")
	}
	if current.Bucket != nil {
		left, right := *current.Bucket, *changed.Bucket
		if left.Provider != right.Provider || left.Namespace != right.Namespace || left.Name != right.Name || !equalString(left.EndpointURL, right.EndpointURL) {
			return errors.New("update storage: a bucket's identity and endpoint do not change")
		}
		return nil
	}

	left, right := *current.Filesystem, *changed.Filesystem
	if left.Machine.ID != right.Machine.ID || left.OnRecordMachine != right.OnRecordMachine {
		return errors.New("update storage: a filesystem's machine does not change")
	}
	if left.MarkerExpected && !right.MarkerExpected {
		return errors.New("update storage: a filesystem that requires its marker keeps requiring it")
	}

	return nil
}

// sameFilesystemPlace reports whether two states of one Filesystem have the
// same place, boot volume group and marker requirement.
func sameFilesystemPlace(left, right storage.FilesystemRecord) bool {
	return left.CurrentLocator == right.CurrentLocator &&
		left.DeclaredLocator == right.DeclaredLocator &&
		left.MarkerExpected == right.MarkerExpected &&
		reflect.DeepEqual(left.BootVolumeGroup, right.BootVolumeGroup)
}

// setFilesystemPlace writes a Filesystem's place, boot volume group and
// marker requirement, only while it is still at the place current read.
func setFilesystemPlace(ctx context.Context, queries *sqlcgen.Queries, current, changed storage.FilesystemRecord, stamp string) error {
	group, err := encodeBootVolumeGroup(changed.BootVolumeGroup)
	if err != nil {
		return err
	}
	written, err := queries.SetFilesystemPlace(ctx, sqlcgen.SetFilesystemPlaceParams{
		DeclaredLocator: changed.DeclaredLocator,
		CurrentLocator:  changed.CurrentLocator,
		MarkerExpected:  sqliteBool(changed.MarkerExpected),
		BootVolumeGroup: group,
		UpdatedAt:       stamp,
		StorageID:       changed.ID[:],
		PreviousLocator: current.CurrentLocator,
	})
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return errors.New("update storage: the filesystem is not at the place the transaction read")
	}

	return nil
}

// renameStorage gives the storage id its new slug and writes
// varve.storage_slug on every folder that carries its varve.storage_id,
// moving those folders' updated_at, so that no reader sees the old slug
// beside the new. A Filesystem given its first slug gets the tag there. A slug another resource has is a
// *storage.SlugConflictError.
func renameStorage(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, slug, stamp string) error {
	if conflict, ok := slugConflict(ctx, queries, slug); ok {
		return conflict
	}
	written, err := queries.RenameStorage(ctx, sqlcgen.RenameStorageParams{
		Slug:         slug,
		UpdatedAt:    stamp,
		ResourceKind: resourceKind(id),
		StorageID:    id.Payload[:],
	})
	if err != nil {
		return nameConflict(ctx, queries, slug, err)
	}
	if written != 1 {
		return storage.ErrStorageNotFound
	}

	owner := id.String()
	if err := queries.TouchStorageSlugTagPaths(ctx, sqlcgen.TouchStorageSlugTagPathsParams{UpdatedAt: stamp, StorageID: owner, NewSlug: slug}); err != nil {
		return classify(err)
	}

	return classify(queries.RewriteStorageSlugTags(ctx, sqlcgen.RewriteStorageSlugTagsParams{NewSlug: slug, StorageID: owner}))
}

// writeStorageRoot writes the root's description and tags where they
// differ, moving the root's updated_at once.
func writeStorageRoot(ctx context.Context, queries *sqlcgen.Queries, storagePK int64, current, changed storage.Resource, stamp string) error {
	sameDescription := equalString(current.Description, changed.Description)
	if sameDescription && maps.Equal(current.Tags, changed.Tags) {
		return nil
	}

	var description any
	if changed.Description != nil {
		description = *changed.Description
	}
	written, err := queries.SetStorageRoot(ctx, sqlcgen.SetStorageRootParams{Description: description, UpdatedAt: stamp, StoragePk: storagePK})
	if err != nil {
		return classify(err)
	}
	if written != 1 {
		return errors.New("update storage: the storage has no root")
	}

	for _, key := range slices.Sorted(maps.Keys(current.Tags)) {
		if _, kept := changed.Tags[key]; kept {
			continue
		}
		if err := queries.DeleteStorageRootTag(ctx, sqlcgen.DeleteStorageRootTagParams{StoragePk: storagePK, Key: key}); err != nil {
			return classify(err)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(changed.Tags)) {
		if value, recorded := current.Tags[key]; recorded && value == changed.Tags[key] {
			continue
		}
		if err := queries.SetStorageRootTag(ctx, sqlcgen.SetStorageRootTagParams{StoragePk: storagePK, Key: key, Value: changed.Tags[key]}); err != nil {
			return classify(err)
		}
	}

	return nil
}
