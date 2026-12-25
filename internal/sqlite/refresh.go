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

// refreshTargetTimes is a registered path's row with the clocks, the
// observation's coverage, and the inventory its observation names.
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
	if row.VersionInventoryID != nil {
		raw, ok := row.VersionInventoryID.([]byte)
		if !ok || len(raw) != len(extid.Payload{}) {
			return storage.RegisteredPathState{}, errors.New("database contains an invalid version inventory id")
		}
		payload := extid.Payload(raw)
		state.InventoryID = &payload
	} else if len(row.ObservationInventoryID) > 0 {
		inventoryID, err := optionalInventoryID(row.ObservationInventoryID)
		if err != nil {
			return storage.RegisteredPathState{}, err
		}
		state.InventoryID = inventoryID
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
	_, elsewhere, err := otherMachineID(target.OtherMachineID)
	if err != nil {
		return storage.RefreshBinding{}, err
	}
	binding, err := storage.NewFilesystemRefreshBinding(target.CurrentLocator)
	if elsewhere {
		binding = binding.OnAnotherMachine()
	}
	return binding, err
}

// otherMachineID is the ID of the machine a Filesystem is on, and false for
// the record's own machine, which the query gives as NULL.
func otherMachineID(value any) (extid.Payload, bool, error) {
	if value == nil {
		return extid.Payload{}, false, nil
	}

	var id extid.Payload
	payload, ok := value.([]byte)
	if !ok || len(payload) != len(id) {
		return extid.Payload{}, false, errors.New("database contains invalid filesystem machine")
	}
	copy(id[:], payload)
	return id, true, nil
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
		machine, elsewhere, err := otherMachineID(target.OtherMachineID)
		if err != nil {
			return storage.RefreshBinding{}, err
		}
		if elsewhere {
			return storage.RefreshBinding{}, &storage.OtherMachineError{FilesystemID: id.Payload, MachineID: machine}
		}
		binding, err := storage.NewFilesystemRefreshBinding(target.CurrentLocator)
		return binding, err
	case extid.Bucket:
		target, err := queries.GetBucketRefreshTarget(ctx, id.Payload[:])
		if err != nil {
			return storage.RefreshBinding{}, err
		}
		provider := storage.BucketProvider(target.Provider)
		record := storage.BucketRecord{Provider: provider, Namespace: target.Namespace, Name: target.BucketName}
		decodeErr := storage.DecodeBucketSettings(&record, []byte(target.Settings))
		// A provider not known is refused as that, whatever its settings
		// hold.
		if err := record.CheckListable(id, live); err != nil {
			return storage.RefreshBinding{}, err
		}
		if decodeErr != nil {
			return storage.RefreshBinding{}, decodeErr
		}
		// The linked account's settings must read for S3 and GCS, though
		// only S3 uses them; an Azure container's are not read.
		if provider != storage.BucketProviderAzure && target.CloudAccountSettings.Valid {
			account, _, err := storage.DecodeCloudAccountSettings([]byte(target.CloudAccountSettings.String))
			if err != nil {
				return storage.RefreshBinding{}, err
			}
			record.CloudAccountAWSProfile = account.AWSProfile
		}
		return record.RefreshBinding()
	default:
		return storage.RefreshBinding{}, sql.ErrNoRows
	}
}
