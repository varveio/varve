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

// TestWhichFilesASweepRemoves checks which inventories' files a sweep removes:
// only those of a commit to that storage that the record has as ended without
// completing. Those of the server's own listings stay when they fail.
func TestWhichFilesASweepRemoves(t *testing.T) {
	unread := errors.New("the record could not be read")
	for _, test := range []struct {
		name   string
		origin InventoryOrigin
		status InventoryStatus
		err    error
		want   bool
	}{
		{"not in the record", "", "", ErrInventoryNotFound, false},
		{"not read", "", "", unread, false},
		{"a commit that completed", OriginClient, InventoryCompleted, nil, false},
		{"a commit on its way", OriginImported, InventoryRunning, nil, false},
		{"a commit that is stopping", OriginClient, InventoryCanceling, nil, false},
		{"a commit that failed", OriginClient, InventoryFailed, nil, true},
		{"a commit that was canceled", OriginImported, InventoryCanceled, nil, true},
		{"a commit that was interrupted", OriginClient, InventoryInterrupted, nil, true},
		{"a listing of the server that failed", OriginServer, InventoryFailed, nil, false},
		{"a listing of the server that was canceled", OriginServer, InventoryCanceled, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			storage := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
			record := InventoryRecord{StorageID: storage, Origin: test.origin, Status: test.status}
			receiver := InventoryReceiver{store: oneInventoryStore{record: record, err: test.err}}
			given, known, err := receiver.givenUp(t.Context(), storage, extid.Payload{1})
			if given != test.want || known != (test.err == nil) || (err != nil) != errors.Is(test.err, unread) {
				t.Errorf("givenUp = %v, %v, %v; want %v", given, known, err, test.want)
			}
			another := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
			if given, _, _ := receiver.givenUp(t.Context(), another, extid.Payload{1}); given {
				t.Error("givenUp = true for the folder of another storage")
			}
		})
	}
}
