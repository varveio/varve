// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
)

// GetPathRefreshGeneration returns the persisted publication generation for one path.
func (store *Store) GetPathRefreshGeneration(ctx context.Context, id extid.StorageID, path string) (int64, error) {
	queries := sqlcgen.New(store.db)
	storagePK, err := getStoragePK(ctx, queries, id)
	if err != nil {
		return 0, err
	}

	row, err := queries.GetRegisteredPath(ctx, sqlcgen.GetRegisteredPathParams{StoragePk: storagePK, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, storage.ErrPathRecordNotFound
	}
	if err != nil {
		return 0, classify(err)
	}

	return row.RefreshGeneration, nil
}

// refreshTargetTimes is a registered path's row with the clocks and the
// observation's coverage it holds.
func refreshTargetTimes(row sqlcgen.ListRefreshTargetPathsRow) (storage.RegisteredPathState, error) {
	state := storage.RegisteredPathState{Path: row.Path, Automatic: storage.RegistrationMethod(row.RegistrationMethod).Automatic()}
	var err error
	if state.ObservedAt, err = parseStoredTime(row.ObservedAt); err != nil {
		return storage.RegisteredPathState{}, fmt.Errorf("parse observation time: %w", err)
	}
	if state.RegisteredAt, err = time.Parse(time.RFC3339Nano, row.RegisteredAt); err != nil {
		return storage.RegisteredPathState{}, fmt.Errorf("parse registration time: %w", err)
	}
	if coverage, ok := row.Coverage.(string); ok {
		state.Coverage = observation.Coverage(coverage)
	}
	return state, nil
}

// parseStoredTime reads a nullable time column the driver returns as text.
func parseStoredTime(value any) (*time.Time, error) {
	var text string
	switch stored := value.(type) {
	case nil:
		return nil, nil
	case string:
		text = stored
	case []byte:
		text = string(stored)
	default:
		return nil, fmt.Errorf("unexpected time column type %T", value)
	}

	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

// attachedDataset returns the attached handle of resource id, as read in
// listingHome, while it names selected's dataset, and
// storage.ErrInventoryHandleChanged otherwise.
func attachedDataset(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, storagePK int64, selected storage.InventoryHandleRecord, listingHome string) (storage.InventoryHandleRecord, error) {
	row, err := queries.GetInventoryHandle(ctx, storagePK)
	if errors.Is(err, sql.ErrNoRows) {
		return storage.InventoryHandleRecord{}, storage.ErrInventoryHandleChanged
	}
	if err != nil {
		return storage.InventoryHandleRecord{}, classify(err)
	}
	current, err := inventoryHandleRecord(ctx, queries, row, id, listingHome)
	if err != nil {
		return storage.InventoryHandleRecord{}, err
	}

	if current.Location != selected.Location || current.ManifestSHA256 != selected.ManifestSHA256 || !bytes.Equal(inventoryIDBytes(current.InventoryID), inventoryIDBytes(selected.InventoryID)) {
		return storage.InventoryHandleRecord{}, storage.ErrInventoryHandleChanged
	}
	return current, nil
}

// inventoryRefreshTarget is the resource a refresh from its inventory is
// allocated for. It is refreshTarget's, except that a Filesystem binds by
// its current locator on this machine or another: the binding names the
// listing's source and opens no tree, and one on another machine is marked
// so (storage.RefreshBinding.OnAnotherMachine).
func inventoryRefreshTarget(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID) (storage.RefreshBinding, error) {
	if id.Type != extid.Filesystem {
		return refreshTarget(ctx, queries, id, false)
	}

	target, err := queries.GetFilesystemRefreshTarget(ctx, id.Payload[:])
	if err != nil {
		return storage.RefreshBinding{}, err
	}
	_, elsewhere := nullableString(target.Machine)
	if !elsewhere && target.Machine != nil {
		return storage.RefreshBinding{}, errors.New("database contains invalid filesystem machine")
	}
	binding, err := storage.NewFilesystemRefreshBinding(target.CurrentLocator)
	if elsewhere {
		binding = binding.OnAnotherMachine()
	}
	return binding, err
}

// refreshTarget is the resource a refresh that reads the storage is
// allocated for; a Filesystem on another machine fails with
// *storage.OtherMachineError, and a Bucket of a provider this binary does
// not know with storage.ProviderNotListable. A live read, which asks the
// provider, also refuses with it a Bucket that has a setting this binary
// does not know, which may change how the Bucket is to be read; a read of
// its inventory asks the provider nothing.
func refreshTarget(ctx context.Context, queries *sqlcgen.Queries, id extid.StorageID, live bool) (storage.RefreshBinding, error) {
	switch id.Type {
	case extid.Filesystem:
		target, err := queries.GetFilesystemRefreshTarget(ctx, id.Payload[:])
		if err != nil {
			return storage.RefreshBinding{}, err
		}
		if machine, ok := nullableString(target.Machine); ok {
			return storage.RefreshBinding{}, &storage.OtherMachineError{FilesystemID: id.Payload, Machine: machine}
		} else if target.Machine != nil {
			return storage.RefreshBinding{}, errors.New("database contains invalid filesystem machine")
		}
		binding, err := storage.NewFilesystemRefreshBinding(target.CurrentLocator)
		return binding, err
	case extid.Bucket:
		target, err := queries.GetBucketRefreshTarget(ctx, id.Payload[:])
		if err != nil {
			return storage.RefreshBinding{}, err
		}
		provider := storage.BucketProvider(target.Provider)
		if !provider.Known() {
			return storage.RefreshBinding{}, storage.ProviderNotListable(id, provider)
		}
		settings, err := decodeBucketSettings(provider, target.Namespace, target.BucketName, target.Settings)
		if err != nil {
			return storage.RefreshBinding{}, err
		}
		if settings.UnreadSettings && live {
			return storage.RefreshBinding{}, storage.ProviderNotListable(id, provider)
		}
		// Only an S3 Bucket is read with its region, endpoint, path style
		// and AWS profile: its own, else its cloud account's. A GCS
		// Bucket's region is its location, which prices it; listing it
		// needs none.
		bucket := storage.BucketRefreshBinding{Provider: provider, Name: target.BucketName}
		if protocol, _ := storage.ProtocolOf(provider); protocol.NamespaceInAddress {
			bucket.StorageAccount = target.Namespace
		}
		// The linked account's settings must read for S3 and GCS, though
		// only S3 uses them; an Azure container's are not read.
		var account cloudAccountSettings
		if provider != storage.BucketProviderAzure && target.CloudAccountSettings.Valid {
			account, _, err = decodeCloudAccountSettings(target.CloudAccountSettings.String)
			if err != nil {
				return storage.RefreshBinding{}, err
			}
		}
		if provider == storage.BucketProviderS3 {
			bucket.Region, bucket.EndpointURL, bucket.UsePathStyle = settings.Region, settings.EndpointURL, settings.UsePathStyle
			settings.CloudAccountAWSProfile = account.AWSProfile
			bucket.AWSProfile = settings.ReadProfile()
		}
		binding, err := storage.NewBucketRefreshBinding(bucket)
		return readAs(binding, settings), err
	default:
		return storage.RefreshBinding{}, sql.ErrNoRows
	}
}

// readAs is binding read as the Bucket's settings say: without
// credentials for a Bucket recorded as anonymous.
func readAs(binding storage.RefreshBinding, settings storage.BucketRecord) storage.RefreshBinding {
	if settings.Anonymous {
		return binding.Anonymously()
	}

	return binding
}
