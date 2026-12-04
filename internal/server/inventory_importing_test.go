// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

type inventoryPhaseBarrier struct {
	entered chan struct{}
	release func()
	wait    chan struct{}
}

func newInventoryPhaseBarrier() inventoryPhaseBarrier {
	wait := make(chan struct{})
	return inventoryPhaseBarrier{entered: make(chan struct{}), release: sync.OnceFunc(func() { close(wait) }), wait: wait}
}

func (barrier inventoryPhaseBarrier) hold() {
	close(barrier.entered)
	<-barrier.wait
}

func (barrier inventoryPhaseBarrier) await(ctx context.Context, t *testing.T, phase string) {
	t.Helper()
	select {
	case <-barrier.entered:
	case <-ctx.Done():
		t.Fatalf("worker did not reach %s: %v", phase, ctx.Err())
	}
}

type inventoryPhaseStore struct {
	*sqlite.Store
	starting inventoryPhaseBarrier
	settling inventoryPhaseBarrier
}

func (store inventoryPhaseStore) StartInventoryAttempt(ctx context.Context, id extid.Payload, attempt int64, at time.Time) (bool, error) {
	store.starting.hold()
	return store.Store.StartInventoryAttempt(ctx, id, attempt, at)
}

func (store inventoryPhaseStore) SettleListing(ctx context.Context, settlement storage.ListingSettlement, home string, plan storage.ListingFolderPlan) (bool, storage.SettledFolders, error) {
	store.settling.hold()
	return store.Store.SettleListing(ctx, settlement, home, plan)
}

type inventoryPhaseRunner struct {
	storage.ListingRunner
	*inventoryPhaseProcess
}

func (runner inventoryPhaseRunner) Hold(extid.StorageID, extid.Payload) (storage.ListingProcess, error) {
	return runner.inventoryPhaseProcess, nil
}

func (runner inventoryPhaseRunner) Progress(extid.StorageID, extid.Payload) *storage.InventoryProgress {
	phase := storage.InventoryProgressPublishing
	select {
	case <-runner.publishing.wait:
		phase = storage.InventoryProgressFinished
	default:
	}
	return &storage.InventoryProgress{Phase: phase, UpdatedAt: time.Now().UTC()}
}

type inventoryPhaseProcess struct {
	storage.ListingProcess
	publishing inventoryPhaseBarrier
	importing  inventoryPhaseBarrier
}

func (process *inventoryPhaseProcess) Run(context.Context, storage.ListingTarget, int64) error {
	process.publishing.hold()
	return nil
}

func (process *inventoryPhaseProcess) ReadListingWithImportStage(_ context.Context, _ storage.RefreshBinding, begin func()) (storage.ImportedListing, error) {
	begin()
	process.importing.hold()
	finished := time.Now().UTC()
	return storage.ImportedListing{
		OfStorage:         true,
		Whole:             true,
		Full:              true,
		ListingStartedAt:  &finished,
		ListingFinishedAt: &finished,
		ManifestSHA256:    "9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2",
	}, nil
}

func (*inventoryPhaseProcess) ReachedEnd() bool { return true }

func (*inventoryPhaseProcess) Outcome(int64) *storage.ListingOutcome {
	return &storage.ListingOutcome{}
}

func (*inventoryPhaseProcess) Release() error { return nil }

// TestInventoryDistinguishesStartingAndImporting reads the HTTP inventory
// while the worker is held at the start, publication, import and settlement.
func TestInventoryDistinguishesStartingAndImporting(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	record := newTestRecord(t)
	store := inventoryPhaseStore{Store: record.backend.Store, starting: newInventoryPhaseBarrier(), settling: newInventoryPhaseBarrier()}
	process := &inventoryPhaseProcess{publishing: newInventoryPhaseBarrier(), importing: newInventoryPhaseBarrier()}
	backend := record.backend
	backend.Home = t.TempDir()
	backend.Lister = storage.NewInventoryLister(store, backend.Service, inventoryPhaseRunner{inventoryPhaseProcess: process}, storage.OwnHome{}, false)
	defer func() {
		store.starting.release()
		process.publishing.release()
		process.importing.release()
		store.settling.release()
		closeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := backend.Lister.Close(closeCtx); err != nil {
			t.Error(err)
		}
	}()

	server := httptest.NewServer(responsecheck.Handler(t, NewHandler(backend)))
	defer server.Close()
	client, err := apiv1.NewClientWithResponses(server.URL + "/api/v1")
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.CreateInventoryWithResponse(ctx, record.id.String(), apiv1.CreateInventoryJSONRequestBody{})
	if err != nil {
		t.Fatal(err)
	}
	if created.JSON201 == nil {
		t.Fatalf("create inventory: %s", created.Body)
	}
	id := created.JSON201.Inventory.ID

	check := func(t *testing.T, inventory apiv1.Inventory, status apiv1.InventoryStatus, stage apiv1.InventoryStage) {
		t.Helper()
		if inventory.Status != status {
			t.Fatalf("inventory status = %s, want %s", inventory.Status, status)
		}
		if inventory.Stage == nil {
			if stage != "" {
				t.Fatalf("%s inventory stage = omitted, want %s", status, stage)
			}
		} else if *inventory.Stage != stage || stage == "" {
			t.Fatalf("%s inventory stage = %s, want %q (empty means omitted)", status, *inventory.Stage, stage)
		}
	}
	show := func(status apiv1.InventoryStatus, stage apiv1.InventoryStage) apiv1.Inventory {
		t.Helper()
		shown, err := client.GetInventoryWithResponse(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if shown.JSON200 == nil {
			t.Fatalf("show inventory: %s", shown.Body)
		}
		check(t, *shown.JSON200, status, stage)
		return *shown.JSON200
	}

	store.starting.await(ctx, t, "starting")
	show(apiv1.InventoryStatusPending, apiv1.InventoryStageStarting)
	store.starting.release()

	process.publishing.await(ctx, t, "publishing")
	publishing := show(apiv1.InventoryStatusRunning, "")
	if publishing.Progress == nil || publishing.Progress.Phase == nil || *publishing.Progress.Phase != apiv1.InventoryProgressPhasePublishing {
		t.Fatalf("running inventory progress = %+v, want publishing", publishing.Progress)
	}
	process.publishing.release()

	process.importing.await(ctx, t, "importing")
	show(apiv1.InventoryStatusRunning, apiv1.InventoryStageImporting)
	checkCancel := func(t *testing.T, changed bool, status apiv1.InventoryStatus, stage apiv1.InventoryStage) {
		t.Helper()
		stopped, err := client.CancelInventoryWithResponse(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if stopped.JSON200 == nil {
			t.Fatalf("cancel inventory: want HTTP 200 JSON, got %s: %s", stopped.Status(), stopped.Body)
		}
		var receipt struct {
			Inventory apiv1.Inventory
			Changed   *bool
		}
		if err := json.Unmarshal(stopped.Body, &receipt); err != nil || receipt.Changed == nil || *receipt.Changed != changed {
			t.Fatalf("cancel changed: want %t, got %s (decode: %v)", changed, stopped.Body, err)
		}
		check(t, receipt.Inventory, status, stage)
		if receipt.Inventory.CancelRequestedAt == nil {
			t.Fatal("cancel receipt lost cancel_requested_at")
		}
	}
	t.Run("requests stop", func(t *testing.T) {
		checkCancel(t, true, apiv1.InventoryStatusCancelling, apiv1.InventoryStageImporting)
	})
	t.Run("already stopping", func(t *testing.T) {
		checkCancel(t, false, apiv1.InventoryStatusCancelling, apiv1.InventoryStageImporting)
	})
	show(apiv1.InventoryStatusCancelling, apiv1.InventoryStageImporting)
	process.importing.release()

	store.settling.await(ctx, t, "settling")
	show(apiv1.InventoryStatusCancelling, apiv1.InventoryStageImporting)
	store.settling.release()
	if err := backend.Lister.Close(ctx); err != nil {
		t.Fatal(err)
	}
	show(apiv1.InventoryStatusCompleted, "")
	t.Run("already ended", func(t *testing.T) {
		checkCancel(t, false, apiv1.InventoryStatusCompleted, "")
	})
}
