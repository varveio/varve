// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"slices"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

func TestRegistrationBatchRefreshesCommittedItemsIndependently(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: slug, Slug: &slug, Region: &region, LiveListing: &live})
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
