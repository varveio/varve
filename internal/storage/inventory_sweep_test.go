// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/varveio/varve/internal/extid"
)

// oneInventoryStore has the one inventory record, or answers err.
type oneInventoryStore struct {
	InventoryReceiveStore
	record InventoryRecord
	err    error
}

func (store oneInventoryStore) GetInventoryRecord(context.Context, extid.Payload) (InventoryRecord, error) {
	return store.record, store.err
}

// TestWhichFilesASweepKeeps checks which inventories' files a sweep leaves: those
// of a commit that completed or can complete, and those of every listing the
// server made, whose files stay when it fails or is canceled.
func TestWhichFilesASweepKeeps(t *testing.T) {
	unread := errors.New("the record could not be read")
	for _, test := range []struct {
		name   string
		origin InventoryOrigin
		status InventoryStatus
		err    error
		keeps  bool
	}{
		{"not in the record", "", "", ErrInventoryNotFound, false},
		{"not read", "", "", unread, false},
		{"a commit that completed", OriginClient, InventoryCompleted, nil, true},
		{"a commit on its way", OriginImported, InventoryRunning, nil, true},
		{"a commit that is stopping", OriginClient, InventoryCanceling, nil, true},
		{"a commit that failed", OriginClient, InventoryFailed, nil, false},
		{"a commit that was canceled", OriginImported, InventoryCanceled, nil, false},
		{"a commit that was interrupted", OriginClient, InventoryInterrupted, nil, false},
		{"a listing of the server that failed", OriginServer, InventoryFailed, nil, true},
		{"a listing of the server that was canceled", OriginServer, InventoryCanceled, nil, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			receiver := InventoryReceiver{store: oneInventoryStore{record: InventoryRecord{Origin: test.origin, Status: test.status}, err: test.err}}
			keeps, err := receiver.recorded(t.Context(), extid.Payload{1})
			if keeps != test.keeps || (err != nil) != errors.Is(test.err, unread) {
				t.Errorf("recorded = %v, %v; want %v", keeps, err, test.keeps)
			}
		})
	}
}
