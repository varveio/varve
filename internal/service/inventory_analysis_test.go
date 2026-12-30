// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

const analyzeArchive = "/api/v1/storage/archive/inventories/analyze"

// analysisFixture is a record whose Bucket archive has a listing of two parts in
// use, kept in place in the object store remote.
func analysisFixture(t *testing.T) (fixture commitFixture, remote *swathtest.FakeS3, id string) {
	t.Helper()
	remote = swathtest.ServeS3(t, swathtest.Dataset(t, swathtest.S3Objects))
	fixture = newLocationFixture(t)
	id = committed(t, fixture.record.Handler, datasetsRun, nil, true)["id"].(string)
	return fixture, remote, id
}

// analysisIn is the analysis of inventory, which must be of the inventory id and
// have the status want.
func analysisIn(t *testing.T, inventory map[string]any, id, want string) map[string]any {
	t.Helper()
	analysis, _ := inventory["analysis"].(map[string]any)
	if inventory["id"] != id || analysis["status"] != want {
		t.Fatalf("the inventory = %v, want %s with an analysis %s", inventory, id, want)
	}
	return analysis
}

// analyzeHeld starts an analysis with body whose read of the listing's second
// part waits, and answers once it does.
func analyzeHeld(t *testing.T, fixture commitFixture, remote *swathtest.FakeS3, id, body string) {
	t.Helper()
	remote.HoldPart("data/part-00001.parquet")
	answer := mustCall(t, fixture.record.Handler, http.MethodPost, analyzeArchive, body, http.StatusOK)
	analysis := analysisIn(t, answer["inventory"].(map[string]any), id, "running")
	if answer["changed"] != true || analysis["started_at"] == nil || analysis["result"] != nil || analysis["error"] != nil {
		t.Fatalf("analyzeInventory = %v, want one that has started and not ended", answer)
	}
	<-remote.Held()
}

// analysisEnded is the analysis of the inventory id once it has ended.
func analysisEnded(t *testing.T, handler http.Handler, id string) map[string]any {
	t.Helper()
	var analysis map[string]any
	swathtest.Poll(t, "the analysis of "+id, func() bool {
		analysis, _ = mustCall(t, handler, http.MethodGet, "/api/v1/inventories/"+id, "", http.StatusOK)["analysis"].(map[string]any)
		return analysis["status"] != "running" && analysis["status"] != "canceling"
	})
	return analysis
}

// TestAnAnalysisIsAnsweredWhileItReads holds an analysis midway through its
// listing. The request was answered before that. The inventory tells how much
// was read, the same request joins the analysis and any other is refused. Once
// it has ended, the inventory has its result, and a request starts another.
func TestAnAnalysisIsAnsweredWhileItReads(t *testing.T) {
	fixture, remote, id := analysisFixture(t)
	handler := fixture.record.Handler
	const body = `{"register_min_objects": 100, "register_parents": false}`
	analyzeHeld(t, fixture, remote, id, body)

	var progress map[string]any
	swathtest.Poll(t, "the wait for progress", func() bool {
		inventory := mustCall(t, handler, http.MethodGet, "/api/v1/inventories/"+id, "", http.StatusOK)
		progress, _ = analysisIn(t, inventory, id, "running")["progress"].(map[string]any)
		return progress["entry_count"] == 1050.0
	})
	if bytes, _ := progress["size_bytes"].(float64); bytes <= 0 || progress["updated_at"] == nil {
		t.Errorf("progress = %v, want the bytes of the first part and when it was read", progress)
	}

	repeat := mustCall(t, handler, http.MethodPost, analyzeArchive, body, http.StatusOK)
	analysisIn(t, repeat["inventory"].(map[string]any), id, "running")
	if repeat["changed"] != false {
		t.Errorf("the same request = %v, want it unchanged", repeat)
	}
	status, answer := call(t.Context(), t, handler, http.MethodPost, analyzeArchive, "application/json", `{"register_min_objects": 200}`)
	wantRefusal(t, status, answer, http.StatusConflict, "INVENTORY_IN_PROGRESS", map[string]any{"storage_id": fixture.id, "inventory_id": id})

	remote.Release()
	analysis := analysisEnded(t, handler, id)
	result, _ := analysis["result"].(map[string]any)
	if analysis["status"] != "completed" || result["inventory_id"] != id || analysis["progress"] != nil || analysis["error"] != nil {
		t.Fatalf("the analysis ended as %v, want it completed with its result", analysis)
	}
	if again := mustCall(t, handler, http.MethodPost, analyzeArchive, body, http.StatusOK); again["changed"] != true {
		t.Errorf("a request after the end = %v, want another analysis", again)
	}
	analysisEnded(t, handler, id)
}

// TestAnAnalysisIsFollowedByItsID starts an analysis, and another with other
// options once it has ended. A client that asks for the first by its ID is
// answered with its result, and any other with the second. So is one that asks
// for an analysis that the server does not keep.
func TestAnAnalysisIsFollowedByItsID(t *testing.T) {
	fixture, remote, id := analysisFixture(t)
	handler := fixture.record.Handler
	analysisOf := func(inventory any) map[string]any {
		analysis, _ := inventory.(map[string]any)["analysis"].(map[string]any)
		return analysis
	}
	shown := func(query string) map[string]any {
		t.Helper()
		return analysisOf(mustCall(t, handler, http.MethodGet, "/api/v1/inventories/"+id+query, "", http.StatusOK))
	}
	first := analysisOf(mustCall(t, handler, http.MethodPost, analyzeArchive, `{"register_min_objects": 100}`, http.StatusOK)["inventory"])["id"].(string)
	analysisEnded(t, handler, id)
	analyzeHeld(t, fixture, remote, id, `{"register_min_objects": 200}`)
	joined := mustCall(t, handler, http.MethodPost, analyzeArchive, `{"register_min_objects": 200}`, http.StatusOK)
	second := analysisOf(joined["inventory"])["id"].(string)
	if joined["changed"] != false || second == first {
		t.Errorf("the second request again = %v, want the ID of the second analysis", joined)
	}

	followed := shown("?analysis=" + first)
	result, _ := followed["result"].(map[string]any)
	automatic, _ := result["automatic"].(map[string]any)
	if followed["id"] != first || followed["status"] != "completed" || automatic["register_min_objects"] != 100.0 {
		t.Errorf("the first analysis reads %v, want it completed with its own result", followed)
	}
	for _, query := range []string{"", "?analysis=" + second, "?analysis=ana_d6jgb1gfctc5g3p2m7l0"} {
		if other := shown(query); other["id"] != second || other["status"] != "running" {
			t.Errorf("getInventory%s shows the analysis %v, want %s, running", query, other, second)
		}
	}
	status, answer := call(t.Context(), t, handler, http.MethodGet, "/api/v1/inventories/"+id+"?analysis="+id, "", "")
	wantRefusal(t, status, answer, http.StatusBadRequest, "INVALID_REQUEST", map[string]any{"field": "analysis"})
	remote.Release()
	analysisEnded(t, handler, id)
}

// TestAnAnalysisThatIsCanceled stops an analysis midway, which leaves the
// inventory in use and stores no totals.
func TestAnAnalysisThatIsCanceled(t *testing.T) {
	fixture, remote, id := analysisFixture(t)
	handler := fixture.record.Handler
	before := storedPaths(t, handler)
	analyzeHeld(t, fixture, remote, id, `{"register_min_objects": 100}`)

	canceled := mustCall(t, handler, http.MethodPost, "/api/v1/inventories/"+id+"/cancel", "", http.StatusOK)
	inventory := canceled["inventory"].(map[string]any)
	if canceled["changed"] != true || inventory["status"] != "completed" || inventory["cancel_requested_at"] != nil {
		t.Errorf("cancelInventory = %v, want only the analysis canceled", canceled)
	}
	if analysis := analysisEnded(t, handler, id); analysis["status"] != "canceled" || analysis["result"] != nil || analysis["error"] != nil {
		t.Errorf("the analysis ended as %v, want it canceled", analysis)
	}
	if after := storedPaths(t, handler); !slices.Equal(after, before) {
		t.Errorf("the canceled analysis left the paths %q, want %q", after, before)
	}
	if again := mustCall(t, handler, http.MethodPost, "/api/v1/inventories/"+id+"/cancel", "", http.StatusOK); again["changed"] != false {
		t.Errorf("another cancel = %v, want nothing to cancel", again)
	}
}

// storedPaths are the paths registered in the Bucket archive, by any rule.
func storedPaths(t *testing.T, handler http.Handler) []string {
	t.Helper()
	var paths []string
	for _, item := range mustCall(t, handler, http.MethodGet, "/api/v1/storage/archive/paths?include_automatic=true", "", http.StatusOK)["items"].([]any) {
		paths = append(paths, item.(map[string]any)["path"].(string))
	}
	return paths
}

// TestAServerThatStopsDuringAnAnalysis reads the inventory from the server that
// stops, and from the next one, which knows of no analysis and makes one when
// asked.
func TestAServerThatStopsDuringAnAnalysis(t *testing.T) {
	fixture, remote, id := analysisFixture(t)
	analyzeHeld(t, fixture, remote, id, "")
	if err := fixture.record.backend.Lister.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if analysis := analysisEnded(t, fixture.record.Handler, id); analysis["status"] != "interrupted" || analysis["result"] != nil {
		t.Errorf("the analysis ended as %v, want it interrupted", analysis)
	}
	remote.Release()

	reopened, closeRecord, err := OpenBackendWith(t.Context(), fixture.record.home, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = closeRecord() }()
	next := NewAPIHandler(reopened)
	inventory := mustCall(t, next, http.MethodGet, "/api/v1/inventories/"+id, "", http.StatusOK)
	if analysis, found := inventory["analysis"]; !found || analysis != nil || inventory["in_use"] != true {
		t.Errorf("the next server shows %v, want it in use with no analysis known", inventory)
	}
	mustCall(t, next, http.MethodPost, analyzeArchive, "", http.StatusOK)
	if analysis := analysisEnded(t, next, id); analysis["status"] != "completed" {
		t.Errorf("the analysis on the next server ended as %v, want it completed", analysis)
	}
}

// TestAnAnalysisThatFails reads a listing whose files the store refuses. The
// failure is the analysis's, with the error that reading the listing gives, and
// the inventory stays completed.
func TestAnAnalysisThatFails(t *testing.T) {
	fixture, remote, id := analysisFixture(t)
	remote.DenyAll(`<Error><Code>AccessDenied</Code></Error>`, true)
	mustCall(t, fixture.record.Handler, http.MethodPost, analyzeArchive, "", http.StatusOK)
	analysis := analysisEnded(t, fixture.record.Handler, id)
	failure, _ := analysis["error"].(map[string]any)
	if analysis["status"] != "failed" || analysis["result"] != nil || failure["code"] != "INVENTORY_NOT_USABLE" ||
		!reflect.DeepEqual(failure["details"], map[string]any{"storage_id": fixture.id, "inventory_id": id, "reason": "unreadable"}) {
		t.Errorf("the analysis ended as %v, want it failed for a listing that cannot be read", analysis)
	}
	if inventory := mustCall(t, fixture.record.Handler, http.MethodGet, "/api/v1/inventories/"+id, "", http.StatusOK); inventory["status"] != "completed" || inventory["error"] != nil {
		t.Errorf("the inventory = %v, want it completed still", inventory)
	}
}
