// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// storedInventory is a managed inventory of status whose row holds a value
// in every column, as the record allows whatever the status.
func storedInventory(status storage.InventoryStatus) storage.InventoryRecord {
	at := time.Date(2026, 11, 24, 2, 58, 7, 114093220, time.UTC)
	later := at.Add(time.Minute)
	attempt := int64(2)
	count := int64(48210)
	size := int64(1318554959872)
	return storage.InventoryRecord{
		ID:                extid.Payload{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12},
		StorageID:         extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{12}}},
		Ownership:         storage.InventoryManaged,
		Origin:            storage.OriginServer,
		Status:            status,
		CreatedAt:         at,
		Attempt:           &attempt,
		AttemptStartedAt:  &at,
		FinishedAt:        &later,
		CancelRequestedAt: &later,
		Progress:          &storage.InventoryProgress{EntryCount: 31200, SizeBytes: &size, UpdatedAt: at},
		Result: &storage.InventoryResult{
			Coverage: storage.InventoryCoverageFull, FileCount: &count, SizeBytes: &size,
			ListingStartedAt: &at, ListingFinishedAt: later, ManifestSHA256: "9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2",
		},
		ListingError: &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}},
		UseError:     &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": "unreadable"}},
	}
}

// shown is which of the status-governed members an inventory shows.
type shown struct {
	attemptStarted, finished, progress, result, failure, useError bool
}

func shownOf(inventory apiv1.Inventory) shown {
	return shown{
		attemptStarted: inventory.AttemptStartedAt != nil,
		finished:       inventory.FinishedAt != nil,
		progress:       inventory.Progress != nil,
		result:         inventory.Result != nil,
		failure:        inventory.Error != nil,
		useError:       inventory.UseError != nil,
	}
}

func TestInventoryShowsWhatItsStatusAdmits(t *testing.T) {
	for status, want := range map[storage.InventoryStatus]shown{
		storage.InventoryPending:     {},
		storage.InventoryRunning:     {attemptStarted: true, progress: true},
		storage.InventoryCanceling:   {attemptStarted: true, progress: true},
		storage.InventoryCompleted:   {attemptStarted: true, finished: true, result: true, useError: true},
		storage.InventoryFailed:      {attemptStarted: true, finished: true, failure: true},
		storage.InventoryCanceled:    {attemptStarted: true, finished: true},
		storage.InventoryInterrupted: {attemptStarted: true, finished: true},
	} {
		inventory, err := inventoryWire(storedInventory(status), t.TempDir(), true)
		if err != nil {
			t.Fatalf("%s: %v", status, err)
		}
		if got := shownOf(inventory); got != want {
			t.Errorf("%s shows %+v, want %+v", status, got, want)
		}
		if inventory.Attempt == nil || *inventory.Attempt != 2 || inventory.CancelRequestedAt == nil {
			t.Errorf("%s: attempt %v, cancel_requested_at %v", status, inventory.Attempt, inventory.CancelRequestedAt)
		}
	}
}

func TestInventoryShowsRecordedErrors(t *testing.T) {
	for _, tc := range []struct{ reportFormat, reason, message string }{
		{"s3-inventory", "unknown", "the report could not be converted; the lister's log on the server's machine may say why"},
		{"s3-inventory", "network", "the listing could not reach storage over the network"},
		{"", "unknown", "the listing failed for an unknown reason"},
	} {
		record := storedInventory(storage.InventoryFailed)
		record.ReportFormat = tc.reportFormat
		record.ListingError.Details["reason"] = tc.reason
		failed, err := inventoryWire(record, "/home", true)
		if err != nil {
			t.Fatal(err)
		}
		if failed.Error.Code != apiv1.ErrorCodeLISTINGFAILED || failed.Error.Message != tc.message || failed.Error.Details["reason"] != tc.reason {
			t.Errorf("report %q, reason %q: error = %+v", tc.reportFormat, tc.reason, failed.Error)
		}
	}

	completed, err := inventoryWire(storedInventory(storage.InventoryCompleted), "/home", true)
	if err != nil {
		t.Fatal(err)
	}
	if completed.UseError.Code != apiv1.ErrorCodeINVENTORYNOTUSABLE || completed.UseError.Details["reason"] != "unreadable" {
		t.Errorf("use_error = %+v", completed.UseError)
	}

	inUse := storedInventory(storage.InventoryCompleted)
	inUse.InUse = true
	shownInUse, err := inventoryWire(inUse, "/home", true)
	if err != nil || shownInUse.UseError != nil {
		t.Errorf("in use: use_error %+v (%v)", shownInUse.UseError, err)
	}
}

func TestInventoryBucketAccessDenied(t *testing.T) {
	for _, tc := range []struct {
		name      string
		anonymous bool
		want      string
	}{
		{"signed", false, "access was denied or credentials were unavailable, so give the Varve server (or the command when no server is used) credentials that can list this bucket or list it anonymously if the bucket allows public listing."},
		{"anonymous", true, "anonymous listing was denied, so check that this bucket allows public listing."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := storedInventory(storage.InventoryFailed)
			record.ListingError.Details["reason"] = "access_denied"
			record.Anonymous = tc.anonymous
			inventory, err := inventoryWire(record, "/home", true)
			if err != nil {
				t.Fatal(err)
			}
			if got := inventory.Error.Message; got != tc.want {
				t.Errorf("message = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInventoryOriginFilesKeptAndRefreshable(t *testing.T) {
	prefix, location := "archive/", "s3://example-inventories/archive/2026-11-20/"
	folder := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{12}}}
	for _, tc := range []struct {
		name      string
		status    storage.InventoryStatus
		ownership storage.InventoryOwnership
		prefix    *string

		origin      storage.InventoryOrigin
		kept        apiv1.InventoryFilesKept
		refreshable bool
	}{
		{"listed by the server", storage.InventoryCompleted, storage.InventoryManaged, nil, "server", "in_record", true},
		{"still running", storage.InventoryRunning, storage.InventoryManaged, nil, "server", "in_record", false},
		{"failed", storage.InventoryFailed, storage.InventoryManaged, nil, "server", "in_record", false},
		{"of one folder, in the record", storage.InventoryCompleted, storage.InventoryManaged, &prefix, "server", "in_record", false},
		{"listed by a client", storage.InventoryCompleted, storage.InventoryReceived, nil, "client", "in_record", true},
		{"imported by a copy", storage.InventoryCompleted, storage.InventoryReceived, nil, "imported", "in_record", true},
		{"imported by a copy, of one folder", storage.InventoryCompleted, storage.InventoryReceived, &prefix, "imported", "in_record", false},
		{"imported", storage.InventoryCompleted, storage.InventoryExternal, nil, "imported", "in_place", false},
		{"imported, of one folder", storage.InventoryCompleted, storage.InventoryExternal, &prefix, "imported", "in_place", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := storedInventory(tc.status)
			record.StorageID = folder
			record.Ownership, record.Origin = tc.ownership, tc.origin
			record.ScopePrefix = tc.prefix
			record.Location = &location
			shown, err := inventoryWire(record, "/home", true)
			if err != nil {
				t.Fatal(err)
			}
			if shown.Origin != apiv1.InventoryOrigin(tc.origin) || shown.FilesKept != tc.kept || shown.Refreshable != tc.refreshable || shown.ImportedFrom != nil {
				t.Errorf("origin %q, files_kept %q, refreshable %t, imported_from %v, want %q, %q, %t, null",
					shown.Origin, shown.FilesKept, shown.Refreshable, shown.ImportedFrom, tc.origin, tc.kept, tc.refreshable)
			}
		})
	}
}

func TestInventoryOfAnExternalListingHasNoAttempt(t *testing.T) {
	record := storedInventory(storage.InventoryCompleted)
	record.Ownership, record.Origin = storage.InventoryExternal, storage.OriginImported
	location := "s3://example-inventories/archive/2026-11-20/"
	record.Location = &location

	inventory, err := inventoryWire(record, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if inventory.Attempt != nil || inventory.AttemptStartedAt != nil || *inventory.Location != location || inventory.Resumable {
		t.Errorf("inventory = %+v", inventory)
	}
	if inventory.Result.ManifestDigest != "sha256:9b2f6c1d7a40e8355f0c94d1b6a2e7738c5d0f1e4a69b3c27d8e5f60a1b4c9d2" {
		t.Errorf("manifest_digest = %s", inventory.Result.ManifestDigest)
	}
}

// A completed inventory whose listing records no length for a file it
// counts shows its result with a null size_bytes, not an internal error.
func TestCompletedInventoryWithoutALengthShowsANullSize(t *testing.T) {
	record := storedInventory(storage.InventoryCompleted)
	record.Result.SizeBytes = nil

	inventory, err := inventoryWire(record, "/home", true)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(inventory.Result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"size_bytes":null`) || !strings.Contains(string(body), `"file_count":48210`) {
		t.Fatalf("result = %s, want a file_count and a null size_bytes", body)
	}
}

func TestInterruptedInventoryIsResumableWhileItsFolderIsThere(t *testing.T) {
	home := t.TempDir()
	record := storedInventory(storage.InventoryInterrupted)
	inventory, err := inventoryWire(record, home, true)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(home, "inventories", record.StorageID.String(), extid.NewInventoryID(record.ID).String())
	if *inventory.Location != folder || inventory.Resumable {
		t.Fatalf("without its folder: location %s, resumable %v", *inventory.Location, inventory.Resumable)
	}

	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if inventory, err = inventoryWire(record, home, true); err != nil || !inventory.Resumable {
		t.Fatalf("with its folder: resumable %v (%v)", inventory.Resumable, err)
	}
	if inventory, err = inventoryWire(record, home, false); err != nil || inventory.Resumable {
		t.Fatalf("with its folder, as a read-only server shows it: resumable %v (%v)", inventory.Resumable, err)
	}
	record.ResumeReason = storage.InventoryResumeCheckpoint
	if inventory, err = inventoryWire(record, home, false); err != nil || inventory.Resumable {
		t.Fatalf("with a checkpoint, as a read-only server shows it: resumable %v (%v)", inventory.Resumable, err)
	}
	record.ResumeReason = ""
	record.Status = storage.InventoryFailed
	if inventory, err = inventoryWire(record, home, true); err != nil || inventory.Resumable {
		t.Fatalf("failed: resumable %v (%v)", inventory.Resumable, err)
	}
}

func TestInventoryThatLacksWhatItsStatusRequiresIsNotShown(t *testing.T) {
	noFinish := storedInventory(storage.InventoryCanceled)
	noFinish.FinishedAt = nil
	noResult := storedInventory(storage.InventoryCompleted)
	noResult.Result = nil
	noCount := storedInventory(storage.InventoryCompleted)
	noCount.Result.FileCount = nil
	noError := storedInventory(storage.InventoryFailed)
	noError.ListingError = nil
	unknownCode := storedInventory(storage.InventoryFailed)
	unknownCode.ListingError = &storage.InventoryError{Code: "the provider said: denied"}
	unknownStatus := storedInventory("importing")
	external := storedInventory(storage.InventoryCompleted)
	external.Ownership, external.Origin = storage.InventoryExternal, storage.OriginImported

	for name, record := range map[string]storage.InventoryRecord{
		"ended without a finish": noFinish, "completed without a result": noResult,
		"completed without a count": noCount, "failed without an error": noError,
		"an error of no known code": unknownCode, "an unknown status": unknownStatus,
		"external without a location": external,
	} {
		_, err := inventoryWire(record, "/home", true)
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal {
			t.Errorf("%s: %v, want INTERNAL", name, err)
		}
	}
}

// wantInternal asserts that record is not shown, as a row the contract
// cannot represent.
func wantInternal(t *testing.T, name string, record storage.InventoryRecord) {
	t.Helper()
	shown, err := inventoryWire(record, "/home", true)
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInternal {
		t.Errorf("%s: shown as %+v (%v), want INTERNAL", name, shown, err)
	}
}

func TestInventoryThatBreaksTheContractsRulesIsNotShown(t *testing.T) {
	location := "/listings/2026-11-20"
	external := func(status storage.InventoryStatus) storage.InventoryRecord {
		record := storedInventory(status)
		record.Ownership, record.Origin = storage.InventoryExternal, storage.OriginImported
		record.Location = &location
		return record
	}

	activeInUse := storedInventory(storage.InventoryRunning)
	activeInUse.InUse = true
	failedInUse := storedInventory(storage.InventoryFailed)
	failedInUse.InUse = true
	notHex := storedInventory(storage.InventoryCompleted)
	notHex.Result.ManifestSHA256 = strings.Repeat("z", 64)
	negative := storedInventory(storage.InventoryCompleted)
	minus := int64(-1)
	negative.Result.SizeBytes = &minus
	scoped := storedInventory(storage.InventoryCompleted)
	prefix := "archive/"
	scoped.ScopePrefix = &prefix
	anonymousFilesystem := storedInventory(storage.InventoryCompleted)
	anonymousFilesystem.StorageID = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{12}}}
	anonymousFilesystem.Anonymous = true
	anonymousExternal := external(storage.InventoryCompleted)
	anonymousExternal.Anonymous = true
	noAttempt := storedInventory(storage.InventoryRunning)
	noAttempt.Attempt = nil
	zeroAttempt := storedInventory(storage.InventoryRunning)
	zero := int64(0)
	zeroAttempt.Attempt = &zero

	for name, record := range map[string]storage.InventoryRecord{
		"an active inventory in use":          activeInUse,
		"a failed inventory in use":           failedInUse,
		"a digest that is not hex":            notHex,
		"a negative size":                     negative,
		"a listing of a prefix":               scoped,
		"an anonymous Filesystem":             anonymousFilesystem,
		"an anonymous external inventory":     anonymousExternal,
		"a managed inventory without attempt": noAttempt,
		"a managed inventory at attempt 0":    zeroAttempt,
	} {
		wantInternal(t, name, record)
	}
}

// A managed inventory's folder is the one its IDs name, whatever the row
// holds as its location.
func TestManagedInventoryIsWhereItsIDsSay(t *testing.T) {
	record := storedInventory(storage.InventoryCompleted)
	elsewhere := "/somewhere/else"
	record.Location = &elsewhere

	inventory, err := inventoryWire(record, "/home", true)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/home", "inventories", record.StorageID.String(), extid.NewInventoryID(record.ID).String()); *inventory.Location != want {
		t.Fatalf("location = %s, want %s", *inventory.Location, want)
	}
}

func TestInventoryErrorsShowOnlyTheContractsDetails(t *testing.T) {
	reasonOf := func(reason string) storage.InventoryRecord {
		record := storedInventory(storage.InventoryFailed)
		record.ListingError = &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": reason}}
		return record
	}
	extraKey := reasonOf("network")
	extraKey.ListingError.Details["provider_message"] = "AccessDenied: arn:aws:iam::123456789012"
	wrongSlot := storedInventory(storage.InventoryFailed)
	wrongSlot.ListingError = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": "unreadable"}}
	listingAsUse := storedInventory(storage.InventoryCompleted)
	listingAsUse.UseError = &storage.InventoryError{Code: "LISTING_FAILED", Details: map[string]any{"reason": "network"}}
	useReason := storedInventory(storage.InventoryCompleted)
	useReason.UseError = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": "denied by the provider"}}
	useOtherStorage := storedInventory(storage.InventoryCompleted)
	useOtherStorage.UseError = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": "unreadable", "storage_id": "bk_d6jc2u0fctc5g3p2m7hg"}}
	noReason := storedInventory(storage.InventoryFailed)
	noReason.ListingError = &storage.InventoryError{Code: "LISTING_FAILED"}

	for name, record := range map[string]storage.InventoryRecord{
		"a reason the contract does not have": reasonOf("the provider said: denied"),
		"a key the contract does not have":    extraKey,
		"a use error as the listing's error":  wrongSlot,
		"a listing error as the use error":    listingAsUse,
		"a use error of no known reason":      useReason,
		"a use error of another storage":      useOtherStorage,
		"a listing error without a reason":    noReason,
	} {
		wantInternal(t, name, record)
	}

	completed, err := inventoryWire(storedInventory(storage.InventoryCompleted), "/home", true)
	if err != nil {
		t.Fatal(err)
	}
	record := storedInventory(storage.InventoryCompleted)
	want := map[string]any{"storage_id": record.StorageID.String(), "inventory_id": extid.NewInventoryID(record.ID).String(), "reason": "unreadable"}
	if !reflect.DeepEqual(completed.UseError.Details, want) {
		t.Errorf("use_error.details = %v, want %v", completed.UseError.Details, want)
	}

	setting := reasonOf("configuration")
	setting.ListingError.Details["setting"] = "SETTING"
	failed, err := inventoryWire(setting, "/home", true)
	if err != nil {
		t.Fatal(err)
	}
	wantMessage := "SETTING is not set or does not give the listing what it needs, so set it for the Varve server (or for the command when no server is used)"
	if want := map[string]any{"reason": "configuration", "setting": "SETTING"}; !reflect.DeepEqual(failed.Error.Details, want) || failed.Error.Message != wantMessage {
		t.Errorf("error = %q with %v, want %q with %v", failed.Error.Message, failed.Error.Details, wantMessage, want)
	}
}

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

func (inventoryPhaseRunner) InventorySupervised(context.Context, extid.StorageID, extid.Payload) *bool {
	return nil
}

func (inventoryPhaseRunner) InventoryResumeReason(extid.StorageID, extid.Payload) storage.InventoryResumeReason {
	return ""
}

func (inventoryPhaseRunner) InventoryStoredBytes(context.Context, extid.StorageID, extid.Payload, string) *int64 {
	return nil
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

func (process *inventoryPhaseProcess) ReadListing(_ context.Context, _ storage.RefreshBinding, begin func()) (storage.ImportedListing, error) {
	if begin != nil {
		begin()
	}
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
	store := inventoryPhaseStore{Store: record.store, starting: newInventoryPhaseBarrier(), settling: newInventoryPhaseBarrier()}
	process := &inventoryPhaseProcess{publishing: newInventoryPhaseBarrier(), importing: newInventoryPhaseBarrier()}
	backend := record.backend
	backend.Home = t.TempDir()
	lister := storage.NewInventoryLister(store, backend.Service, nil, inventoryPhaseRunner{inventoryPhaseProcess: process}, storage.OwnHome{}, false)
	backend.Lister = lister
	defer func() {
		store.starting.release()
		process.publishing.release()
		process.importing.release()
		store.settling.release()
		closeCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := lister.Close(closeCtx); err != nil {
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
		shown, err := client.GetInventoryWithResponse(ctx, id, nil)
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
		checkCancel(t, true, apiv1.InventoryStatusCanceling, apiv1.InventoryStageImporting)
	})
	t.Run("already stopping", func(t *testing.T) {
		checkCancel(t, false, apiv1.InventoryStatusCanceling, apiv1.InventoryStageImporting)
	})
	show(apiv1.InventoryStatusCanceling, apiv1.InventoryStageImporting)
	process.importing.release()

	store.settling.await(ctx, t, "settling")
	show(apiv1.InventoryStatusCanceling, apiv1.InventoryStageImporting)
	store.settling.release()
	if err := lister.Close(ctx); err != nil {
		t.Fatal(err)
	}
	show(apiv1.InventoryStatusCompleted, "")
	t.Run("already ended", func(t *testing.T) {
		checkCancel(t, false, apiv1.InventoryStatusCompleted, "")
	})
}

// recordedUseError is the record, where the inventory of id holds a
// refusal to put it in use, as one that completed and was refused holds.
type recordedUseError struct {
	*sqlite.Store
	inventory storage.InventoryRecord
}

func (record recordedUseError) GetInventoryRecord(ctx context.Context, id extid.Payload) (storage.InventoryRecord, error) {
	if id == record.inventory.ID {
		return record.inventory, nil
	}
	return record.Store.GetInventoryRecord(ctx, id)
}

// TestGetInventoryTellsWhyItIsNotInUse answers getInventory of a completed
// inventory that was refused use, for each reason use_error can carry
// (ErrorCode.yaml, INVENTORY_NOT_USABLE), with the sentence for a person
// that ErrorBody requires beside the code and the reason.
func TestGetInventoryTellsWhyItIsNotInUse(t *testing.T) {
	for _, reason := range []string{
		"other_storage", "not_completed", "unreadable", "index_too_large",
		"not_one_filesystem", "settled_by_list", "use_not_finished", "volume_changed", "empty_listing", "empty_listing of system files",
	} {
		t.Run(reason, func(t *testing.T) {
			reason, systemFiles := strings.CutSuffix(reason, " of system files")
			record := newTestRecord(t)
			inventory := storedInventory(storage.InventoryCompleted)
			inventory.UseError = &storage.InventoryError{Code: "INVENTORY_NOT_USABLE", Details: map[string]any{"reason": reason}}
			if systemFiles {
				inventory.Result.FileCount = new(int64(2))
			} else if reason == "empty_listing" {
				inventory.Result.FileCount = new(int64(0))
			}
			record.backend.Store = recordedUseError{Store: record.store, inventory: inventory}
			record.backend.Home = t.TempDir()
			client := testLocalClient(t, responsecheck.Handler(t, NewHandler(record.backend)))

			answer, err := client.GetInventoryWithResponse(t.Context(), extid.NewInventoryID(inventory.ID).String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if answer.JSON200 == nil {
				t.Fatalf("getInventory = %d %s", answer.StatusCode(), answer.Body)
			}
			got := answer.JSON200.UseError
			if got == nil || got.Code != apiv1.ErrorCodeINVENTORYNOTUSABLE || got.Details["reason"] != reason {
				t.Fatalf("use_error = %+v, want INVENTORY_NOT_USABLE for %s", got, reason)
			}
			want := "the inventory could not be put in use"
			if reason == "empty_listing" {
				want = "it lists no files, and the inventory in use has some"
			}
			if systemFiles {
				want = "it lists no files of your own, and the inventory in use has some"
			}
			if got.Message != want {
				t.Errorf("use_error.message = %q, want %q", got.Message, want)
			}
		})
	}
}

func TestShowInventoryNoHomeWithoutListingHomeAndResolver(t *testing.T) {
	backend := Backend{
		NoHome: true,
		InventoryLocation: func(_ context.Context, record storage.InventoryRecord) (string, error) {
			return "gs://store/storages/" + record.StorageID.String() + "/" + extid.NewInventoryID(record.ID).String() + "/dataset/", nil
		},
	}

	completed := storedInventory(storage.InventoryCompleted)
	shown, err := backend.showInventory(completed)
	if err != nil {
		t.Fatalf("showInventory(NoHome, no ListingHome) = %v", err)
	}
	wantShown := shownFolder(completed.StorageID, completed.ID)
	if shown.Location == nil || *shown.Location != wantShown {
		t.Fatalf("location = %v, want %q", shown.Location, wantShown)
	}

	interrupted := storedInventory(storage.InventoryInterrupted)
	interrupted.ResumeReason = storage.InventoryResumeMissing
	shownInt, err := backend.showInventory(interrupted)
	if err != nil {
		t.Fatalf("showInventory(interrupted missing): %v", err)
	}
	if shownInt.Resumable {
		t.Fatalf("Resumable = true with missing resume reason, want false")
	}

	resolved, err := backend.resolveInventoryLocation(t.Context(), completed)
	if err != nil {
		t.Fatalf("resolveInventoryLocation: %v", err)
	}
	if !strings.HasPrefix(resolved, "gs://store/storages/") {
		t.Fatalf("resolved location = %q, want gs://store/storages/...", resolved)
	}
}
