// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/sqlite/sqlcgen"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

func batchItem(path string, tags map[string]string) storage.PathBatchItem {
	item := storage.PathBatchItem{Path: path}
	if tags != nil {
		item.Patch.Tags = map[string]*string{}
		for key, value := range tags {
			item.Patch.Tags[key] = &value
		}
	}

	return item
}

func requireStatuses(t *testing.T, outcomes []storage.PathBatchOutcome, want ...storage.PathBatchStatus) {
	t.Helper()
	got := make([]storage.PathBatchStatus, len(outcomes))
	for index, outcome := range outcomes {
		got[index] = outcome.Status
	}
	if !slices.Equal(got, want) {
		t.Fatalf("statuses = %v, want %v", got, want)
	}
}

func requireTag(t *testing.T, state storage.MetadataState, key, value, from string) {
	t.Helper()
	for _, tag := range state.Tags {
		if tag.Key == key && tag.Value == value && tag.Path == from {
			return
		}
	}
	t.Fatalf("tags = %+v, want %s=%s from %q", state.Tags, key, value, from)
}

func requireRegistered(t *testing.T, store *Store, id extid.StorageID, path string, want bool) {
	t.Helper()
	state, err := store.GetMetadataState(context.Background(), id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	if (state.Registration != nil) != want {
		t.Fatalf("%q registered = %v, want %v", path, state.Registration != nil, want)
	}
}

// injectInsertFailure makes the adapter fail while writing one path, after
// validation has accepted it.
func injectInsertFailure(t *testing.T, store *Store, path string) {
	t.Helper()
	_, err := store.db.Exec(`CREATE TRIGGER inject_insert_failure BEFORE INSERT ON paths WHEN NEW.path = '` + path + `' BEGIN SELECT RAISE(ABORT, 'injected failure at /private/path'); END`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationBatchAppliesItemsIndependently(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	description := "benchmark output"
	described := batchItem("runs/b", nil)
	described.Patch.Description = &description
	request := storage.PathBatch{Items: []storage.PathBatchItem{
		batchItem("runs/a", map[string]string{"project": "alpha"}),
		batchItem("runs/bad", map[string]string{" ": "x"}),
		described,
	}}

	first, err := service.ApplyPathBatch(ctx, id, request)
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, first, storage.PathBatchCreated, storage.PathBatchInvalid, storage.PathBatchCreated)
	var portable *apierr.Error
	if !errors.As(first[1].Err, &portable) || portable.Code() != apierr.CodeInvalidKey || first[1].State.Registration != nil {
		t.Fatalf("invalid item = %+v", first[1])
	}
	written := first[2]
	if !written.Write.Changed || written.State.Registration == nil || written.State.Registration.Description == nil || *written.State.Registration.Description != description || written.Err != nil {
		t.Fatalf("described item = %+v", written)
	}
	requireRegistered(t, store, id, "runs/bad", false)

	second, err := service.ApplyPathBatch(ctx, id, request)
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, second, storage.PathBatchUnchanged, storage.PathBatchInvalid, storage.PathBatchUnchanged)
	if second[0].State.Registration == nil || second[0].Write.Changed {
		t.Fatalf("idempotent outcome = %+v", second[0])
	}

	request.Items[0] = batchItem("runs/a", map[string]string{"project": "beta"})
	third, err := service.ApplyPathBatch(ctx, id, request)
	if err != nil {
		t.Fatal(err)
	}
	if third[0].Status != storage.PathBatchUpdated {
		t.Fatalf("updated item = %+v", third[0])
	}
	requireTag(t, third[0].State, "project", "beta", "runs/a")
}

// TestNonAtomicBatchReceiptHasALaterInheritedTag registers a child and
// then tags its parent, each write in its own transaction: the child's
// receipt is its registration after the whole batch, with the parent's tag.
func TestNonAtomicBatchReceiptHasALaterInheritedTag(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	writes := []storage.RegistrationWrite{
		{Path: "atlas/runs/42"},
		{Path: "atlas", Input: storage.RegisterPathInput{Tags: map[string]string{"stage": "raw"}}},
	}

	results, err := store.ApplyRegistrations(ctx, id, writes, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Err != nil || !results[0].Created || results[0].State.RegistrationKey == 0 {
		t.Fatalf("results = %+v, want the child registered", results)
	}
	requireTag(t, results[0].State, "stage", "raw", "atlas")
}

func TestNonAtomicBatchReceiptFencesReplacement(t *testing.T) {
	registeredAt := time.Date(2026, 12, 2, 8, 1, 0, 0, time.UTC)
	t.Run("later", func(t *testing.T) {
		testBatchReceiptFencesReplacement(t, registeredAt, registeredAt.Add(time.Second))
	})
	// Two writers can sample one microsecond, the precision the record
	// keeps, before SQLite orders their writes.
	t.Run("same instant", func(t *testing.T) {
		testBatchReceiptFencesReplacement(t, registeredAt, registeredAt)
	})
}

// testBatchReceiptFencesReplacement commits a non-atomic batch at
// registeredAt, replaces its first path through another connection at
// replacementAt, and then reads the batch's receipts: the receipt is the
// committed registration, which a first observation cannot claim.
func testBatchReceiptFencesReplacement(t *testing.T, registeredAt, replacementAt time.Time) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "varve.db")
	batch, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = batch.Close() })
	id := testFilesystem(t, batch)
	other, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })

	const path = "atlas"
	writes := []storage.RegistrationWrite{{Path: path}, {Path: "atlas/runs"}}
	storagePK, err := getStoragePK(ctx, sqlcgen.New(batch.db), id)
	if err != nil {
		t.Fatal(err)
	}
	results := make([]storage.RegistrationWriteResult, len(writes))
	for index, write := range writes {
		result, err := batch.applyRegistration(ctx, id, storagePK, write, registeredAt)
		if err != nil || !result.Created {
			t.Fatalf("commit %q = %+v, %v, want created", write.Path, result, err)
		}
		results[index] = result
	}

	// Both writes have committed. Replace atlas through the other connection
	// before starting the receipt snapshot.
	original, err := other.UnregisterPath(ctx, storage.NamedStorage{ID: id}, path, true, func(storage.MetadataState) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if original.Registration == nil || !original.Registration.RegisteredAt.Equal(registeredAt) {
		t.Fatalf("unregistered atlas = %+v, want the committed batch registration", original.Registration)
	}
	input := storage.RegisterPathInput{Description: new("a replacement")}
	if created, err := other.RegisterPathWithMetadata(ctx, id, path, input, replacementAt); err != nil || !created {
		t.Fatalf("register replacement = %t, %v, want true, nil", created, err)
	}

	if err := batch.readBatchReceipts(ctx, id, writes, results); err != nil {
		t.Fatal(err)
	}
	receipt := results[0].State.Registration
	if receipt == nil {
		t.Fatal("atlas receipt has no registration")
	}
	if !receipt.RegisteredAt.Equal(registeredAt) || receipt.Description != nil {
		t.Fatalf("atlas receipt = %+v, want the committed batch registration", receipt)
	}
	if _, err := batch.ClaimFirstObservation(ctx, id, path, results[0].State.RegistrationKey); !errors.Is(err, storage.ErrRegistrationGone) {
		t.Fatalf("first observation claim for atlas receipt = %v, want ErrRegistrationGone", err)
	}
	replacement, err := other.GetRegisteredPath(ctx, id.Owner(), path)
	if err != nil {
		t.Fatal(err)
	}
	if !replacement.RegisteredAt.Equal(replacementAt) || replacement.Description == nil || *replacement.Description != "a replacement" || replacement.Observation != nil {
		t.Fatalf("atlas = %+v, want the second client's unobserved registration", replacement)
	}
}

func TestRegistrationBatchAtomicWritesNothingOnValidationFailure(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)

	outcomes, err := service.ApplyPathBatch(context.Background(), id, storage.PathBatch{
		Atomic: true,
		Items: []storage.PathBatchItem{
			batchItem("runs/a", nil),
			batchItem("runs/", nil),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, outcomes, storage.PathBatchSkipped, storage.PathBatchInvalid)
	var portable *apierr.Error
	if !errors.As(outcomes[1].Err, &portable) || portable.Code() != apierr.CodeInvalidPath || outcomes[0].State.Registration != nil {
		t.Fatalf("all-or-nothing validation = %+v", outcomes)
	}
	requireRegistered(t, store, id, "runs/a", false)
}

func TestRegistrationBatchAtomicRollsBackLateWriteFailure(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	injectInsertFailure(t, store, "runs/boom")

	outcomes, err := service.ApplyPathBatch(context.Background(), id, storage.PathBatch{
		Atomic: true,
		Items: []storage.PathBatchItem{
			batchItem("runs/a", map[string]string{"project": "alpha"}),
			batchItem("runs/boom", nil),
			batchItem("runs/c", nil),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, outcomes, storage.PathBatchSkipped, storage.PathBatchFailed, storage.PathBatchSkipped)
	if outcomes[1].Err == nil {
		t.Fatalf("attributed failure = %+v", outcomes[1])
	}
	requireRegistered(t, store, id, "runs/a", false)
	requireRegistered(t, store, id, "runs/c", false)
}

func TestRegistrationBatchIsolatesLateWriteFailureByDefault(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	injectInsertFailure(t, store, "runs/boom")

	outcomes, err := service.ApplyPathBatch(context.Background(), id, storage.PathBatch{Items: []storage.PathBatchItem{
		batchItem("runs/a", nil),
		batchItem("runs/boom", nil),
		batchItem("runs/c", nil),
	}})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, outcomes, storage.PathBatchCreated, storage.PathBatchFailed, storage.PathBatchCreated)
	requireRegistered(t, store, id, "runs/a", true)
	requireRegistered(t, store, id, "runs/c", true)
}

func TestRegistrationBatchDryRunReportsOutcomesWithoutWriting(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	if _, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{Items: []storage.PathBatchItem{
		batchItem("runs/same", map[string]string{"project": "alpha"}),
		batchItem("runs/changed", map[string]string{"project": "alpha"}),
	}}); err != nil {
		t.Fatal(err)
	}

	outcomes, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{
		DryRun: true,
		Items: []storage.PathBatchItem{
			batchItem("runs/new", nil),
			batchItem("runs/same", map[string]string{"project": "alpha"}),
			batchItem("runs/changed", map[string]string{"project": "beta"}),
			batchItem("runs/bad", map[string]string{"": "x"}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, outcomes, storage.PathBatchCreated, storage.PathBatchUnchanged, storage.PathBatchUpdated, storage.PathBatchInvalid)
	for _, outcome := range outcomes {
		if outcome.State.Registration != nil {
			t.Fatalf("dry-run state = %+v", outcome)
		}
	}
	requireRegistered(t, store, id, "runs/new", false)
	state, err := store.GetMetadataState(ctx, id.Owner(), "runs/changed")
	if err != nil {
		t.Fatal(err)
	}
	requireTag(t, state, "project", "alpha", "runs/changed")
}

func TestRegistrationBatchRejectsBatchLevelProblemsWithoutWriting(t *testing.T) {
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	tooMany := make([]storage.PathBatchItem, storage.MaxPathBatchItems+1)
	for index := range tooMany {
		tooMany[index] = batchItem(fmt.Sprintf("runs/%d", index), nil)
	}
	missing := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{9}}}

	for name, test := range map[string]struct {
		id    extid.StorageID
		items []storage.PathBatchItem
		code  apierr.Code
	}{
		"empty":     {id, nil, apierr.CodeInvalidRequest},
		"duplicate": {id, []storage.PathBatchItem{batchItem("runs/a", nil), batchItem("runs/b", nil), batchItem("runs/a", nil)}, apierr.CodeInvalidRequest},
		"too many":  {id, tooMany, apierr.CodeInvalidRequest},
		"unknown":   {missing, []storage.PathBatchItem{batchItem("runs/a", nil)}, apierr.CodeFilesystemNotFound},
	} {
		_, err := service.ApplyPathBatch(context.Background(), test.id, storage.PathBatch{Items: test.items})
		var portable *apierr.Error
		if !errors.As(err, &portable) || portable.Code() != test.code {
			t.Fatalf("%s error = %v, want %s", name, err, test.code)
		}
	}
	requireRegistered(t, store, id, "runs/a", false)
}

func TestRegistrationBatchDryRunMatchesApplyAtMergedAttributeLimit(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	// Each value is within the 4 KiB per-value limit; sixteen fit within the
	// 64 KiB merged limit and a seventeenth exceeds it.
	value := strings.Repeat("x", 4000)
	existing := map[string]storage.AttributeValue{}
	for index := range 16 {
		existing[fmt.Sprintf("k%02d", index)] = value
	}
	seeded, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{Items: []storage.PathBatchItem{{Path: "runs/full", Patch: storage.PathPatch{Attributes: existing}}}})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, seeded, storage.PathBatchCreated)
	extra := map[string]storage.AttributeValue{"overflow": value}
	items := []storage.PathBatchItem{batchItem("runs/other", nil), {Path: "runs/full", Patch: storage.PathPatch{Attributes: extra}}}

	planned, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{DryRun: true, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, planned, storage.PathBatchCreated, storage.PathBatchInvalid)
	plannedAll, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{DryRun: true, Atomic: true, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, plannedAll, storage.PathBatchSkipped, storage.PathBatchInvalid)

	applied, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{Items: items})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, applied, storage.PathBatchCreated, storage.PathBatchInvalid)
	if planned[1].Err == nil || applied[1].Err == nil || planned[1].Err.Error() != applied[1].Err.Error() {
		t.Fatalf("dry run error = %v, apply error = %v, want the same refusal", planned[1].Err, applied[1].Err)
	}
}

func TestRegistrationBatchKeepsLiteralBucketPathsAndRoot(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	record := storage.BucketRecord{
		ID: extid.Payload{94}, Slug: "batch-bucket", Provider: storage.BucketProviderS3, Namespace: "aws",
		Name: "batch-bucket", Region: stringPointer("region-1"), UsePathStyle: boolPointer(false),
		CreatedAt: now, UpdatedAt: now,
	}
	addTestBucket(t, store, record)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: record.ID}}
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	items := []storage.PathBatchItem{batchItem("runs", nil), batchItem("runs/", nil), batchItem("", nil)}

	outcomes, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{Items: items})
	if err != nil {
		t.Fatal(err)
	}
	requireStatuses(t, outcomes, storage.PathBatchCreated, storage.PathBatchCreated, storage.PathBatchUnchanged)
	if outcomes[1].Write.Path != "runs/" || outcomes[2].State.Registration == nil || outcomes[2].State.Registration.Path != "" {
		t.Fatalf("bucket outcomes = %+v / %+v", outcomes[1], outcomes[2])
	}
}

func TestRegistrationBatchAppliesMaximumBatch(t *testing.T) {
	if raceEnabled {
		t.Skip("a limit test; the race detector adds nothing")
	}

	store := testStore(t)
	id := testFilesystem(t, store)
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
	items := make([]storage.PathBatchItem, storage.MaxPathBatchItems)
	for index := range items {
		items[index] = batchItem(fmt.Sprintf("runs/%04d", index), map[string]string{"project": "alpha"})
	}

	started := time.Now()
	outcomes, err := service.ApplyPathBatch(context.Background(), id, storage.PathBatch{Atomic: true, Items: items})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("applied %d items in %s", len(items), time.Since(started))
	for _, outcome := range outcomes {
		if outcome.Status != storage.PathBatchCreated {
			t.Fatalf("outcome = %+v", outcome)
		}
	}
	requireRegistered(t, store, id, "runs/0999", true)
}

// TestRegistrationBatchesFromTwoProcessesSerialize opens the database twice,
// as a server and a CLI process would, and runs batches concurrently.
//
// Each writer is held at its clock read, just before its first write
// transaction, until all four are there, so their writes contend. A
// non-atomic batch takes the write lock once per item, and the busy timeout
// bounds one wait, not fairness: a waiting writer can stay behind all the
// others' remaining work. The batches are small so that work stays far
// below the busy timeout even under the race detector on a loaded machine.
// A writer that never reaches its clock read fails the test at a deadline
// that only detects that failure.
func TestRegistrationBatchesFromTwoProcessesSerialize(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "varve.db")
	open := func() *Store {
		store, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	first := open()
	id := testFilesystem(t, first)
	second := open()

	const batchItems = 10
	writersCtx, cancelWriters := context.WithCancel(ctx)
	defer cancelWriters()
	arrived := make(chan int, 4)
	release := make(chan struct{})
	results := make(chan error, 4)
	for writer, store := range []*Store{first, second, first, second} {
		go func() {
			items := make([]storage.PathBatchItem, batchItems)
			for index := range items {
				items[index] = batchItem(fmt.Sprintf("writer%d/%02d", writer, index), map[string]string{"writer": fmt.Sprint(writer)})
			}
			var held sync.Once
			engaged := false
			now := func() time.Time {
				held.Do(func() {
					engaged = true
					arrived <- writer
					<-release
				})
				return time.Now()
			}

			request := storage.PathBatch{Items: items, Atomic: writer < 2}
			outcomes, err := teststorage.New(store, storage.Machine{}, storage.Readers{}, now, nil).ApplyPathBatch(writersCtx, id, request)
			held.Do(func() { arrived <- writer })
			if err == nil && !engaged {
				err = fmt.Errorf("writer %d returned before its write", writer)
			}
			if err == nil {
				for _, outcome := range outcomes {
					if outcome.Status != storage.PathBatchCreated {
						err = fmt.Errorf("writer %d item %s = %s %v", writer, outcome.Write.Path, outcome.Status, outcome.Err)
						break
					}
				}
			}
			results <- err
		}()
	}
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	missing := map[int]bool{0: true, 1: true, 2: true, 3: true}
	for len(missing) > 0 {
		select {
		case writer := <-arrived:
			delete(missing, writer)
		case <-deadline.C:
			cancelWriters()
			close(release)
			t.Fatalf("writers %v never reached their first write", slices.Sorted(maps.Keys(missing)))
		}
	}
	close(release)
	for range 4 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	for writer := range 4 {
		requireRegistered(t, first, id, fmt.Sprintf("writer%d/%02d", writer, batchItems-1), true)
	}
}
