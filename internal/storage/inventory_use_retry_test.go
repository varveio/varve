// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

// A read outside the transaction that fails is given to the next try, for
// the transaction to refuse or record, and the caller's use is unchanged.
func TestRetryUseReplaysAReadThatFailed(t *testing.T) {
	unreadable := errors.New("the listing is unreadable")
	prepared := storage.InventoryUse{ReadMore: func(context.Context, []string) (storage.PathRead, error) {
		return storage.PathRead{}, unreadable
	}}
	tries := 0
	err := storage.RetryUse(t.Context(), &prepared, func(use *storage.InventoryUse) error {
		tries++
		if use.ReadMoreErr != nil {
			return use.ReadMoreErr
		}
		return &storage.RegisteredSinceReadError{Paths: []string{"late"}}
	})
	if !errors.Is(err, unreadable) || tries != 2 || prepared.ReadMoreErr != nil {
		t.Fatalf("RetryUse = %v after %d tries, the caller's ReadMoreErr %v; want the read's error after 2, and nil", err, tries, prepared.ReadMoreErr)
	}
}

func TestReadRegistered(t *testing.T) {
	read := storage.PathRead{Captured: map[string]bool{"": true}}
	before, since := []storage.RegisteredPathState{{Path: ""}}, []storage.RegisteredPathState{{Path: ""}, {Path: "a"}}
	more := func(_ context.Context, paths []string) (storage.PathRead, error) {
		return storage.PathRead{Found: map[string]storage.ObservationRecord{paths[0]: {}}}, nil
	}

	got, err := storage.InventoryUse{Read: read, ReadMore: more}.ReadRegistered(t.Context(), before)
	if err != nil || got.KeepUncaptured || len(got.Captured) != 1 {
		t.Errorf("none registered since: %+v, %v", got, err)
	}
	if got, err = (storage.InventoryUse{Read: read}).ReadRegistered(t.Context(), since); err != nil || !got.KeepUncaptured {
		t.Errorf("no ReadMore: %+v, %v", got, err)
	}
	var named *storage.RegisteredSinceReadError
	_, err = storage.InventoryUse{Read: read, ReadMore: more}.ReadRegistered(t.Context(), since)
	if !errors.As(err, &named) || len(named.Paths) != 1 || named.Paths[0] != "a" {
		t.Errorf("outside the transaction: %v", err)
	}
	got, err = storage.InventoryUse{Read: read, ReadMore: more, ReadMoreInTransaction: true}.ReadRegistered(t.Context(), since)
	if _, found := got.Found["a"]; err != nil || !found || !got.Captured["a"] {
		t.Errorf("in the transaction: %+v, %v", got, err)
	}
}
