// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// TestAFirstObservationLandsOnlyOnItsRegistration registers a path by
// createPath, by updatePath and by a batch; while each first observation
// reads, another call removes the path and registers it again without a
// refresh, leaving an unobserved row at the first generation. The first
// observation is not published onto that row: it failed with
// PATH_NOT_REGISTERED, and each answer is the registration its own write
// made. A claim of a registration that is no longer the path's is refused.
func TestAFirstObservationLandsOnlyOnItsRegistration(t *testing.T) {
	record := newTestRecord(t)
	record.useInventory(t, record.id)
	var client *apiv1.ClientWithResponses
	replaced := map[string]bool{}
	record.readBy(stubReader{during: func(ctx context.Context, _ storage.InventoryHandleRecord, paths []string) {
		path := paths[0]
		if replaced[path] {
			return
		}
		replaced[path] = true
		replaceUnobserved(ctx, t, client, path)
	}})
	client = localClient(t, record.backend)

	created, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	updated := patched(t, client, "work", "atlas/runs", `{"tags":{"stage":"raw"}}`)
	batch := applied(t, client, "work", `{"items":[{"path":"atlas/runs/42"}]}`)
	for _, written := range []apiv1.PathWriteResult{*created.JSON201, updated, *batch.Items[0].Result} {
		path := written.Registration.Path
		if written.Registration.Description != nil || written.Registration.Observation != nil {
			t.Fatalf("%s registration = %+v, want its own, unobserved", path, written.Registration)
		}
		if refresh := written.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || string(refresh.Error.Code) != string(apierr.CodePathNotRegistered) {
			t.Fatalf("%s refresh = %+v, want failed with PATH_NOT_REGISTERED", path, refresh)
		}
		replacement := getPath(t, client, path)
		if replacement.Description == nil || *replacement.Description != "a replacement" || replacement.Observation != nil {
			t.Fatalf("%s replacement = %+v, want its own, unobserved", path, replacement)
		}
	}

	_, err = record.backend.Observer.ObserveFirst(t.Context(), record.id, "atlas", storage.RegistrationKey(-1), false)
	if !errors.Is(err, storage.ErrRegistrationGone) {
		t.Fatalf("a claim of another registration = %v, want ErrRegistrationGone", err)
	}
}

// localClient serves backend in process.
func localClient(t *testing.T, backend Backend) *apiv1.ClientWithResponses {
	t.Helper()
	client, err := apiclient.Local(responsecheck.Handler(t, NewHandler(backend)))
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// replaceUnobserved removes path and registers it again with a
// description and no refresh, as a concurrent call could.
func replaceUnobserved(ctx context.Context, t *testing.T, client *apiv1.ClientWithResponses, path string) {
	t.Helper()
	force, refresh := true, false
	deleted, err := client.UnregisterPathWithResponse(ctx, "work", &apiv1.UnregisterPathParams{Path: path, Force: &force})
	if err != nil || deleted.StatusCode() != http.StatusOK {
		t.Errorf("delete %s = %v %v", path, err, deleted)
	}
	created, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: path, Description: wire.Of("a replacement"), Refresh: &refresh})
	if err != nil || created.JSON201 == nil || created.JSON201.Registration.Observation != nil {
		t.Errorf("create %s = %v %v", path, err, created)
	}
}

// TestABatchAnswersWithTheObservationItPublished observes a path a batch
// registered from the inventory in use; another call then refreshes it
// live before the batch answers. The item answers with the observation
// the batch published, which names the inventory and was taken when its
// listing ended.
func TestABatchAnswersWithTheObservationItPublished(t *testing.T) {
	record := newTestRecord(t)
	record.readBy(stubReader{liveFilesystem: liveFilesystem{localfs.NewSource("test")}})
	listed := time.Now().UTC().Add(-time.Hour)
	record.putInUse(t, record.id, extid.Payload{9}, listed)
	client := localClient(t, record.backend)
	live := storage.EntrySourceLive
	batchCommitted = func(ctx context.Context) {
		if _, err := record.backend.Observer.RefreshPath(ctx, record.id, "atlas", storage.PathRefreshRequest{Source: &live}); err != nil {
			t.Errorf("refresh = %v", err)
		}
	}
	t.Cleanup(func() { batchCommitted = nil })

	result := applied(t, client, "work", `{"items":[{"path":"atlas"}]}`)
	written := result.Items[0].Result
	if written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || written.Refresh.Source == nil || *written.Refresh.Source != apiv1.SourceInventory {
		t.Fatalf("refresh = %+v", written.Refresh)
	}
	observation := written.Registration.Observation
	if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || !observation.ObservedAt.Equal(listed) {
		t.Fatalf("observation = %+v, want the inventory's, of %s", observation, listed)
	}
	if stored := getPath(t, client, "atlas").Observation; stored == nil || stored.Source != apiv1.SourceLive {
		t.Fatalf("stored observation = %+v, want the later live one", stored)
	}
}

// TestAFailedFirstObservationStaysFailed registers a Bucket path whose
// live read stops before it reaches the path; another call removes the
// path while it reads. The answer is the registration the write made, and
// its first observation failed with the read's own error.
func TestAFailedFirstObservationStaysFailed(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region, LiveListing: &live})
	var client *apiv1.ClientWithResponses
	force := true
	record.readBy(stubReader{
		listed: func(path string) observation.TargetResult { return observation.TargetResult{Path: path} },
		during: func(ctx context.Context, _ storage.InventoryHandleRecord, paths []string) {
			deleted, err := client.UnregisterPathWithResponse(ctx, "archive", &apiv1.UnregisterPathParams{Path: paths[0], Force: &force})
			if err != nil || deleted.StatusCode() != http.StatusOK {
				t.Errorf("delete = %v %v", err, deleted)
			}
		},
	})
	client = localClient(t, record.backend)

	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: "runs/"})
	if err != nil || response.JSON201 == nil {
		t.Fatalf("createPath = %v %v", err, response)
	}
	if path := response.JSON201.Registration.Path; path != "runs/" {
		t.Fatalf("registration = %s, want runs/", path)
	}
	if refresh := response.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != "INCOMPLETE_COVERAGE" {
		t.Fatalf("refresh = %+v, want failed with INCOMPLETE_COVERAGE", refresh)
	}
}

// TestAFirstObservationChoosesItsSourceAgain registers paths while the
// inventory in use does not list them; while it is read, another
// inventory that lists them is put in use. With live listing on, createPath
// reads the new inventory and never the Filesystem, and so does a batch:
// each observation names the new inventory and was taken when its listing
// ended.
func TestAFirstObservationChoosesItsSourceAgain(t *testing.T) {
	record := newTestRecord(t)
	var client *apiv1.ClientWithResponses
	var missing, next extid.Payload
	var listed time.Time
	liveReads := 0
	record.readBy(stubReader{
		liveFilesystem: liveFilesystem{localfs.NewSource("test")},
		live:           &liveReads,
		inventory: func(handle storage.InventoryHandleRecord, path string) observation.TargetResult {
			if *handle.InventoryID == missing {
				return observation.TargetResult{Path: path}
			}
			return found(path, observation.KindDirectory, observation.CoverageFull)
		},
		during: func(ctx context.Context, handle storage.InventoryHandleRecord, _ []string) {
			if handle.InventoryID != nil && *handle.InventoryID == missing {
				record.putInUse(t, record.id, next, listed)
			}
		},
	})
	client = localClient(t, record.backend)
	wantFromNext := func(written apiv1.PathWriteResult) {
		t.Helper()
		observation := written.Registration.Observation
		wantID := extid.ID{Type: extid.Inventory, Payload: next}.String()
		if written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || observation == nil || observation.InventoryID == nil || *observation.InventoryID != wantID || !observation.ObservedAt.Equal(listed) {
			t.Fatalf("%s = %+v %+v, want an observation from %s of %s", written.Registration.Path, written.Refresh, observation, wantID, listed)
		}
	}

	missing, next, listed = extid.Payload{1}, extid.Payload{2}, time.Now().UTC().Add(-2*time.Hour)
	record.putInUse(t, record.id, missing, listed.Add(-time.Hour))
	created, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	wantFromNext(*created.JSON201)
	if liveReads != 0 {
		t.Fatalf("createPath read the Filesystem live %d times", liveReads)
	}

	missing, next, listed = extid.Payload{3}, extid.Payload{4}, time.Now().UTC().Add(-time.Hour)
	record.putInUse(t, record.id, missing, listed.Add(-time.Hour))
	wantFromNext(*applied(t, client, "work", `{"items":[{"path":"atlas/runs"}]}`).Items[0].Result)
}

// TestAFirstObservationReadsItsPathAlone registers a path below which a
// path is registered already: neither its live read nor its inventory
// read is asked for the path below.
func TestAFirstObservationReadsItsPathAlone(t *testing.T) {
	record := newTestRecord(t)
	var client *apiv1.ClientWithResponses
	var asked [][]string
	record.readBy(stubReader{
		liveFilesystem: liveFilesystem{localfs.NewSource("test")},
		during: func(_ context.Context, _ storage.InventoryHandleRecord, paths []string) {
			asked = append(asked, slices.Clone(paths))
		},
	})
	client = localClient(t, record.backend)
	refresh := false
	if response, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas/runs/42", Refresh: &refresh}); err != nil || response.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, response.Body)
	}

	for _, path := range []string{"atlas/runs", "atlas"} {
		if path == "atlas" {
			record.useInventory(t, record.id)
		}
		asked = nil
		response, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: path})
		if err != nil || response.JSON201 == nil || response.JSON201.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded {
			t.Fatalf("createPath %s = %v %s", path, err, response.Body)
		}
		if len(asked) != 1 || !slices.Equal(asked[0], []string{path}) {
			t.Fatalf("%s: the reader was asked for %v, want [[%s]]", path, asked, path)
		}
	}
}

// TestAFirstObservationKeepsOneLiveDeadline registers a path with no
// inventory in use: its live read takes two seconds, and meanwhile an
// inventory that does not list the path is put in use, so the publish is
// refused and the source chosen again. The inventory misses, and the second
// live read is given what is left of the first's five seconds, not five
// more.
func TestAFirstObservationKeepsOneLiveDeadline(t *testing.T) {
	record := newTestRecord(t)
	clock := time.Now().UTC()
	var budgets []time.Duration
	reader := budgetedReader{budgets: &budgets, stubReader: stubReader{
		liveFilesystem: liveFilesystem{localfs.NewSource("test")},
		inventory: func(_ storage.InventoryHandleRecord, path string) observation.TargetResult {
			return observation.TargetResult{Path: path}
		},
		during: func(_ context.Context, handle storage.InventoryHandleRecord, _ []string) {
			if handle.InventoryID == nil && len(budgets) == 1 {
				clock = clock.Add(2 * time.Second)
				record.putInUse(t, record.id, extid.Payload{5}, clock.Add(-time.Hour))
			}
		},
	}}
	record.backend.Observer = storage.NewRefresher(record.store, reader, record.backend.Service, func() time.Time { return clock })
	client := localClient(t, record.backend)

	created, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	if refresh := created.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceLive {
		t.Fatalf("refresh = %+v, want succeeded from a live read", refresh)
	}
	if want := []time.Duration{5 * time.Second, 3 * time.Second}; !slices.Equal(budgets, want) {
		t.Fatalf("live read budgets = %v, want %v", budgets, want)
	}
}

// budgetedReader is stubReader with the time limit of each live read
// recorded in budgets, in order.
type budgetedReader struct {
	stubReader
	budgets *[]time.Duration
}

func (reader budgetedReader) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	source, err := reader.stubReader.Resolve(ctx, id, binding)
	if err != nil {
		return nil, err
	}
	return budgetedRead{source: source, budgets: reader.budgets}, nil
}

// budgetedRead records each read's time limit in budgets.
type budgetedRead struct {
	source  observation.MultiSource
	budgets *[]time.Duration
}

func (read budgetedRead) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	*read.budgets = append(*read.budgets, limits.MaxDuration)
	return read.source.ObserveMany(ctx, target, paths, limits)
}
