// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// TestReadOnlyRefusesReadsPastItsBounds asks a read-only server for a usage
// report deeper than it answers, the largest view, and a status view with
// too many tag conditions: each is INVALID_REQUEST naming its parameter,
// and the bounds themselves are answered.
func TestReadOnlyRefusesReadsPastItsBounds(t *testing.T) {
	answered := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) { return "answered", nil }
	middleware := readOnlyMiddleware(newScanGate(1, readOnlyWaiting))
	tags := func(n int) *[]string {
		conditions := make([]string, n)
		for i := range conditions {
			conditions[i] = "area=results"
		}
		return &conditions
	}

	for _, test := range []struct {
		name, operation, field string
		request                any
	}{
		{"depth 3", "GetUsage", "", apiv1.GetUsageRequestObject{Params: apiv1.GetUsageParams{Depth: new(3)}}},
		{"depth 4", "GetUsage", "depth", apiv1.GetUsageRequestObject{Params: apiv1.GetUsageParams{Depth: new(4)}}},
		{"the largest view", "GetUsage", "view", apiv1.GetUsageRequestObject{Params: apiv1.GetUsageParams{Depth: new(0), View: new(apiv1.UsageViewLargest)}}},
		{"16 tags", "GetRecord", "", apiv1.GetRecordRequestObject{Params: apiv1.GetRecordParams{Tag: tags(16)}}},
		{"17 tags", "GetRecord", "tag", apiv1.GetRecordRequestObject{Params: apiv1.GetRecordParams{Tag: tags(17)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := middleware(answered, test.operation)(t.Context(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), test.request)
			var failure *apierr.Error
			switch {
			case test.field == "" && err != nil:
				t.Errorf("refused: %v", err)
			case test.field != "" && (!errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidRequest || failure.Details()["field"] != test.field || !strings.Contains(failure.Message(), "read-only server")):
				t.Errorf("err = %v, want INVALID_REQUEST for %s", err, test.field)
			}
		})
	}
}

// TestReadOnlyReadsAtMostItsScansAtOnce holds one usage report in its read
// and asks another: it waits until the first is done, while a read that is
// no scan goes on.
func TestReadOnlyReadsAtMostItsScansAtOnce(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	held := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
		entered <- struct{}{}
		<-release
		return "answered", nil
	}
	middleware := readOnlyMiddleware(newScanGate(1, readOnlyWaiting))
	read := func(operation string, request any) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := middleware(held, operation)(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), request)
			done <- err
		}()
		return done
	}

	first := read("GetUsage", apiv1.GetUsageRequestObject{})
	<-entered
	second := read("GetFilePatterns", apiv1.GetFilePatternsRequestObject{})
	other := read("GetRecord", apiv1.GetRecordRequestObject{})
	<-entered // the read that is no scan
	select {
	case <-entered:
		t.Fatal("a second scan began while the first was read")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for _, done := range []<-chan error{first, second, other} {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// TestReadOnlyReadsNoHostName reads the record of a server whose record
// has no machine yet: a read-only server answers without asking the host
// its name.
func TestReadOnlyReadsNoHostName(t *testing.T) {
	record := newMachineRecord(t)
	asked := false
	record.backend.Service = storage.New(record.backend.Store, storage.Machine{Hostname: func() (string, error) {
		asked = true
		return "lab-box", nil
	}}, storage.Readers{}, nil, nil)
	record.backend.ReadOnly = true

	answer, err := record.client(t).GetRecordWithResponse(t.Context(), nil)
	if err != nil || answer.JSON200 == nil || answer.JSON200.DefaultMachineSlug != nil || answer.JSON200.OwnMachine != nil {
		t.Fatalf("record = %v %s", err, answer.Body)
	}
	if asked {
		t.Error("a read-only server asked the host its name")
	}
}

// TestReadOnlyWaitsBrieflyForItsTurnToReadInventories holds one read of an
// inventory and asks the others that read one: each waits at most
// scanWait and is then answered UNAVAILABLE. A query of paths without
// groups reads no inventory and does not wait.
func TestReadOnlyWaitsBrieflyForItsTurnToReadInventories(t *testing.T) {
	previous := scanWait
	scanWait = 50 * time.Millisecond
	t.Cleanup(func() { scanWait = previous })
	release := make(chan struct{})
	held := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
		<-release
		return "answered", nil
	}
	answered := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) { return "answered", nil }
	middleware := readOnlyMiddleware(newScanGate(1, readOnlyWaiting))
	call := func(next apiv1.StrictHandlerFunc, operation string, request any) error {
		_, err := middleware(next, operation)(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), request)
		return err
	}

	first := make(chan error, 1)
	go func() { first <- call(held, "GetUsage", apiv1.GetUsageRequestObject{}) }()
	groups := apiv1.QueryPathsRequestObject{Body: &apiv1.PathQuery{Include: &[]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}}}
	for _, test := range []struct {
		operation string
		request   any
	}{
		{"GetFilePatterns", apiv1.GetFilePatternsRequestObject{}},
		{"ListEntries", apiv1.ListEntriesRequestObject{}},
		{"QueryPaths", groups},
		{"QueryPathsGet", apiv1.QueryPathsGetRequestObject{Params: apiv1.QueryPathsGetParams{Include: &[]string{"items", "summary"}}}},
	} {
		// The first may not hold its turn yet: ask until one is refused.
		deadline := time.Now().Add(5 * time.Second)
		for {
			err := call(answered, test.operation, test.request)
			var failure *apierr.Error
			if errors.As(err, &failure) && failure.Code() == apierr.CodeUnavailable {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: err = %v, want UNAVAILABLE while another read holds the turn", test.operation, err)
			}
		}
	}
	if err := call(answered, "QueryPaths", apiv1.QueryPathsRequestObject{Body: &apiv1.PathQuery{}}); err != nil {
		t.Errorf("a query without groups: %v", err)
	}
	record := apiv1.QueryPathsRequestObject{Body: &apiv1.PathQuery{Include: groups.Body.Include, GroupFigures: new(apiv1.PathQueryGroupFiguresRecord)}}
	if err := call(answered, "QueryPaths", record); err != nil {
		t.Errorf("a query of groups from the record alone: %v", err)
	}
	recordGet := apiv1.QueryPathsGetRequestObject{Params: apiv1.QueryPathsGetParams{Include: &[]string{"groups"}, GroupFigures: new(apiv1.QueryPathsGetParamsGroupFigures("record"))}}
	if err := call(answered, "QueryPathsGet", recordGet); err != nil {
		t.Errorf("a GET of groups from the record alone: %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Error(err)
	}
}

// TestReadOnlyRefusesAtOnceWhenTooManyWait holds the one turn and fills
// the one place to wait: the next request that reads an inventory is
// answered UNAVAILABLE at once, not after scanWait.
func TestReadOnlyRefusesAtOnceWhenTooManyWait(t *testing.T) {
	gate := newScanGate(1, 1)
	leave, err := gate.enter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer leave()
	waiter, stop := context.WithCancel(t.Context())
	waited := make(chan error, 1)
	go func() {
		_, err := gate.enter(waiter)
		waited <- err
	}()
	for len(gate.waiting) == 0 {
		time.Sleep(time.Millisecond)
	}

	start := time.Now()
	_, err = gate.enter(t.Context())
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || time.Since(start) > time.Second {
		t.Errorf("err = %v after %v, want UNAVAILABLE at once", err, time.Since(start))
	}
	stop()
	<-waited
}
