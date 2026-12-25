// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/wire"
)

// pushRecord is a record served over HTTP with the Filesystem scratch of
// the machine sandbox, which the server never reads, and the Filesystem
// work of its own machine.
type pushRecord struct {
	client  *apiv1.ClientWithResponses
	url     string
	backend server.Backend
	home    service.Home
}

func newPushRecord(t *testing.T) pushRecord {
	t.Helper()
	home := service.Home(filepath.Join(t.TempDir(), "home"))
	backend, closeRecord, err := service.OpenBackend(t.Context(), home, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeRecord() })
	api := httptest.NewServer(responsecheck.Handler(t, server.NewHandler(backend)))
	t.Cleanup(api.Close)
	client, err := apiclient.Remote(api.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	record := pushRecord{client: client, url: api.URL + "/api/v1", backend: backend, home: home}

	machine, err := client.AddMachineWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"slug": "sandbox"}`))
	if err != nil || machine.JSON201 == nil {
		t.Fatalf("addMachine = %v %v", err, machine)
	}
	record.add(t, `{"kind": "filesystem", "slug": "scratch", "settings": {"path": "/workspace/not-on-the-server", "machine_id": "`+machine.JSON201.Machine.ID+`"}}`)
	record.add(t, `{"kind": "filesystem", "slug": "work", "settings": {"path": "`+filepath.ToSlash(t.TempDir())+`"}}`)
	return record
}

func (record pushRecord) add(t *testing.T, body string) {
	t.Helper()
	added, err := record.client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil || added.JSON201 == nil {
		t.Fatalf("addStorage %s = %v %s", body, err, added.Body)
	}
}

func (record pushRecord) register(t *testing.T, storage string, paths ...string) {
	t.Helper()
	refresh := false
	for _, path := range paths {
		registered, err := record.client.RegisterPathWithResponse(t.Context(), storage, apiv1.CreatePathRequest{Path: path, Refresh: &refresh})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("registerPath %s = %v %s", path, err, registered.Body)
		}
	}
}

func (record pushRecord) begin(t *testing.T, storage, path string) apiv1.PathRefreshPlan {
	t.Helper()
	plan, err := record.client.BeginPathRefreshWithResponse(t.Context(), storage, &apiv1.BeginPathRefreshParams{Path: path})
	if err != nil || plan.JSON200 == nil {
		t.Fatalf("beginPathRefresh %s = %v %s", path, err, plan.Body)
	}
	return *plan.JSON200
}

func (record pushRecord) publish(t *testing.T, path string, body apiv1.CompletePathRefreshRequest) (*apiv1.CompletePathRefreshResponse, error) {
	t.Helper()
	return record.client.CompletePathRefreshWithResponse(t.Context(), "scratch", &apiv1.CompletePathRefreshParams{Path: path}, body)
}

func (record pushRecord) observation(t *testing.T, path string) *apiv1.Observation {
	t.Helper()
	got, err := record.client.GetPathWithResponse(t.Context(), "scratch", &apiv1.GetPathParams{Path: path})
	if err != nil || got.JSON200 == nil {
		t.Fatalf("getPath %s = %v", path, err)
	}
	return got.JSON200.Observation
}

// failure is the code and details of a refusal.
func failure(t *testing.T, err error) (string, map[string]any) {
	t.Helper()
	var refused *apierr.Error
	if !errors.As(err, &refused) {
		t.Fatalf("answered %v, want a refusal", err)
	}
	return string(refused.Code()), refused.Details()
}

func folder(files int64, size int64) *apiv1.PathReadObservation {
	return &apiv1.PathReadObservation{
		Kind:       apiv1.ObservedKindDirectory,
		Coverage:   apiv1.CoverageFull,
		Subtree:    &apiv1.SubtreeFacts{FileCount: files, SizeBytes: &size, AllocatedBytes: &size},
		Exclusions: &apiv1.Exclusions{},
	}
}

func folderFound(path string, files, size int64) apiv1.PathReadResult {
	return apiv1.PathReadResult{Path: path, Reached: true, Observation: folder(files, size)}
}

func absent() *apiv1.PathReadObservation {
	return &apiv1.PathReadObservation{Kind: apiv1.ObservedKindAbsent, Coverage: apiv1.CoverageFull}
}

// TestPathRefreshPublishesAsALiveRead captures a folder of a Filesystem of
// another machine with a registered path under it, and publishes what a
// reader there found: the folder gets its figures and the path under it,
// found nowhere by a read that left nothing out, is absent, both live and
// observed when the server received the read. A read stopped before it
// found anything leaves both as they were (not_reached), as does one that
// cannot say what is at the path under it (blocked); and with
// require_full a truncated folder publishes nothing.
func TestPathRefreshPublishesAsALiveRead(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a", "a/b")

	plan := record.begin(t, "scratch", "a")
	if strings.Join(plan.Paths, ",") != "a,a/b" || plan.Target.Path != "a" || !plan.ExpiresAt.Equal(plan.BeganAt.Add(24*time.Hour)) {
		t.Fatalf("plan = %+v, want a and a/b, expiring a day after it began", plan)
	}
	before := time.Now().Truncate(time.Microsecond) // an answered time holds microseconds
	published, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{
		PlanToken: plan.PlanToken, Paths: plan.Paths,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}, {Path: "a/b", Reached: true, Observation: absent()}},
	})
	if err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh = %v", err)
	}
	result := *published.JSON200
	if result.Source != apiv1.SourceLive || result.UpdatedCount != 2 || result.UnchangedCount != 0 || result.ObservedAt.Before(before) || result.Registration == nil {
		t.Errorf("completePathRefresh = %+v, want 2 updated, live, observed now", result)
	}
	if got := record.observation(t, "a"); got == nil || got.Kind != apiv1.ObservedKindDirectory || got.Source != apiv1.SourceLive || got.Subtree.FileCount != 3 || *got.Subtree.SizeBytes != 300 {
		t.Errorf("a = %+v, want the folder's figures", got)
	}
	if got := record.observation(t, "a/b"); got == nil || got.Kind != apiv1.ObservedKindAbsent {
		t.Errorf("a/b = %+v, want absent", got)
	}

	// A read that found nothing at the path named left something out.
	stopped := record.begin(t, "scratch", "a")
	kept, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: stopped.PlanToken, Paths: stopped.Paths, Results: []apiv1.PathReadResult{}})
	if err != nil || kept.JSON200 == nil || kept.JSON200.UpdatedCount != 0 || kept.JSON200.UnchangedCount != 2 || kept.JSON200.Unchanged[1].Reason != apiv1.UnchangedReasonNotReached {
		t.Errorf("completePathRefresh of no result = %v %+v, want both kept as not_reached", err, kept)
	}

	blocked := true
	partial := record.begin(t, "scratch", "a")
	kept, err = record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: partial.PlanToken, Paths: partial.Paths,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(4, 400)}, {Path: "a/b", Blocked: &blocked}}})
	if err != nil || kept.JSON200 == nil || kept.JSON200.UpdatedCount != 1 || kept.JSON200.Unchanged[0].Path != "a/b" || kept.JSON200.Unchanged[0].Reason != apiv1.UnchangedReasonNotReached {
		t.Errorf("completePathRefresh of a blocked path = %v %+v, want a/b kept as not_reached", err, kept)
	}

	full := true
	truncated := folder(5, 500)
	truncated.Coverage = apiv1.CoverageTruncated
	whole := record.begin(t, "scratch", "a")
	_, err = record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: whole.PlanToken, Paths: whole.Paths, RequireFull: &full,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: truncated}, {Path: "a/b", Reached: true, Observation: absent()}}})
	if code, details := failure(t, err); code != "INCOMPLETE_COVERAGE" || details["reason"] != "require_full" {
		t.Errorf("completePathRefresh with require_full of a truncated folder = %s %v, want INCOMPLETE_COVERAGE", code, details)
	}
	if got := record.observation(t, "a"); got.Subtree.FileCount != 4 {
		t.Errorf("a = %+v after a refused read, want the 4 files it had", got.Subtree)
	}
}

// TestPathRefreshRefusesAPathRegisteredWhileItRead publishes a read after a
// path was registered under the path named since its plan: it is
// PATH_REFRESH_CONFLICT and publishes nothing, and the same read with
// allow_new_registrations keeps that path as not_reached and publishes the rest.
func TestPathRefreshRefusesAPathRegisteredWhileItRead(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	plan := record.begin(t, "scratch", "a")
	record.register(t, "scratch", "a/new")

	// A read that left something out, by a truncated folder or no result
	// at all, is refused too: it was not asked about the new path either.
	truncated := folder(1, 100)
	truncated.Coverage, truncated.UnreadEntriesOnly = apiv1.CoverageTruncated, new(int64(1))
	truncated.Exclusions.PermissionDenied = 1
	for name, results := range map[string][]apiv1.PathReadResult{
		"a full read":        {{Path: "a", Reached: true, Observation: folder(1, 100)}},
		"a truncated folder": {{Path: "a", Reached: true, Observation: truncated}},
		"no results":         {},
	} {
		_, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results})
		if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "path_registered" || details["path"] != "a" {
			t.Errorf("completePathRefresh of %s = %s %v, want PATH_REFRESH_CONFLICT path_registered", name, code, details)
		}
	}
	if got := record.observation(t, "a"); got != nil {
		t.Errorf("a = %+v after a refused read, want none", got)
	}

	body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths,
		Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(1, 100)}}}
	keep := true
	body.AllowNewRegistrations = &keep
	kept, err := record.publish(t, "a", body)
	if err != nil || kept.JSON200 == nil || kept.JSON200.UpdatedCount != 1 || len(kept.JSON200.Unchanged) != 1 ||
		kept.JSON200.Unchanged[0].Path != "a/new" || kept.JSON200.Unchanged[0].Reason != apiv1.UnchangedReasonNotReached {
		t.Errorf("completePathRefresh with allow_new_registrations = %v %+v, want a/new kept as not_reached", err, kept)
	}
}

// TestPathRefreshRefusals sends what beginPathRefresh and completePathRefresh
// refuse: a storage the server reads itself or that no client reads,
// the root, a path not registered, a Filesystem whose live listing is
// off, a plan changed, made for another path or storage, or given
// other paths, and results that break their rules, which are refused
// with 400 and never reach the record.
func TestPathRefreshRefusals(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a", "a/b")
	record.register(t, "work", "w")
	record.add(t, `{"slug": "archive", "kind": "bucket", "protocol": "s3", "reader": "server", "settings": {"bucket": "example-archive", "region": "eu-west-1"}}`)

	for _, test := range []struct {
		name, storage, path, code, key string
		value                          any
	}{
		{"own machine", "work", "w", "INVALID_REQUEST", "field", "storage"},
		{"a Bucket", "archive", "x", "INVALID_REQUEST", "field", "storage"},
		{"the root", "scratch", "", "INVALID_REQUEST", "field", "path"},
		{"not registered", "scratch", "c", "PATH_NOT_REGISTERED", "path", "c"},
		{"unknown storage", "missing", "a", "STORAGE_NOT_FOUND", "storage", "missing"},
	} {
		_, err := record.client.BeginPathRefreshWithResponse(t.Context(), test.storage, &apiv1.BeginPathRefreshParams{Path: test.path})
		if code, details := failure(t, err); code != test.code || details[test.key] != test.value {
			t.Errorf("beginPathRefresh of %s = %s %v, want %s with %s %v", test.name, code, details, test.code, test.key, test.value)
		}
	}

	plan := record.begin(t, "scratch", "a")
	other := record.begin(t, "scratch", "a/b")
	results := []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(1, 1)}, {Path: "a/b", Reached: true, Observation: absent()}}
	size, negative, zero := int64(1), int64(-1), int64(0)
	year0 := apiv1.Timestamp{Time: time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)}
	withObservation := func(observation *apiv1.PathReadObservation) []apiv1.PathReadResult {
		return []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: observation}, results[1]}
	}
	for _, test := range []struct {
		name    string
		plan    string
		paths   []string
		results []apiv1.PathReadResult
		code    string
		field   string
	}{
		{"a changed plan", plan.PlanToken + "x", plan.Paths, results, "INVALID_REQUEST", "plan_token"},
		{"no plan", "nonsense", plan.Paths, results, "INVALID_REQUEST", "plan_token"},
		{"another path's plan", other.PlanToken, plan.Paths, results, "INVALID_REQUEST", "plan_token"},
		{"other paths", plan.PlanToken, []string{"a"}, results[:1], "INVALID_REQUEST", "paths"},
		{"too few results", plan.PlanToken, plan.Paths, results[:1], "INVALID_REQUEST", "results"},
		{"results out of order", plan.PlanToken, plan.Paths, []apiv1.PathReadResult{results[1], results[0]}, "INVALID_REQUEST", "results[0].path"},
		{"reached without an observation", plan.PlanToken, plan.Paths, []apiv1.PathReadResult{{Path: "a", Reached: true}, results[1]}, "INVALID_REQUEST", "results[0].observation"},
		{"an observation not reached", plan.PlanToken, plan.Paths, []apiv1.PathReadResult{{Path: "a", Observation: folder(1, 1)}, results[1]}, "INVALID_REQUEST", "results[0].observation"},
		{"a Bucket's kind", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindObject, Coverage: apiv1.CoverageFull, Entry: &apiv1.EntryFacts{SizeBytes: &size}}), "INVALID_REQUEST", "results[0].observation.kind"},
		{"a file without its length", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindFile, Coverage: apiv1.CoverageFull, Entry: &apiv1.EntryFacts{AllocatedBytes: &size}}), "INVALID_REQUEST", "results[0].observation.entry.size_bytes"},
		{"a folder without a subtree", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindDirectory, Coverage: apiv1.CoverageFull}), "INVALID_REQUEST", "results[0].observation"},
		{"absent and truncated", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindAbsent, Coverage: apiv1.CoverageTruncated}), "INVALID_REQUEST", "results[0].observation.coverage"},
		{"a negative count", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindDirectory, Coverage: apiv1.CoverageFull, Subtree: &apiv1.SubtreeFacts{FileCount: negative, SizeBytes: &size}, Exclusions: &apiv1.Exclusions{}}), "INVALID_REQUEST", "results[0].observation.subtree.file_count"},
		{"a negative exclusion", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindDirectory, Coverage: apiv1.CoverageFull, Subtree: &apiv1.SubtreeFacts{SizeBytes: &size}, Exclusions: &apiv1.Exclusions{IoError: negative}}), "INVALID_REQUEST", "results[0].observation.exclusions"},
		{"unread entries beside full", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindDirectory, Coverage: apiv1.CoverageFull, UnreadEntriesOnly: &size, Subtree: &apiv1.SubtreeFacts{SizeBytes: &size}, Exclusions: &apiv1.Exclusions{}}), "INVALID_REQUEST", "results[0].observation.unread_entries_only"},
		{"a time of the year 0", plan.PlanToken, plan.Paths, withObservation(&apiv1.PathReadObservation{Kind: apiv1.ObservedKindFile, Coverage: apiv1.CoverageFull, Entry: &apiv1.EntryFacts{SizeBytes: &zero, LastModifiedAt: &year0}}), "INVALID_REQUEST", "results[0].observation.entry.last_modified_at"},
	} {
		_, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: test.plan, Paths: test.paths, Results: test.results})
		if code, details := failure(t, err); code != test.code || details["field"] != test.field {
			t.Errorf("completePathRefresh of %s = %s %v, want %s with field %s", test.name, code, details, test.code, test.field)
		}
	}

	for _, body := range []string{
		`{"plan_token": "` + plan.PlanToken + `", "paths": ["a", "a/b"], "results": null}`,
		`{"plan_token": "` + plan.PlanToken + `", "paths": ["a", "a/b"], "results": [], "left_out": true}`,
		`{"plan_token": "` + plan.PlanToken + `", "paths": ["a", "a/b"], "results": [{"path": "a", "reached": true, "observation": {"kind": "directory", "coverage": "full", "subtree": {"file_count": 1, "size_bytes": 1, "allocated_bytes": 1, "unsized_files": 0, "unmeasured_entries": 0, "last_modified_at": null, "bytes": 1}, "exclusions": null}}, {"path": "a/b", "reached": false}]}`,
	} {
		response, err := http.Post(record.url+"/storage/scratch/path/refresh/complete?path=a", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusBadRequest {
			t.Errorf("completePathRefresh of %s = %d, want 400", body, response.StatusCode)
		}
	}
	if got := record.observation(t, "a"); got != nil {
		t.Errorf("a = %+v after refused reads, want none", got)
	}

	if patched, err := record.client.UpdateStorageWithApplicationMergePatchPlusJSONBodyWithResponse(t.Context(), "scratch", nil, apiv1.StoragePatch{LiveListing: wire.Of(false)}); err != nil || patched.JSON200 == nil {
		t.Fatalf("updateStorage = %v", err)
	}
	_, err := record.client.BeginPathRefreshWithResponse(t.Context(), "scratch", &apiv1.BeginPathRefreshParams{Path: "a"})
	if code, details := failure(t, err); code != "INVENTORY_REQUIRED" || details["reason"] != "live_listing_off" {
		t.Errorf("beginPathRefresh with live listing off = %s %v, want INVENTORY_REQUIRED live_listing_off", code, details)
	}
	_, err = record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: results})
	if code, details := failure(t, err); code != "INVENTORY_REQUIRED" || details["reason"] != "live_listing_off" {
		t.Errorf("completePathRefresh with live listing off = %s %v, want INVENTORY_REQUIRED live_listing_off", code, details)
	}
}

// TestPathRefreshPlanExpires refuses a plan past its day with
// PATH_REFRESH_CONFLICT, and one made by another server process, whose key it
// does not have, as no plan.
func TestPathRefreshPlanExpires(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	clock := &setClock{}
	record.backend.Refresher = record.refresherBy(clock.now)
	served, _ := record.bound(t, server.HandlerLimits{})
	plan := served.begin(t, "scratch", "a")
	body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{}}

	clock.set(plan.ExpiresAt.Time)
	_, err := served.publish(t, "a", body)
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "expired" {
		t.Errorf("completePathRefresh of an expired plan = %s %v, want PATH_REFRESH_CONFLICT expired", code, details)
	}

	restarted := httptest.NewServer(responsecheck.Handler(t, server.NewHandler(record.backend)))
	t.Cleanup(restarted.Close)
	client, err := apiclient.Remote(restarted.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.CompletePathRefreshWithResponse(t.Context(), "scratch", &apiv1.CompletePathRefreshParams{Path: "a"}, body)
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_unknown" {
		t.Errorf("completePathRefresh to another server process = %s %v, want PATH_REFRESH_CONFLICT plan_unknown", code, details)
	}
}

// TestPathRefreshPlanPublishesOnce publishes a read, then a later read of
// the same path, and then the first read again: a plan publishes once,
// so the replay is PATH_REFRESH_CONFLICT, plan_used, and the later read's figures
// stay. A refused publication spends no plan.
func TestPathRefreshPlanPublishesOnce(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	first := record.begin(t, "scratch", "a")
	body := apiv1.CompletePathRefreshRequest{PlanToken: first.PlanToken, Paths: first.Paths, Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}}}
	if _, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: first.PlanToken, Paths: []string{"other"}, Results: body.Results}); err == nil {
		t.Fatal("completePathRefresh with other paths was published")
	}
	if published, err := record.publish(t, "a", body); err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh = %v", err)
	}

	later := record.begin(t, "scratch", "a")
	if published, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: later.PlanToken, Paths: later.Paths, Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(5, 500)}}}); err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh of the later read = %v", err)
	}

	// Base64 decoding skips line breaks and ignores the unused bits of the
	// last character: each spelling of the token is the same plan.
	token := body.PlanToken
	last := strings.LastIndexByte(alphabet, token[len(token)-1])
	for _, spelling := range []string{token, token + "\n", token[:10] + "\r\n" + token[10:], token[:len(token)-1] + string(alphabet[last^1])} {
		replay := body
		replay.PlanToken = spelling
		_, err := record.publish(t, "a", replay)
		if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
			t.Errorf("completePathRefresh of a plan published, spelled %q = %s %v, want PATH_REFRESH_CONFLICT plan_used", spelling, code, details)
		}
	}
	if got := record.observation(t, "a"); got == nil || got.Subtree.FileCount != 5 {
		t.Errorf("a = %+v after the replay, want the later read's 5 files", got)
	}
}

// alphabet is base64url's, in the order of the values its characters
// encode.
const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// TestPathRefreshPlansBegunAtOneInstantAreTwo begins a path twice by a clock
// that stands still: the two tokens differ, and each plan completes once.
func TestPathRefreshPlansBegunAtOneInstantAreTwo(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	clock := &setClock{}
	clock.set(time.Now())
	record.backend.Refresher = record.refresherBy(clock.now)
	served, _ := record.bound(t, server.HandlerLimits{})
	first, second := served.begin(t, "scratch", "a"), served.begin(t, "scratch", "a")
	if first.PlanToken == second.PlanToken {
		t.Error("beginPathRefresh gave two plans one token")
	}

	for index, plan := range []apiv1.PathRefreshPlan{first, second} {
		body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{}}
		if _, err := served.publish(t, "a", body); err != nil {
			t.Errorf("completePathRefresh of plan %d = %v, want it published", index+1, err)
		}
		if _, err := served.publish(t, "a", body); err == nil {
			t.Errorf("completePathRefresh of plan %d again was published, want PATH_REFRESH_CONFLICT plan_used", index+1)
		} else if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
			t.Errorf("completePathRefresh of plan %d again = %s %v, want PATH_REFRESH_CONFLICT plan_used", index+1, code, details)
		}
	}
}

// TestPathRefreshOnAReadOnlyServer refuses both operations with READ_ONLY.
func TestPathRefreshOnAReadOnlyServer(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	plan := record.begin(t, "scratch", "a")
	backend := record.backend
	backend.ReadOnly = true
	api := httptest.NewServer(responsecheck.Handler(t, server.NewHandler(backend)))
	t.Cleanup(api.Close)
	client, err := apiclient.Remote(api.URL+"/api/v1", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.BeginPathRefreshWithResponse(t.Context(), "scratch", &apiv1.BeginPathRefreshParams{Path: "a"})
	if code, _ := failure(t, err); code != "READ_ONLY" {
		t.Errorf("beginPathRefresh of a read-only server = %s, want READ_ONLY", code)
	}
	_, err = client.CompletePathRefreshWithResponse(t.Context(), "scratch", &apiv1.CompletePathRefreshParams{Path: "a"},
		apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{}})
	if code, _ := failure(t, err); code != "READ_ONLY" {
		t.Errorf("completePathRefresh of a read-only server = %s, want READ_ONLY", code)
	}
}

// TestPathRefreshCompleteTakesJSONOnly sends a non-JSON media type to
// completePathRefresh and verifies it is refused before reading the body.
func TestPathRefreshCompleteTakesJSONOnly(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	response, err := http.Post(record.url+"/storage/scratch/path/refresh/complete?path=a", "application/x-tar", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	refusal := decodeRefusal(response)
	if response.StatusCode != http.StatusBadRequest || refusal.Message != "expected Content-Type application/json" {
		t.Errorf("completePathRefresh of another media type = %d %+v, want 400 expected Content-Type application/json", response.StatusCode, refusal)
	}
}

// TestPathRefreshChecksItsCompletionBody sends bodies completePathRefresh
// refuses, including missing or null required fields in subtree and exclusions.
// The path keeps the figures it had, and the plan still completes.
func TestPathRefreshChecksItsCompletionBody(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	before := record.begin(t, "scratch", "a")
	if published, err := record.publish(t, "a", apiv1.CompletePathRefreshRequest{PlanToken: before.PlanToken, Paths: before.Paths, Results: []apiv1.PathReadResult{folderFound("a", 3, 300)}}); err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh = %v", err)
	}
	plan := record.begin(t, "scratch", "a")
	start := `{"plan_token": "` + plan.PlanToken + `", "paths": ["a"], `
	const (
		subtree    = `"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 1, "last_modified_at": null`
		exclusions = `"permission_denied": 0, "nested_mount": 0, "symlink": 0, "over_budget": 0, "io_error": 0`
	)
	found := func(subtree, exclusions string) string {
		return `{"path": "a", "reached": true, "observation": {"kind": "directory", "coverage": "full", "subtree": {` + subtree + `}, "exclusions": {` + exclusions + `}}}`
	}
	folderOf := func(subtree, exclusions string) string {
		return start + `"results": [` + found(subtree, exclusions) + `]}`
	}
	for _, test := range []struct {
		publication string
		field       any
	}{
		{start + `"results": [], "extra": 1}`, "extra"},
		{start + `"results": [{"path": 1, "reached": false}]}`, "results"},
		{start + `"results": [], "results": []}`, "results"},
		{`{"plan_token": "` + plan.PlanToken + `", "paths": ["a"]}`, "results"},
		{start + `"results": [`, nil},

		{folderOf(`"size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.file_count"},
		{folderOf(`"file_count": null, "size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.file_count"},
		{folderOf(`"file_count": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.size_bytes"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "unsized_files": 0, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.allocated_bytes"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.unsized_files"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unsized_files": null, "unmeasured_entries": 1, "last_modified_at": null`, exclusions), "results[0].observation.subtree.unsized_files"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "last_modified_at": null`, exclusions), "results[0].observation.subtree.unmeasured_entries"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": null, "last_modified_at": null`, exclusions), "results[0].observation.subtree.unmeasured_entries"},
		{folderOf(`"file_count": 1, "size_bytes": 1, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 1`, exclusions), "results[0].observation.subtree.last_modified_at"},
		{folderOf(subtree, `"nested_mount": 0, "symlink": 0, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.permission_denied"},
		{folderOf(subtree, `"permission_denied": null, "nested_mount": 0, "symlink": 0, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.permission_denied"},
		{folderOf(subtree, `"permission_denied": 0, "symlink": 0, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.nested_mount"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": null, "symlink": 0, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.nested_mount"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.symlink"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "symlink": null, "over_budget": 0, "io_error": 0`), "results[0].observation.exclusions.symlink"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "symlink": 0, "io_error": 0`), "results[0].observation.exclusions.over_budget"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "symlink": 0, "over_budget": null, "io_error": 0`), "results[0].observation.exclusions.over_budget"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "symlink": 0, "over_budget": 0`), "results[0].observation.exclusions.io_error"},
		{folderOf(subtree, `"permission_denied": 0, "nested_mount": 0, "symlink": 0, "over_budget": 0, "io_error": null`), "results[0].observation.exclusions.io_error"},
		{start + `"results": [{"path": "a", "reached": false}, ` + found(`"file_count": null`, exclusions) + `]}`, "results[1].observation.subtree.file_count"},
	} {
		response, err := http.Post(record.url+"/storage/scratch/path/refresh/complete?path=a", "application/json", strings.NewReader(test.publication))
		if err != nil {
			t.Fatal(err)
		}
		alone := decodeRefusal(response)
		if response.StatusCode != http.StatusBadRequest || alone.Code != "INVALID_REQUEST" || alone.Details["field"] != test.field {
			t.Fatalf("completePathRefresh of the body %s = %d %+v, want 400 INVALID_REQUEST field %v", test.publication, response.StatusCode, alone, test.field)
		}
	}

	if got := record.observation(t, "a"); got.Subtree.FileCount != 3 || *got.Subtree.SizeBytes != 300 {
		t.Errorf("a = %+v after refused reads, want the 3 files of 300 bytes it had", got.Subtree)
	}
	response, err := http.Post(record.url+"/storage/scratch/path/refresh/complete?path=a", "application/json", strings.NewReader(folderOf(subtree, exclusions)))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if got := record.observation(t, "a"); response.StatusCode != http.StatusOK || got.Subtree.FileCount != 1 || got.Subtree.AllocatedBytes != nil || got.Subtree.LastModifiedAt != nil {
		t.Errorf("completePathRefresh of every member, null where nullable = %d, a = %+v, want 200 and its 1 file", response.StatusCode, got.Subtree)
	}
}
