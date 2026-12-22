// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/storage"
)

// addTestCloudAccount stores account as it is through the store's add,
// which reports a conflict as storage.ErrCloudAccountConflict.
func addTestCloudAccount(ctx context.Context, store *Store, account storage.CloudAccountRecord) error {
	_, _, err := store.AddCloudAccount(ctx, func([]storage.CloudAccountRecord) (storage.CloudAccountRecord, bool, error) {
		return account, true, nil
	})

	return err
}

// errCloudAccountInUse is refuseCloudAccountInUse's refusal.
var errCloudAccountInUse = errors.New("cloud account in use")

// refuseCloudAccountInUse is a removal check that refuses a cloud account a
// Bucket belongs to, as the service's does.
func refuseCloudAccountInUse(account storage.CloudAccountRecord) error {
	if account.BucketCount > 0 {
		return errCloudAccountInUse
	}

	return nil
}
