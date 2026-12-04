// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"math"
	"net/http"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

func liveReadParams(source *apiv1.Source, seconds *int) (bool, time.Duration, error) {
	if source != nil && !source.Valid() {
		return false, 0, invalidParameter("source", "source must be live or inventory")
	}
	live := source != nil && *source == apiv1.SourceLive
	if seconds == nil {
		return live, 0, nil
	}
	if !live || *seconds < 1 {
		return false, 0, invalidParameter("max_duration_seconds", "a positive max_duration_seconds needs source live")
	}

	return true, time.Duration(min(int64(*seconds), math.MaxInt64/int64(time.Second))) * time.Second, nil
}

// liveInventorySuggestion reads completed records directly. The inventory
// list operation can settle unfinished runs, which would write to the record.
func (ops *operations) liveInventorySuggestion(ctx context.Context, id extid.StorageID, live bool) string {
	if !live || id.Type != extid.Filesystem || ops.backend.Store == nil {
		return ""
	}
	filter := storage.InventoryFilter{Storage: &id, Status: storage.InventoryStatusSelection(storage.InventoryCompleted)}
	records, _, err := ops.backend.Store.ListInventoryRecords(ctx, filter, nil, 1)
	if err != nil || len(records) == 0 {
		return ""
	}

	return extid.NewInventoryID(records[0].ID).String()
}

func setLiveInventorySuggestion(w http.ResponseWriter, id string) {
	if id != "" {
		w.Header().Set("Varve-Suggested-Inventory", id)
	}
}
