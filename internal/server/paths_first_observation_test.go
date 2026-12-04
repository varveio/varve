// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// stubReader reads a Filesystem live from its folder, a Bucket live by
// listed, and an inventory by inventory, else by every path being a
// folder of one file. during, when set, runs as each read starts, with the
// paths it was asked for, as a concurrent call could act while a read is
// under way; live counts the live reads.
type stubReader struct {
	liveFilesystem
	listed    func(path string) observation.TargetResult
	inventory func(handle storage.InventoryHandleRecord, path string) observation.TargetResult
	during    func(ctx context.Context, source storage.InventoryHandleRecord, paths []string)
	live      *int
}

func (reader stubReader) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	if reader.live != nil {
		*reader.live++
	}
	if id.Type == extid.Filesystem {
		source, err := reader.liveFilesystem.Resolve(ctx, id, binding)
		return reader.hooked(source, storage.InventoryHandleRecord{}), err
	}
	return reader.hooked(listing(reader.listed), storage.InventoryHandleRecord{}), nil
}

func (reader stubReader) ResolveInventory(_ context.Context, id extid.StorageID, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	if reader.inventory != nil {
		return reader.hooked(listing(func(path string) observation.TargetResult { return reader.inventory(handle, path) }), handle), nil
	}
	kind := observation.KindDirectory
	if id.Type == extid.Bucket {
		kind = observation.KindPrefix
	}
	return reader.hooked(listing(func(path string) observation.TargetResult {
		return found(path, kind, observation.CoverageFull)
	}), handle), nil
}

// hooked is source with during run as each of its reads starts; handle is
// the inventory it reads, zero for a live read.
func (reader stubReader) hooked(source observation.MultiSource, handle storage.InventoryHandleRecord) observation.MultiSource {
	if reader.during == nil || source == nil {
		return source
	}
	return hookedRead{source: source, before: func(ctx context.Context, paths []string) { reader.during(ctx, handle, paths) }}
}

// hookedRead runs before as each read starts.
type hookedRead struct {
	source observation.MultiSource
	before func(ctx context.Context, paths []string)
}

func (read hookedRead) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	read.before(ctx, paths)
	return read.source.ObserveMany(ctx, target, paths, limits)
}

// listing reads each path by the function.
type listing func(path string) observation.TargetResult

func (read listing) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = read(path)
	}
	return results, nil
}

// found is a path read whole or in part, holding one file of 3 bytes.
func found(path string, kind observation.Kind, coverage observation.Coverage) observation.TargetResult {
	now := time.Now().UTC()
	size := int64(3)
	result := observation.Result{Kind: kind, Coverage: coverage, Consistency: observation.ConsistencyBestEffort, Stats: &observation.Stats{Count: 1, Bytes: 4096, SizeBytes: &size}, StartedAt: now, ObservedAt: now, Producer: "test", ProducerVersion: "v1"}
	return observation.TargetResult{Path: path, Meaningful: true, Result: result}
}

// readBy makes the record's first observations read through reader.
func (record *testRecord) readBy(reader stubReader) {
	record.backend.Observer = storage.NewRefresher(record.backend.Store, reader, record.backend.Service, nil)
}

// useInventory puts an imported inventory of id that lists everything in
// use, as importInventory does, and answers its ID.
func (record *testRecord) useInventory(t *testing.T, id extid.StorageID) extid.Payload {
	t.Helper()
	inventoryID := extid.Payload{9}
	record.putInUse(t, id, inventoryID, time.Now().UTC().Add(-time.Hour))
	return inventoryID
}

// putInUse puts an imported inventory of id, of its own listing, which
// ended at listed, in use as importInventory does.
func (record *testRecord) putInUse(t *testing.T, id extid.StorageID, inventoryID extid.Payload, listed time.Time) {
	t.Helper()
	manifest := strings.Repeat(fmt.Sprintf("%02x", inventoryID[0]), 32)
	location := "/listings/" + id.String() + "/" + manifest[:2]
	row := storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  id,
		Location:   location,
		ImportedAt: listed,
		Result:     storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &listed, ListingFinishedAt: listed, ManifestSHA256: manifest},
	}
	if _, _, err := record.backend.Store.InsertExternalInventory(t.Context(), row); err != nil {
		t.Fatal(err)
	}

	// A read that captured no path keeps every registered path as it is.
	use := storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventoryID,
		Handle:      storage.InventoryHandleRecord{Location: location, PublishedAt: listed, ManifestSHA256: manifest},
		Read:        storage.PathRead{StorageID: id, Source: storage.ObservationSourceInventory, InventoryID: &inventoryID, Run: manifest, BeganAt: listed, EndedAt: listed, Captured: map[string]bool{}},
	}
	if result, err := record.backend.Store.PutInventoryInUse(t.Context(), use, listed); err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}
}

// TestFirstObservationOfABucket registers paths on a Bucket with no
// inventory in use. With live listing on, a path the provider lists gets
// a live observation; a path the provider's listing stopped before
// reaching keeps no observation, and its first observation failed with
// INCOMPLETE_COVERAGE. With live listing off nothing is read. Once an
// inventory that lists the path is in use, it is read in place of the
// provider, and the observation names it.
func TestFirstObservationOfABucket(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	id := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region, LiveListing: &live})
	reads := 0
	record.readBy(stubReader{listed: func(path string) observation.TargetResult {
		reads++
		if path == "stopped/" {
			return observation.TargetResult{Path: path}
		}
		return found(path, observation.KindPrefix, observation.CoverageTruncated)
	}})
	client := localClient(t, record.backend)
	register := func(path string) apiv1.PathWriteResult {
		t.Helper()
		response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: path})
		if err != nil || response.JSON201 == nil {
			t.Fatalf("register %s = %v %s", path, err, response.Body)
		}
		return *response.JSON201
	}

	listed := register("runs/")
	if refresh := listed.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceLive {
		t.Fatalf("runs/ refresh = %+v", refresh)
	}
	if observation := listed.Registration.Observation; observation == nil || observation.Source != apiv1.SourceLive || observation.Coverage != apiv1.CoverageTruncated || observation.InventoryID != nil {
		t.Fatalf("runs/ observation = %+v", observation)
	}

	stopped := register("stopped/")
	want := map[string]any{"storage_id": id.String(), "path": "stopped/", "truncated_count": 0, "not_reached_count": 1, "reason": "not_reached"}
	if refresh := stopped.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != "INCOMPLETE_COVERAGE" || !sameJSON(t, refresh.Error.Details, want) {
		t.Fatalf("stopped/ refresh = %+v", refresh)
	}
	if stopped.Registration.Observation != nil {
		t.Fatalf("stopped/ observation = %+v, want none", stopped.Registration.Observation)
	}

	off := false
	if err := record.backend.Store.SetLiveListing(t.Context(), id, off, time.Now()); err != nil {
		t.Fatal(err)
	}
	readsBefore := reads
	if refresh := register("off/").Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || refresh.Error != nil || reads != readsBefore {
		t.Fatalf("off/ refresh = %+v after %d reads, want skipped and none", refresh, reads-readsBefore)
	}

	inventoryID := record.useInventory(t, id)
	fromInventory := register("listed/")
	if refresh := fromInventory.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceInventory {
		t.Fatalf("listed/ refresh = %+v", refresh)
	}
	observation := fromInventory.Registration.Observation
	wantID := extid.ID{Type: extid.Inventory, Payload: inventoryID}.String()
	if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || *observation.InventoryID != wantID {
		t.Fatalf("listed/ observation = %+v, want one naming %s", observation, wantID)
	}
}

// TestFirstObservationNeverReadsAnInventoryWithoutItsID attaches a
// listing to the Filesystem with no inventory in use, as the old surface
// could: an observation from it could not name its inventory, so the
// first observation passes it over and reads the folder live.
func TestFirstObservationNeverReadsAnInventoryWithoutItsID(t *testing.T) {
	record := newTestRecord(t)
	record.readBy(stubReader{liveFilesystem: liveFilesystem{localfs.NewSource("test")}})
	handle := storage.InventoryHandleRecord{Location: "/listings/old", PublishedAt: time.Now().UTC(), ManifestSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", AttachedAt: time.Now().UTC()}
	if _, err := record.backend.Store.AttachInventoryHandle(t.Context(), record.id, handle, nil); err != nil {
		t.Fatal(err)
	}
	client := localClient(t, record.backend)

	response, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || response.JSON201 == nil {
		t.Fatalf("register = %v %s", err, response.Body)
	}
	observation := response.JSON201.Registration.Observation
	if refresh := response.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || observation == nil || observation.Source != apiv1.SourceLive || observation.InventoryID != nil {
		t.Fatalf("register = %s", response.Body)
	}
}

// TestRepeatRootRegistrationSkipsObservation checks both registration routes
// with live listing enabled, files on disk, and no inventory in use.
func TestRepeatRootRegistrationSkipsObservation(t *testing.T) {
	for _, route := range []string{"single", "batch"} {
		t.Run(route, func(t *testing.T) {
			record := newTestRecord(t)
			reads := 0
			record.readBy(stubReader{liveFilesystem: liveFilesystem{localfs.NewSource("test")}, live: &reads})
			if err := record.backend.Store.SetLiveListing(t.Context(), record.id, true, time.Now()); err != nil {
				t.Fatal(err)
			}
			client := localClient(t, record.backend)

			var result apiv1.PathWriteResult
			switch route {
			case "single":
				response, err := client.RegisterPathWithBodyWithResponse(t.Context(), "work", "application/json", strings.NewReader(`{"path":"","refresh":true,"description":"Root metadata"}`))
				if err != nil {
					t.Fatal(err)
				}
				if response.JSON200 == nil {
					t.Fatalf("register root = %d %s", response.StatusCode(), response.Body)
				}
				result = *response.JSON200
			case "batch":
				batch := applied(t, client, "work", `{"items":[{"path":"","refresh":true,"description":"Root metadata"}]}`)
				if len(batch.Items) != 1 || batch.Items[0].Result == nil {
					t.Fatalf("register root in batch = %+v", batch.Items)
				}
				result = *batch.Items[0].Result
			}

			if result.Created || !result.Changed || result.Registration == nil {
				t.Fatalf("root write = %+v, want a changed existing registration", result)
			}
			if refresh := result.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || refresh.Source != nil || refresh.Error != nil {
				source := "null"
				if refresh.Source != nil {
					source = string(*refresh.Source)
				}
				t.Errorf("root refresh outcome = %s, source = %s, want skipped with null source", refresh.Outcome, source)
			}
			if reads != 0 {
				t.Errorf("root registration performed %d live reads, want zero", reads)
			}
			shown, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: ""})
			if err != nil {
				t.Fatal(err)
			}
			if shown.JSON200 == nil || shown.JSON200.Description == nil || *shown.JSON200.Description != "Root metadata" || shown.JSON200.Observation != nil {
				t.Errorf("stored root = %s, want updated description and no observation", shown.Body)
			}
		})
	}
}
