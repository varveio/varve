// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// registerEveryWay registers each path by one of the operations that can
// register one without naming refresh: a registration, a batch item, and
// tag, description and attribute patches. It returns each write's refresh
// receipt, in the order of paths.
func registerEveryWay(t *testing.T, selected *v1Record, storage string, paths [5]string) [5]apiv1.RegistrationRefresh {
	t.Helper()
	ctx := context.Background()
	var receipts [5]apiv1.RegistrationRefresh

	single, err := selected.Register(ctx, storage, apiv1.CreatePathRequest{Path: paths[0]})
	if err != nil {
		t.Fatal(err)
	}
	receipts[0] = single.Refresh

	response, err := selected.Client.ApplyPathBatchWithResponse(ctx, storage, apiv1.PathBatchRequest{Items: []apiv1.PathBatchItem{{Path: paths[1]}}})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := swathtest.FirstBody(response.StatusCode(), response.Body, response.JSON200)
	if err != nil || len(batch.Items) != 1 || batch.Items[0].Status != apiv1.PathBatchItemResultStatusCreated || batch.Items[0].Result == nil {
		t.Fatalf("batch = (%+v, %v)", batch, err)
	}
	receipts[1] = batch.Items[0].Result.Refresh

	value := "figures"
	for index, patch := range []apiv1.PathPatch{
		{Tags: wire.Of(map[string]*string{"project": &value})},
		{Description: wire.Of("registered by its description")},
		{Attributes: wire.Of(map[string]any{"run": "figures"})},
	} {
		written, err := selected.UpdatePath(ctx, storage, paths[index+2], patch)
		if err != nil || !written.Created {
			t.Fatalf("patch of %q = (%+v, %v), want it registered", paths[index+2], written, err)
		}
		receipts[index+2] = written.Refresh
	}
	return receipts
}

// assertRefreshed checks that a write's receipt reports the first
// observation it took from source.
func assertRefreshed(t *testing.T, path string, receipt apiv1.RegistrationRefresh, source apiv1.Source) {
	t.Helper()
	if receipt.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || receipt.Source == nil || *receipt.Source != source {
		t.Errorf("%q receipt = %+v, want a first observation from %s", path, receipt, source)
	}
}

// TestRegistrationTakesTheInventoryFiguresWhateverThePreference registers
// paths on a Bucket with live listing off and an inventory in use: every
// way of registering a path gives it the figures Browse shows for it from
// that inventory.
func TestRegistrationTakesTheInventoryFiguresWhateverThePreference(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, false)
	if err := selected.ImportInUse(ctx, bucket.ID, swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	page, err := selected.Entries(ctx, bucket.ID, apiv1.ListEntriesParams{})
	if err != nil {
		t.Fatal(err)
	}
	browsed := map[string]apiv1.SubtreeFacts{}
	for _, item := range page.Items {
		if item.Path != nil && item.Subtree != nil {
			browsed[*item.Path] = *item.Subtree
		}
	}

	paths := [5]string{"a/", "ab/", "deep/", "nulls/", "bulk/"}
	receipts := registerEveryWay(t, selected, bucket.ID, paths)

	for index, path := range paths {
		assertRefreshed(t, path, receipts[index], apiv1.SourceInventory)
		want, ok := browsed[path]
		if !ok || want.SizeBytes == nil {
			t.Fatalf("Browse has no figures for %q: %+v", path, page.Items)
		}
		got, err := selected.Path(ctx, bucket.ID, path)
		if err != nil || got.Observation == nil || got.Observation.Source != apiv1.SourceInventory || got.Observation.Subtree == nil || got.Observation.Subtree.SizeBytes == nil {
			t.Fatalf("%q after registration = (%+v, %v), want the inventory's figures", path, got, err)
		}
		if facts := got.Observation.Subtree; facts.FileCount != want.FileCount || *facts.SizeBytes != *want.SizeBytes {
			t.Errorf("%q = %d objects, %d bytes; Browse shows %d, %d", path, facts.FileCount, *facts.SizeBytes, want.FileCount, *want.SizeBytes)
		}
	}
}

// TestRegistrationReadsLiveWhereNoInventoryHasThePath registers paths on a
// Filesystem on this machine with live listing on and no inventory: every
// way of registering a path reads it live, except a batch item, which never
// lists live and stays unobserved.
func TestRegistrationReadsLiveWhereNoInventoryHasThePath(t *testing.T) {
	ctx := context.Background()
	selected := openV1Record(t)
	created, root := selected.InventoryFilesystem(t)
	paths := [5]string{"one", "two", "three", "four", "five"}
	for _, path := range paths {
		if err := os.MkdirAll(filepath.Join(root, path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path, "data"), []byte("figures"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	receipts := registerEveryWay(t, selected, created.ID, paths)

	for index, path := range paths {
		got, err := selected.Path(ctx, created.ID, path)
		if index == 1 {
			if receipts[index].Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
				t.Errorf("batch item %q receipt = %+v, want skipped", path, receipts[index])
			}
			if err != nil || got.Observation != nil {
				t.Errorf("batch item %q = (%+v, %v), want it unobserved", path, got, err)
			}
			continue
		}
		assertRefreshed(t, path, receipts[index], apiv1.SourceLive)
		if err != nil || got.Observation == nil || got.Observation.Source != apiv1.SourceLive || got.Observation.Kind != apiv1.ObservedKindDirectory || got.Observation.Coverage != apiv1.CoverageFull || got.Observation.Subtree == nil || got.Observation.Subtree.FileCount != 1 {
			t.Errorf("%q after registration = (%+v, %v), want its one file read live", path, got, err)
		}
	}
}

func TestFilesystemRegistrationRefusesAnonymousBeforeWriting(t *testing.T) {
	record := openV1Record(t)
	id := record.AddFilesystem(t, t.TempDir()).ID
	ctx := t.Context()
	_, err := record.Client.RegisterPathWithResponse(ctx, id, apiv1.CreatePathRequest{Path: "single", Anonymous: new(true)})
	wantCode(t, err, apierr.CodeInvalidRequest)
	_, err = record.Client.ApplyPathBatchWithResponse(ctx, id, apiv1.PathBatchRequest{Items: []apiv1.PathBatchItem{{Path: "batch"}}, Anonymous: new(true)})
	wantCode(t, err, apierr.CodeInvalidRequest)
	_, err = record.Client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, id,
		&apiv1.UpdatePathParams{Path: "patch", Anonymous: new(true)}, apiv1.PathPatch{Description: wire.Of("example")})
	wantCode(t, err, apierr.CodeInvalidRequest)
	for _, path := range []string{"single", "batch", "patch"} {
		_, err := record.Path(ctx, id, path)
		wantCode(t, err, apierr.CodePathNotRegistered)
	}
}

func TestRepeatRegistrationKeepsNewerLiveObservation(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	bucket := selected.gcsTestBucket(t, true)
	id := swathtest.StorageIDOf(t, bucket)
	if err := selected.ImportInUse(ctx, bucket.ID, swathtest.Copy(t, swathtest.Dataset(t, swathtest.GCSObjects))); err != nil {
		t.Fatal(err)
	}

	const path = "a/"
	first, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	assertRefreshed(t, path, first.Refresh, apiv1.SourceInventory)
	inventory := observationOf(t, selected, id, path)
	if inventory == nil || inventory.Source != storage.ObservationSourceInventory {
		t.Fatalf("initial observation = %+v, want inventory", inventory)
	}

	// Publish a later live reading, which advances the refresh generation
	// while the older inventory is still in use.
	later := inventory.ObservedAt.Add(time.Hour)
	live := storage.PathRead{
		StorageID: id,
		Path:      path,
		Source:    storage.ObservationSourceLive,
		BeganAt:   later,
		EndedAt:   later,
		Captured:  map[string]bool{path: true},
		Found: map[string]storage.ObservationRecord{
			path: {Kind: observation.KindPrefix, Coverage: observation.CoverageFull, Stats: &storage.StatsRecord{Count: 1, SizeBytes: new(int64(100))}},
		},
	}
	published, err := selected.store.PublishPathRefresh(ctx, id, live)
	if err != nil || published.UpdatedCount != 1 {
		t.Fatalf("live publication = (%+v, %v), want one update", published, err)
	}
	before := observationOf(t, selected, id, path)
	if before == nil || before.Source != storage.ObservationSourceLive || !before.ObservedAt.Equal(later) {
		t.Fatalf("observation before repeat = %+v, want the newer live reading", before)
	}

	repeat, err := selected.Register(ctx, bucket.ID, apiv1.CreatePathRequest{Path: path, Refresh: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	if repeat.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Errorf("repeat registration refresh outcome = %q, want %q", repeat.Refresh.Outcome, apiv1.RegistrationRefreshOutcomeSkipped)
	}
	got, want := swathtest.AsJSON(t, observationOf(t, selected, id, path)), swathtest.AsJSON(t, before)
	if got != want {
		t.Errorf("observation after repeat = %s, want unchanged %s", got, want)
	}
}
