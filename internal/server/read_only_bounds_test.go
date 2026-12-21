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
	"github.com/varveio/varve/internal/teststorage"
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

// admittedRead is a handler that takes its turn among the reads of
// inventories itself, as a file pattern summary does once it reads the
// files of one, then answers as next does.
func admittedRead(next apiv1.StrictHandlerFunc) apiv1.StrictHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
		admit := inventoryReadAdmission(ctx)
		if admit == nil {
			return nil, errors.New("no turn to take")
		}
		leave, err := admit(ctx)
		if err != nil {
			return nil, err
		}
		defer leave()
		return next(ctx, w, r, request)
	}
}

// TestReadOnlyReadsAtMostItsScansAtOnce holds one usage report in its read
// and asks another, and a file pattern summary that reads files: each
// waits until the first is done, while a read that is no scan goes on, and
// so does a summary that reads no file, as a stored answer or the refusal
// of a large path do.
func TestReadOnlyReadsAtMostItsScansAtOnce(t *testing.T) {
	entered, release := make(chan struct{}, 4), make(chan struct{})
	held := func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
		entered <- struct{}{}
		<-release
		return "answered", nil
	}
	middleware := readOnlyMiddleware(newScanGate(1, readOnlyWaiting))
	read := func(next apiv1.StrictHandlerFunc, operation string, request any) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := middleware(next, operation)(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), request)
			done <- err
		}()
		return done
	}

	first := read(held, "GetUsage", apiv1.GetUsageRequestObject{})
	<-entered
	second := read(held, "GetUsage", apiv1.GetUsageRequestObject{})
	summary := read(admittedRead(held), "GetPathPatterns", apiv1.GetPathPatternsRequestObject{})
	other := read(held, "GetRecord", apiv1.GetRecordRequestObject{})
	stored := read(held, "GetPathPatterns", apiv1.GetPathPatternsRequestObject{})
	<-entered // the read that is no scan
	<-entered // the summary that reads no file
	select {
	case <-entered:
		t.Fatal("a second scan began while the first was read")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for _, done := range []<-chan error{first, second, summary, other, stored} {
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
	record.backend.Service = teststorage.New(record.store, storage.Machine{Hostname: func() (string, error) {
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
// scanWait and is then answered UNAVAILABLE. A query of paths, with
// groups or without, reads the record alone and does not wait.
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
		{"GetPathPatterns", apiv1.GetPathPatternsRequestObject{}},
		{"ListEntries", apiv1.ListEntriesRequestObject{}},
	} {
		// The first may not hold its turn yet: ask until one is refused.
		deadline := time.Now().Add(5 * time.Second)
		for {
			next := answered
			if test.operation == "GetPathPatterns" {
				next = admittedRead(answered)
			}
			err := call(next, test.operation, test.request)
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
	if err := call(answered, "QueryPaths", groups); err != nil {
		t.Errorf("a query of groups, which the record answers: %v", err)
	}
	summary := apiv1.QueryPathsGetRequestObject{Params: apiv1.QueryPathsGetParams{Include: &[]string{"items", "summary"}}}
	if err := call(answered, "QueryPathsGet", summary); err != nil {
		t.Errorf("a GET of a summary, which the record answers: %v", err)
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
	for gate.queued() == 0 {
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

// TestReadOnlyEndsAnInventoryReadAtItsLimit holds a read of an inventory
// that never ends of itself, as one whose store stalls would, asking for a
// time limit of its own: past InventoryReadLimit its context ends, it is
// answered UNAVAILABLE and its turn is free.
func TestReadOnlyEndsAnInventoryReadAtItsLimit(t *testing.T) {
	previous := InventoryReadLimit
	InventoryReadLimit = 50 * time.Millisecond
	t.Cleanup(func() { InventoryReadLimit = previous })
	gate := newScanGate(1, 1)
	middleware := readOnlyMiddleware(gate)
	stuck := func(ctx context.Context, _ http.ResponseWriter, _ *http.Request, _ any) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	seconds := 3600
	request := apiv1.ListEntriesRequestObject{Params: apiv1.ListEntriesParams{MaxDurationSeconds: &seconds}}

	done := make(chan error, 1)
	go func() {
		_, err := middleware(stuck, "ListEntries")(context.Background(), httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), request)
		done <- err
	}()
	select {
	case err := <-done:
		var failure *apierr.Error
		if !errors.As(err, &failure) || failure.Code() != apierr.CodeUnavailable || !strings.Contains(failure.Message(), "took longer") {
			t.Errorf("err = %v, want UNAVAILABLE for the time limit", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stuck read was not ended")
	}
	if gate.held() != 0 {
		t.Error("the ended read still holds its turn")
	}
}

// TestReadOnlyAdmitsNoRequestGivenUp asks for a turn for a request already
// given up while a turn is free: it is refused and takes none. Then, with
// the one turn held, one request waits whose client goes and another
// behind it: the turn given back passes the first by and goes to the
// second, whichever the first noticed first.
func TestReadOnlyAdmitsNoRequestGivenUp(t *testing.T) {
	gate := newScanGate(1, 2)
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := gate.enter(gone); err == nil {
		t.Fatal("a request given up was admitted to a free turn")
	}
	if gate.held() != 0 {
		t.Fatal("a refused request holds a turn")
	}

	leave, err := gate.enter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	first, stop := context.WithCancel(t.Context())
	refused := make(chan error, 1)
	go func() {
		_, err := gate.enter(first)
		refused <- err
	}()
	until(t, func() bool { return gate.queued() == 1 }, "the first in line")
	admitted := make(chan func(), 1)
	go func() {
		leave, err := gate.enter(t.Context())
		if err != nil {
			t.Error(err)
			leave = func() {}
		}
		admitted <- leave
	}()
	until(t, func() bool { return gate.queued() == 2 }, "the second in line")
	stop()
	leave()
	if err := <-refused; err == nil {
		t.Error("a request given up while it waited was admitted")
	}
	(<-admitted)()
	if gate.held() != 0 || gate.queued() != 0 {
		t.Errorf("turns %d and line %d after, want none", gate.held(), gate.queued())
	}
}
