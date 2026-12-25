// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

// TestPathRefreshKeepsAPathTheReadDidNotReach publishes a folder read in
// full with a registered path under it that the client's read did not
// reach, and does not call blocked: the read says nothing of that path,
// which keeps the observation it has (not_reached), as a blocked one does
// (TestPathRefreshPublishesAsALiveRead).
func TestPathRefreshKeepsAPathTheReadDidNotReach(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a", "a/b")
	first := record.begin(t, "scratch", "a")
	if _, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: first.PlanToken, Paths: first.Paths,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}, {Path: "a/b", Reached: true, Observation: folder(1, 100)}}}); err != nil {
		t.Fatal(err)
	}
	before := record.observation(t, "a/b")
	if before == nil || before.Subtree == nil || before.Subtree.FileCount != 1 {
		t.Fatalf("a/b = %+v, want the first read's folder of one file", before)
	}

	plan := record.begin(t, "scratch", "a")

	published, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(4, 400)}, {Path: "a/b"}}})
	if err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh = %v", err)
	}

	want := []apiv1.UnchangedPath{{Path: "a/b", Reason: apiv1.UnchangedReasonNotReached}}
	if result := published.JSON200; result.UpdatedCount != 1 || result.UnchangedCount != 1 || !slices.Equal(result.Unchanged, want) {
		t.Errorf("completePathRefresh = %d updated, %d unchanged %+v, want 1, 1 and %+v", result.UpdatedCount, result.UnchangedCount, result.Unchanged, want)
	}
	if after := record.observation(t, "a/b"); !reflect.DeepEqual(after, before) {
		t.Errorf("a/b is observed %+v, want %+v kept", after, before)
	}
}
