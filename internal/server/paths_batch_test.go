// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

// TestAnAtomicBatchWithARefusedItemWritesNothing sends an atomic batch
// that registers one path, edits another and has one invalid item: the
// record is as it was, the valid items answer skipped and the invalid one
// says why.
func TestAnAtomicBatchWithARefusedItemWritesNothing(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	patched(t, client, "work", "atlas", `{"tags":{"stage":"draft"}}`)
	before := recordOf(t, client)

	result := applied(t, client, "work", `{"atomic":true,"items":[
		{"path":"atlas/runs/43","description":"Run 43"},
		{"path":"atlas","tags":{"stage":null}},
		{"path":"atlas/runs/44","tags":{"Stage":"raw"}}
	]}`)
	if got, want := statuses(result), "atlas/runs/43=skipped atlas=skipped atlas/runs/44=invalid:INVALID_KEY"; got != want {
		t.Fatalf("statuses = %s, want %s", got, want)
	}
	if !result.Atomic || result.DryRun || result.StorageID != record.id.String() {
		t.Fatalf("result = %+v", result)
	}
	for _, item := range result.Items {
		if item.Result != nil {
			t.Fatalf("%s has a result: %+v", item.Path, item.Result)
		}
	}
	if result.Items[2].Error.Details["key"] != "Stage" {
		t.Fatalf("error = %+v", result.Items[2].Error)
	}
	if after := recordOf(t, client); after != before {
		t.Fatalf("the record changed:\nbefore %s\nafter  %s", before, after)
	}
}

// TestABatchWritesEachValidItem sends a batch that is not atomic: the
// valid items are written and answered with their stored state, in the
// request's order, and the invalid one is not. An item that only removes
// still registers its path.
func TestABatchWritesEachValidItem(t *testing.T) {
	record := newTestRecord(t)
	for name, client := range clients(t, NewHandler(record.backend)) {
		t.Run(name, func(t *testing.T) {
			edited, same := "edited-"+name, "same-"+name
			patched(t, client, "work", edited, `{"tags":{"stage":"draft"}}`)
			patched(t, client, "work", same, `{"description":"Kept"}`)

			result := applied(t, client, "work", fmt.Sprintf(`{"items":[
				{"path":"new-%[1]s","tags":{"stage":"raw"}},
				{"path":"bad-%[1]s","tags":{"Stage":"raw"}},
				{"path":"%[2]s","tags":{"stage":null}},
				{"path":"%[3]s","description":"Kept"},
				{"path":"removes-%[1]s","tags":{"stage":null}},
				{"path":"/abs-%[1]s"}
			]}`, name, edited, same))
			want := fmt.Sprintf("new-%[1]s=created bad-%[1]s=invalid:INVALID_KEY %[2]s=updated %[3]s=unchanged removes-%[1]s=created /abs-%[1]s=invalid:INVALID_PATH", name, edited, same)
			if got := statuses(result); got != want {
				t.Fatalf("statuses = %s, want %s", got, want)
			}

			for index, wantCreated := range map[int]bool{0: true, 2: false, 3: false, 4: true} {
				item := result.Items[index]
				if item.Error != nil || item.Result == nil || item.Result.Registration == nil {
					t.Fatalf("%s = %+v", item.Path, item)
				}
				if item.Result.Created != wantCreated || item.Result.Changed != (index != 3) || item.Result.Registration.Path != item.Path {
					t.Fatalf("%s result = %+v", item.Path, item.Result)
				}
				if item.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || item.Result.Refresh.Source != nil {
					t.Fatalf("%s refresh = %+v", item.Path, item.Result.Refresh)
				}
			}
			if tags := result.Items[0].Result.Registration.Tags; tags["stage"] != "raw" {
				t.Fatalf("new tags = %v", tags)
			}
			if tags := getPath(t, client, edited).Tags; len(tags) != 0 {
				t.Fatalf("edited tags = %v", tags)
			}
			if result.Items[5].Error.Details["path"] != "/abs-"+name {
				t.Fatalf("invalid path error = %+v", result.Items[5].Error)
			}
			_, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "bad-" + name})
			wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
		})
	}
}

// TestABatchTakesNoLiveReading registers a folder by a batch on a
// Filesystem read live, beside one registered by createPath: the batch's
// path has no observation, while createPath's has one.
func TestABatchTakesNoLiveReading(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)

	single, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas/runs"})
	if err != nil || single.JSON201 == nil || single.JSON201.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded {
		t.Fatalf("createPath = %v %s", err, single.Body)
	}
	result := applied(t, client, "work", `{"items":[{"path":"atlas/runs/42"}]}`)
	item := result.Items[0]
	if item.Status != apiv1.PathBatchItemResultStatusCreated || item.Result.Registration.Observation != nil || item.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Fatalf("batch item = %+v", item.Result)
	}
	if observation := getPath(t, client, "atlas/runs/42").Observation; observation != nil {
		t.Fatalf("observation = %+v", observation)
	}
}

// TestABatchHonorsExplicitRefresh sends both lowercase refresh values in
// one batch and verifies which registration gets a live reading.
func TestABatchHonorsExplicitRefresh(t *testing.T) {
	record := newTestRecord(t)
	reads := 0
	record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}, live: &reads})
	client := localClient(t, record.backend)

	result := applied(t, client, "work", `{"items":[
		{"path":"atlas/runs/42","refresh":false},
		{"path":"atlas/runs","refresh":true}
	]}`)
	if got, want := statuses(result), "atlas/runs/42=created atlas/runs=created"; got != want {
		t.Fatalf("statuses = %s, want %s", got, want)
	}
	if reads != 1 {
		t.Fatalf("live readings = %d, want 1 for refresh:true only", reads)
	}

	skipped := result.Items[0].Result
	if skipped == nil || skipped.Registration == nil || skipped.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || skipped.Registration.Observation != nil {
		t.Fatalf("refresh:false receipt = %+v", skipped)
	}
	observed := result.Items[1].Result
	if observed == nil || observed.Registration == nil || observed.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || observed.Registration.Observation == nil || observed.Registration.Observation.Source != apiv1.SourceLive {
		t.Fatalf("refresh:true receipt = %+v", observed)
	}

	stored := getPath(t, client, "atlas/runs/42")
	if stored.Path != "atlas/runs/42" || stored.Observation != nil {
		t.Fatalf("stored refresh:false registration = %+v", stored)
	}
}

// TestABatchOutsideTheContractsFormIsRefusedWhole sends bodies the
// contract does not admit: each is refused whole with its code and the
// member at fault, and nothing is written. The limits are the contract's
// numbers, not the code's.
func TestABatchOutsideTheContractsFormIsRefusedWhole(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	before := recordOf(t, client)

	many := make([]string, 1001)
	for index := range many {
		many[index] = fmt.Sprintf(`{"path":"many/%d"}`, index)
	}
	for _, test := range []struct {
		name    string
		storage string
		body    string
		code    apierr.Code
		status  int
		field   string
	}{
		{"no item", "work", `{"items":[]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items"},
		{"no items member", "work", `{}`, apierr.CodeInvalidRequest, http.StatusBadRequest, ""},
		{"one item too many", "work", `{"items":[` + strings.Join(many, ",") + `]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items"},
		{"a path twice", "work", `{"items":[{"path":"a"},{"path":"b"},{"path":"a"}]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items"},
		{"an item's refresh in capitals", "work", `{"items":[{"path":"a","Refresh":true}]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items[0].Refresh"},
		{"items in capitals", "work", `{"ITEMS":[{"path":"a"}]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "ITEMS"},
		{"atomic in capitals", "work", `{"items":[{"path":"a"}],"Atomic":true}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "Atomic"},
		{"an item's path in capitals", "work", `{"items":[{"PATH":"a"}]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items[0].PATH"},
		{"an item's tags in capitals", "work", `{"items":[{"path":"a","Tags":{"stage":"raw"}}]}`, apierr.CodeInvalidRequest, http.StatusBadRequest, "items[0].Tags"},
		{"an unknown storage", "nowhere", `{"items":[{"path":"a"}]}`, apierr.CodeStorageNotFound, http.StatusNotFound, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := applyBatch(t, client, test.storage, test.body)
			failure := wantFailure(t, err, test.code, test.status)
			if test.field != "" {
				wantFailureDetails(t, failure, map[string]any{"field": test.field})
			}
			if after := recordOf(t, client); after != before {
				t.Fatalf("the record changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}

	// A batch of the most items the contract admits is written whole.
	result := applied(t, client, "work", `{"items":[`+strings.Join(many[:1000], ",")+`]}`)
	if len(result.Items) != 1000 || result.Items[999].Status != apiv1.PathBatchItemResultStatusCreated {
		t.Fatalf("a full batch = %d items", len(result.Items))
	}
}

// TestABatchAnswersFromWhatItWrote removes both paths a batch wrote once
// it has committed and observed them from the inventory in use, and before
// it answers, as a concurrent deletePath could: each item still answers
// with the state its write left, and the path it registered with the first
// observation the batch published.
func TestABatchAnswersFromWhatItWrote(t *testing.T) {
	record := newTestRecord(t)
	record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}})
	record.useInventory(t, record.id)
	client := localClient(t, record.backend)
	patched(t, client, "work", "atlas", `{"tags":{"project":"atlas"}}`)

	force := true
	batchCommitted = func(ctx context.Context) {
		for _, path := range []string{"atlas/runs/42", "atlas"} {
			response, err := client.UnregisterPathWithResponse(ctx, "work", &apiv1.UnregisterPathParams{Path: path, Force: &force})
			if err != nil || response.StatusCode() != http.StatusOK {
				t.Errorf("delete %s = %v %v", path, err, response)
			}
		}
	}
	t.Cleanup(func() { batchCommitted = nil })

	result := applied(t, client, "work", `{"items":[
		{"path":"atlas/runs/42"},
		{"path":"atlas","description":"Atlas experiments"}
	]}`)
	if got, want := statuses(result), "atlas/runs/42=created atlas=updated"; got != want {
		t.Fatalf("statuses = %s, want %s", got, want)
	}

	created := result.Items[0].Result
	if created == nil || created.Registration == nil || created.Registration.Path != "atlas/runs/42" || created.Registration.EffectiveTags["project"].Value != "atlas" {
		t.Fatalf("created = %+v", created)
	}
	if created.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || created.Registration.Observation == nil || created.Registration.Observation.Source != apiv1.SourceInventory {
		t.Fatalf("created refresh = %+v, observation %+v", created.Refresh, created.Registration.Observation)
	}
	updated := result.Items[1].Result
	if updated == nil || updated.Registration == nil || updated.Registration.Description == nil || *updated.Registration.Description != "Atlas experiments" || updated.Registration.Tags["project"] != "atlas" {
		t.Fatalf("updated = %+v", updated)
	}

	// An atomic batch answers with the state it commits: a tag a later item
	// sets above an earlier one is the earlier one's effective tag.
	batchCommitted = nil
	result = applied(t, client, "work", `{"atomic":true,"items":[
		{"path":"atlas/runs/42"},
		{"path":"atlas","tags":{"project":"atlas"}}
	]}`)
	if got := result.Items[0].Result.Registration.EffectiveTags["project"].Value; got != "atlas" {
		t.Fatalf("an atomic item's effective project = %q, want atlas", got)
	}
}

func TestRegistrationBatchRefreshesCommittedItemsIndependently(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Options: map[string]string{storage.OptionRegion: region}, LiveListing: &live})
	var reads []string
	record.readBy(stubReader{listed: func(path string) observation.TargetResult {
		reads = append(reads, path)
		if path == "stopped/" {
			return observation.TargetResult{Path: path}
		}
		return found(path, observation.KindPrefix, observation.CoverageFull)
	}})
	client := localClient(t, record.backend)
	result := applied(t, client, slug, `{"items":[
		{"path":"plain/"},
		{"path":"observed/","refresh":true},
		{"path":"stopped/","refresh":true},
		{"path":"invalid/","refresh":true,"tags":{"Stage":"raw"}}
	]}`)
	if !slices.Equal(reads, []string{"observed/", "stopped/"}) {
		t.Fatalf("observed paths = %q", reads)
	}
	if got, want := statuses(result), "plain/=created observed/=created stopped/=created invalid/=invalid:INVALID_KEY"; got != want {
		t.Fatalf("statuses = %s, want %s", got, want)
	}

	plain, observed, stopped, invalid := result.Items[0], result.Items[1], result.Items[2], result.Items[3]
	if plain.Result == nil || plain.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || plain.Result.Registration.Observation != nil {
		t.Fatalf("plain receipt = %+v", plain.Result)
	}
	if observed.Result == nil || observed.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || observed.Result.Registration.Observation == nil || observed.Result.Registration.Observation.Source != apiv1.SourceLive {
		t.Fatalf("observed receipt = %+v", observed.Result)
	}
	if stopped.Error != nil || stopped.Result == nil || !stopped.Result.Created || !stopped.Result.Changed || stopped.Result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || stopped.Result.Refresh.Error == nil || stopped.Result.Refresh.Error.Code != "INCOMPLETE_COVERAGE" || stopped.Result.Registration.Observation != nil {
		t.Fatalf("failed reading receipt = %+v, result %+v", stopped, stopped.Result)
	}
	if invalid.Result != nil || invalid.Error == nil {
		t.Fatalf("invalid write receipt = %+v", invalid)
	}
}

func TestRegistrationBatchDryRunNeverObserves(t *testing.T) {
	record := newTestRecord(t)
	reads := 0
	record.readBy(stubReader{live: &reads})
	client := localClient(t, record.backend)
	before := recordOf(t, client)

	result := applied(t, client, "work", `{"dry_run":true,"atomic":true,"items":[{"path":"atlas/runs/a","tags":{"project":"alpha"},"refresh":true},{"path":"atlas/runs/b"}]}`)
	if !result.DryRun || !result.Atomic || result.StorageID != record.id.String() || statuses(result) != "atlas/runs/a=created atlas/runs/b=created" {
		t.Fatalf("dry run = %+v", result)
	}
	for _, item := range result.Items {
		if item.Result != nil || item.Error != nil {
			t.Fatalf("dry run receipt = %+v", item)
		}
	}
	if reads != 0 || recordOf(t, client) != before {
		t.Fatalf("dry run took %d readings or changed the record", reads)
	}
}
