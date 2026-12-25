// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
)

// boundBackend names the Backend a request to bound's handler is served
// over.
const boundBackend = "X-Test-Backend"

// bound is record served by one bound handler with limits as two
// Backends over its record, a and b, whose Services have cursor secrets
// of their own, as a host serves two records: each at a URL of its own.
// Storage IDs and paths are the same under both.
func (record pushRecord) bound(t *testing.T, limits server.HandlerLimits) (a, b pushRecord) {
	t.Helper()
	other := record.backend
	other.Service, other.Explore = servicesOfOwnSecret(t, record.backend.Store.(*sqlite.Store))
	backends := map[string]server.Backend{"a": record.backend, "b": other}
	bound := server.NewLimitedBoundHandler(func(r *http.Request) (server.Backend, error) {
		return backends[r.Header.Get(boundBackend)], nil
	}, slog.New(slog.DiscardHandler), limits)
	serve := func(name string) pushRecord {
		api := httptest.NewServer(responsecheck.Handler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set(boundBackend, name)
			bound.ServeHTTP(w, r)
		})))
		t.Cleanup(api.Close)
		client, err := apiclient.Remote(api.URL+"/api/v1", nil)
		if err != nil {
			t.Fatal(err)
		}
		served := record
		served.client, served.url, served.backend = client, api.URL+"/api/v1", backends[name]
		return served
	}
	return serve("a"), serve("b")
}

// servicesOfOwnSecret are the two services of a Backend over store, whose
// cursors are sealed with a secret of their own, where teststorage's
// services all share one.
func servicesOfOwnSecret(t *testing.T, store *sqlite.Store) (*storage.Service, *explore.Service) {
	t.Helper()
	secret := make([]byte, storage.MinCursorSecret)
	rand.Read(secret)
	service, err := storage.New(store, storage.Machine{Hostname: os.Hostname}, storage.Readers{Locations: storage.ProviderLocations}, secret, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	explorer, err := explore.New(store, explore.Readers{Placement: service.Placement}, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	return service, explorer
}

// refresherBy is a Refresher of record whose clock is now. It resolves no
// source, as the server reads nothing of scratch and record has no
// inventory.
func (record pushRecord) refresherBy(now func() time.Time) *storage.Refresher {
	return storage.NewRefresher(record.backend.Store.(*sqlite.Store), nil, record.backend.Service, now)
}

// setClock reads the time last set, and the system clock before any is.
type setClock struct {
	at atomic.Pointer[time.Time]
}

func (clock *setClock) now() time.Time {
	if at := clock.at.Load(); at != nil {
		return *at
	}
	return time.Now()
}

func (clock *setClock) set(at time.Time) { clock.at.Store(&at) }

// pausingUses is a PlanUses that runs held once a completion holds its plan
// and before it publishes.
type pausingUses struct {
	server.PlanUses
	held func()
}

func (uses pausingUses) Use(ctx context.Context, plan server.PlanUse) (func(), error) {
	undo, err := uses.PlanUses.Use(ctx, plan)
	if err == nil {
		uses.held()
	}
	return undo, err
}

// TestBoundHandlerScopesPlansToTheirBackend begins a refresh under one
// Backend of a bound handler: the plan is no plan of another Backend's,
// though its storage and path are the same there, neither before nor
// after it is published under its own, where it publishes once.
func TestBoundHandlerScopesPlansToTheirBackend(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a")
	a, b := record.bound(t, server.HandlerLimits{})
	plan := a.begin(t, "scratch", "a")
	body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}}}

	notAPlan := func(when string) {
		t.Helper()
		published, err := b.publish(t, "a", body)
		if err == nil {
			t.Fatalf("completePathRefresh under another Backend %s = %d, want it refused", when, published.StatusCode())
		}
		if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_unknown" {
			t.Errorf("completePathRefresh under another Backend %s = %s %v, want PATH_REFRESH_CONFLICT plan_unknown", when, code, details)
		}
	}
	notAPlan("before it is published")
	if got := record.observation(t, "a"); got != nil {
		t.Fatalf("a = %+v after a plan was refused under another Backend, want no observation", got)
	}

	if published, err := a.publish(t, "a", body); err != nil || published.JSON200 == nil {
		t.Fatalf("completePathRefresh under its own Backend = %v", err)
	}
	_, err := a.publish(t, "a", body)
	if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != "plan_used" {
		t.Errorf("completePathRefresh of a plan published = %s %v, want PATH_REFRESH_CONFLICT plan_used", code, details)
	}
	notAPlan("once it is published")
}

// TestBoundHandlerPublishesAPlanOnce completes one plan through a bound
// handler while another completion of it holds it, then again with the
// clock just before its expiry. It completes it once more with the clock
// stepped back, after a later plan completed past that expiry. The plan
// publishes once.
func TestBoundHandlerPublishesAPlanOnce(t *testing.T) {
	record := newPushRecord(t)
	record.register(t, "scratch", "a", "b")
	clock := &setClock{}
	record.backend.Refresher = record.refresherBy(clock.now)
	held, resume := make(chan struct{}), make(chan struct{})
	letGo := sync.OnceFunc(func() { close(resume) })
	// Deferred, so that the first completion ends, whatever fails, before
	// the cleanup that closes the server waits for it.
	defer letGo()
	var completions atomic.Int32
	record.backend.PlanUses = pausingUses{PlanUses: server.NewPlanTable(8), held: func() {
		// Only the first completion waits: one that wrongly holds the
		// plan too goes on, and publishes.
		if completions.Add(1) == 1 {
			close(held)
			<-resume
		}
	}}
	a, _ := record.bound(t, server.HandlerLimits{})
	plan := a.begin(t, "scratch", "a")
	body := apiv1.CompletePathRefreshRequest{PlanToken: plan.PlanToken, Paths: plan.Paths, Results: []apiv1.PathReadResult{{Path: "a", Reached: true, Observation: folder(3, 300)}}}

	replayed := func(when, reason string) {
		t.Helper()
		_, err := a.publish(t, "a", body)
		if err == nil {
			t.Fatalf("completePathRefresh of a plan %s was published, want PATH_REFRESH_CONFLICT %s", when, reason)
		}
		if code, details := failure(t, err); code != "PATH_REFRESH_CONFLICT" || details["reason"] != reason {
			t.Errorf("completePathRefresh of a plan %s = %s %v, want PATH_REFRESH_CONFLICT %s", when, code, details, reason)
		}
	}
	published := make(chan error, 1)
	go func() {
		answer, err := a.publish(t, "a", body)
		if err == nil && answer.JSON200 == nil {
			err = errors.New("no answer")
		}
		published <- err
	}()
	select {
	case <-held:
	case err := <-published:
		t.Fatalf("completePathRefresh ended before it held the plan: %v", err)
	}
	replayed("another completion holds", "plan_used")
	letGo()
	if err := <-published; err != nil {
		t.Fatalf("completePathRefresh that held the plan = %v", err)
	}

	clock.set(plan.ExpiresAt.Add(-time.Nanosecond))
	replayed("published, by a clock just before its expiry", "plan_used")

	later := a.begin(t, "scratch", "b")
	clock.set(plan.ExpiresAt.Time)
	if answer, err := a.client.CompletePathRefreshWithResponse(t.Context(), "scratch", &apiv1.CompletePathRefreshParams{Path: "b"}, apiv1.CompletePathRefreshRequest{PlanToken: later.PlanToken, Paths: later.Paths, Results: []apiv1.PathReadResult{}}); err != nil || answer.JSON200 == nil {
		t.Fatalf("completePathRefresh of b after a's expiry = %v", err)
	}
	clock.set(plan.ExpiresAt.Add(-time.Hour))
	replayed("published, by a clock stepped back", "plan_used")
	if got := record.observation(t, "a"); got == nil || got.Subtree.FileCount != 3 {
		t.Errorf("a = %+v, want the one read published", got)
	}
}

// TestLimitedBoundHandlerRefusesLimitsOverTheContract: a host may lower
// the contract's limits, never raise them or make them negative.
func TestLimitedBoundHandlerRefusesLimitsOverTheContract(t *testing.T) {
	bind := func(*http.Request) (server.Backend, error) { return server.Backend{}, nil }
	for _, limits := range []server.HandlerLimits{
		{SendAllowance: 30*time.Minute + time.Nanosecond},
		{SendAllowance: -time.Second},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("NewLimitedBoundHandler with %+v did not panic", limits)
				}
			}()
			server.NewLimitedBoundHandler(bind, nil, limits)
		}()
	}
	server.NewLimitedBoundHandler(bind, nil, server.HandlerLimits{SendAllowance: 30 * time.Minute})
}
