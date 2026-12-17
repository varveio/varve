// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// gatedRead is a usage report through the read-only middleware over gate,
// as the server's handler composes it, whose operation op answers.
func gatedRead(gate *scanGate, op apiv1.StrictHandlerFunc) http.Handler {
	middleware := readOnlyMiddleware(gate)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response, err := middleware(op, "GetUsage")(r.Context(), w, r, apiv1.GetUsageRequestObject{})
		if err != nil {
			operationError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response.(string)))
	})
}

// until waits for condition, checked under no lock of the test's own, for
// at most five seconds.
func until(t *testing.T, condition func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestReadOnlyEndsAKeptReadAtTheReadLimit holds a read the cache may keep,
// stuck past InventoryReadLimit, with the cache's own limit on a read no
// shorter: the read is answered UNAVAILABLE for the server's read limit,
// not CANCELED, and its turn is free.
func TestReadOnlyEndsAKeptReadAtTheReadLimit(t *testing.T) {
	previousRead, previousWait, previousFlight := InventoryReadLimit, scanWait, flightLimit
	InventoryReadLimit, scanWait, flightLimit = 100*time.Millisecond, 100*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { InventoryReadLimit, scanWait, flightLimit = previousRead, previousWait, previousFlight })
	gate := newScanGate(1, 1)
	stuck := func(ctx context.Context, _ http.ResponseWriter, _ *http.Request, _ any) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	cache := newAnswerCache(recordVersion(nil))

	w := ask(cache, gatedRead(gate, stuck), usagePattern, http.MethodGet, "/api/v1/storage/work/usage", "")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "took longer") {
		t.Errorf("a stuck kept read = %d %s, want UNAVAILABLE for the read limit", w.Code, w.Body)
	}
	if gate.held() != 0 {
		t.Error("the ended read still holds its turn")
	}
}

// deadWriter is the writer of a client that has gone: every write fails.
type deadWriter struct {
	*httptest.ResponseRecorder
}

func (deadWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestReadOnlySharesAnAnswerItsFirstClientCannotTake holds a read whose
// client's connection has gone, so that each write to it fails, while
// another request waits for it: the one that waited is answered from the
// read, which is not read again.
func TestReadOnlySharesAnAnswerItsFirstClientCannotTake(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	read := &countingRead{}
	read.answer = func(w http.ResponseWriter, _ *http.Request) {
		if read.reads.Load() == 1 {
			close(entered)
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"total":42}`)); err != nil {
			// As the generated handler does with a failed write.
			operationError(w, httptest.NewRequest(http.MethodGet, "/", nil), err)
		}
	}
	cache := newAnswerCache(recordVersion(nil))
	const target = "/api/v1/storage/work/usage?path=atlas%2F"

	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.serve(deadWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, target, nil), usagePattern, read)
	}()
	<-entered
	waiting := make(chan struct{}, 1)
	follower := httptest.NewRecorder()
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		r := httptest.NewRequest(http.MethodGet, target, nil)
		cache.serve(follower, r.WithContext(waitWatch{Context: t.Context(), waiting: waiting}), usagePattern, read)
	}()
	<-waiting
	close(release)
	<-done
	<-followed

	if follower.Code != http.StatusOK || follower.Body.String() != `{"total":42}` || read.reads.Load() != 1 {
		t.Errorf("the request that waited = %d %s after %d reads, want the answer read once", follower.Code, follower.Body, read.reads.Load())
	}
}

// TestReadOnlyGivesNoTurnToAClientGone asks for a read whose client has
// gone before it reaches the cache, and one whose client goes while it
// is read, just before it asks for its turn: neither takes a turn.
func TestReadOnlyGivesNoTurnToAClientGone(t *testing.T) {
	gate := newScanGate(1, 1)
	var admitted atomic.Int32
	cache := newAnswerCache(recordVersion(nil))

	gone, cancel := context.WithCancel(t.Context())
	cancel()
	read := gatedRead(gate, func(context.Context, http.ResponseWriter, *http.Request, any) (any, error) {
		admitted.Add(1)
		return "{}", nil
	})
	cache.serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/storage/work/usage?path=a%2F", nil).WithContext(gone), usagePattern, read)

	for i := range 100 {
		client, leave := context.WithCancel(t.Context())
		leaving := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leave()
			read.ServeHTTP(w, r)
		})
		target := "/api/v1/storage/work/usage?path=b%2F&depth=" + string(rune('0'+i%3))
		cache.serve(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil).WithContext(client), usagePattern, leaving)
		cache.mu.Lock()
		clear(cache.answers)
		cache.order.Init()
		cache.bytes = 0
		cache.mu.Unlock()
	}
	if n := admitted.Load(); n != 0 {
		t.Errorf("%d reads of clients gone took a turn, want none", n)
	}
}

// TestReadOnlySharesNoPassingFailure holds a read that another request
// waits for and has it fail for a passing reason, UNAVAILABLE: the request
// that waited reads anew and is answered. A refusal that depends only on
// the request, NOT_FOUND, is shared.
func TestReadOnlySharesNoPassingFailure(t *testing.T) {
	for _, test := range []struct {
		failure *apierr.Error
		reads   int32
	}{
		{apierr.New(apierr.CodeUnavailable, "busy", nil), 2},
		{apierr.New(apierr.CodeCanceled, "canceled", nil), 2},
		{apierr.New(apierr.CodeStorageNotFound, "no such storage", nil), 1},
	} {
		entered, release := make(chan struct{}), make(chan struct{})
		read := &countingRead{}
		read.answer = func(w http.ResponseWriter, _ *http.Request) {
			if read.reads.Load() == 1 {
				close(entered)
				<-release
				writeError(w, test.failure)
				return
			}
			_, _ = w.Write([]byte(`{"total":42}`))
		}
		cache := newAnswerCache(recordVersion(nil))
		const target = "/api/v1/storage/work/usage?path=atlas%2F"

		var wait sync.WaitGroup
		wait.Go(func() { ask(cache, read, usagePattern, http.MethodGet, target, "") })
		<-entered
		waiting := make(chan struct{}, 1)
		follower := httptest.NewRecorder()
		wait.Go(func() {
			r := httptest.NewRequest(http.MethodGet, target, nil)
			cache.serve(follower, r.WithContext(waitWatch{Context: t.Context(), waiting: waiting}), usagePattern, read)
		})
		<-waiting
		close(release)
		wait.Wait()

		shared := follower.Code == test.failure.HTTPStatus()
		if read.reads.Load() != test.reads || shared != (test.reads == 1) {
			t.Errorf("%s: the request that waited = %d %s after %d reads, want %d reads", test.failure.Code(), follower.Code, follower.Body, read.reads.Load(), test.reads)
		}
	}
}

// TestReadOnlyReadsNoVersionUnderItsLock holds the read of the record's
// version for one request: another, for an answer kept, is answered
// meanwhile. A version read that panics leaves the cache serving.
func TestReadOnlyReadsNoVersionUnderItsLock(t *testing.T) {
	blocked, release := make(chan struct{}), make(chan struct{})
	var panicking atomic.Bool
	var once sync.Once
	cache := newAnswerCache(func(ctx context.Context) (int64, error) {
		if panicking.Load() {
			panic("version")
		}
		if ctx.Value(blockVersion{}) != nil {
			once.Do(func() {
				close(blocked)
				<-release
			})
		}
		return 0, nil
	})
	read := &countingRead{}
	const kept = "/api/v1/storage/work/usage?path=kept%2F"
	ask(cache, read, usagePattern, http.MethodGet, kept, "")

	other := make(chan struct{})
	go func() {
		defer close(other)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/storage/work/usage?path=other%2F", nil)
		cache.serve(httptest.NewRecorder(), r.WithContext(context.WithValue(t.Context(), blockVersion{}, true)), usagePattern, read)
	}()
	<-blocked
	answered := make(chan struct{})
	go func() {
		ask(cache, read, usagePattern, http.MethodGet, kept, "")
		close(answered)
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("a kept answer waited for another request's read of the version")
	}
	close(release)
	<-other

	panicking.Store(true)
	func() {
		defer func() { _ = recover() }()
		ask(cache, read, usagePattern, http.MethodGet, kept, "")
	}()
	panicking.Store(false)
	served := make(chan struct{})
	go func() {
		ask(cache, read, usagePattern, http.MethodGet, kept, "")
		close(served)
	}()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the cache served nothing after a version read panicked")
	}
}

type blockVersion struct{}

// TestReadOnlyGivesTurnsInOrder holds the one turn with one request
// waiting for it, then gives the turn back as another request arrives: the
// one that waited takes the turn, and the newcomer waits.
func TestReadOnlyGivesTurnsInOrder(t *testing.T) {
	for range 50 {
		gate := newScanGate(1, 2)
		leave, err := gate.enter(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		waited := make(chan func(), 1)
		go func() {
			leave, err := gate.enter(t.Context())
			if err != nil {
				t.Error(err)
			}
			waited <- leave
		}()
		until(t, func() bool { return gate.queued() == 1 }, "the first to wait")

		leave()
		newcomer, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
		barged, err := gate.enter(newcomer)
		stop()
		if err == nil {
			barged()
			t.Fatal("a newcomer took the turn ahead of the request that waited")
		}
		(<-waited)()
	}
}
