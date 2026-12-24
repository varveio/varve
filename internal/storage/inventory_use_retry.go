// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
)

// RegisteredSinceReadError is a write transaction's refusal to read the
// listing inside it: Paths were registered since the read of the
// InventoryUse it puts in use captured its own.
type RegisteredSinceReadError struct {
	Paths []string
}

func (err *RegisteredSinceReadError) Error() string {
	return fmt.Sprintf("%d paths were registered since the inventory's read was prepared", len(err.Paths))
}

// useRetries is how many times RetryUse reads, outside the transaction,
// the paths registered since an inventory's read, and tries again.
const useRetries = 3

// RetryUse runs attempt, one write transaction that puts a copy of
// prepared in use, or none with prepared nil. While attempt rolls back
// with RegisteredSinceReadError, it reads those paths from the listing
// outside any transaction, adds them to the copy's read and tries again, at most
// useRetries times; after that the last try reads them inside its
// transaction (ReadMoreInTransaction). A read that fails is replayed in
// the next try (ReadMoreErr), so that the transaction refuses or records
// it as it would its own.
func RetryUse(ctx context.Context, prepared *InventoryUse, attempt func(use *InventoryUse) error) error {
	if prepared == nil {
		return attempt(nil)
	}

	use := *prepared
	for retries := 0; ; retries++ {
		err := attempt(&use)
		var since *RegisteredSinceReadError
		if !errors.As(err, &since) {
			return err
		}

		more, readErr := use.ReadMore(ctx, since.Paths)
		if readErr != nil {
			use.ReadMoreErr = readErr
			continue
		}
		use.Read = use.Read.WithPaths(since.Paths, more)
		use.ReadMoreInTransaction = retries+1 == useRetries
	}
}

// ReadRegistered is use's Read once the write transaction has read rows,
// the registered paths at or under Read.Path: with every path registered
// since Read captured its own read too, from the same listing, so that none
// is passed over. Those are named by a RegisteredSinceReadError, for
// RetryUse to read outside the transaction, unless ReadMoreInTransaction
// has them read here. Without ReadMore such a path is kept as it is.
func (use InventoryUse) ReadRegistered(ctx context.Context, rows []RegisteredPathState) (PathRead, error) {
	read := use.Read
	var since []string
	for _, row := range rows {
		if !read.Captured[row.Path] {
			since = append(since, row.Path)
		}
	}
	switch {
	case len(since) == 0:
		return read, nil
	case use.ReadMore == nil:
		read.KeepUncaptured = true
		return read, nil
	case !use.ReadMoreInTransaction:
		return PathRead{}, &RegisteredSinceReadError{Paths: since}
	}

	more, err := use.ReadMore(ctx, since)
	if err != nil {
		return PathRead{}, err
	}
	return read.WithPaths(since, more), nil
}
