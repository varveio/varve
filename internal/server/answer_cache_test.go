// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/sqlite"
)

const (
	usagePattern = "GET /api/v1/storage/{storage}/usage"
	queryPattern = "POST /api/v1/paths/query"
)

// countingRead is an operation that answers each request with its body,
// or with what answer writes, and counts the requests it answers.
type countingRead struct {
	reads  atomic.Int32
	answer func(http.ResponseWriter, *http.Request)
}

func (read *countingRead) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	read.reads.Add(1)
	if read.answer != nil {
		read.answer(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"asked":` + quote(r.URL.RawQuery+" "+string(body)) + `}`))
}

// ask sends method target with body through cache as the operation at
// pattern, answered by read.
func ask(cache *answerCache, read http.Handler, pattern, method, target, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	w := httptest.NewRecorder()
	cache.serve(w, r, pattern, read)
	return w
}

// TestReadOnlyAnswersARepeatedReadFromWhatItKept holds a read asked again
// to the answer of the first, headers and body, without reading again;
// the order of a query's parameters does not matter.
func TestReadOnlyAnswersARepeatedReadFromWhatItKept(t *testing.T) {
	cache, read := newAnswerCache(unchangingVersion), &countingRead{}
	first := ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage?path=atlas%2F&depth=1", "")
	again := ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage?depth=1&path=atlas%2F", "")

	if read.reads.Load() != 1 {
		t.Errorf("read %d times, want once", read.reads.Load())
	}
	if again.Code != http.StatusOK || again.Body.String() != first.Body.String() || again.Header().Get("Content-Type") != "application/json" {
		t.Errorf("again = %d %v %s, want %s", again.Code, again.Header(), again.Body, first.Body)
	}
	if other := ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage?path=atlas%2F&depth=2", ""); read.reads.Load() != 2 || other.Body.String() == first.Body.String() {
		t.Errorf("another depth was answered from the first: %s", other.Body)
	}
}

// TestReadOnlyKeepsEachQueryBodyApart holds two queries of paths, alike
// but for their bodies, to answers of their own.
func TestReadOnlyKeepsEachQueryBodyApart(t *testing.T) {
	cache, read := newAnswerCache(unchangingVersion), &countingRead{}
	bodies := []string{`{"filter":{"query":"team:atlas"}}`, `{"filter":{"query":"team:vega"}}`}
	for range 2 {
		for _, body := range bodies {
			w := ask(cache, read, queryPattern, http.MethodPost, "/api/v1/paths/query", body)
			if !strings.Contains(w.Body.String(), quote(" " + body)[1:]) {
				t.Errorf("%s answered %s", body, w.Body)
			}
		}
	}
	if read.reads.Load() != 2 {
		t.Errorf("read %d times, want once for each body", read.reads.Load())
	}
}

// TestReadOnlyKeepsNoAnswerButACompleteSuccess reads again each request
// whose answer was a failure, a success its operation failed after, or
// one its operation said not to keep.
func TestReadOnlyKeepsNoAnswerButACompleteSuccess(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"not found": func(w http.ResponseWriter, _ *http.Request) { writeError(w, errNoRoute) },
		"failed after its status": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			writeError(w, errNotImplemented)
		},
		"reads now": func(w http.ResponseWriter, r *http.Request) {
			keepNoAnswer(r.Context())
			_, _ = w.Write([]byte(`{}`))
		},
		"too long": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(make([]byte, maxAnswerBytes+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			cache, read := newAnswerCache(unchangingVersion), &countingRead{answer: answer}
			for range 2 {
				ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage", "")
			}
			if read.reads.Load() != 2 {
				t.Errorf("read %d times, want each time", read.reads.Load())
			}
		})
	}
}

// TestReadOnlyKeepsNoTimedOrLiveRead reads again each request with a time
// limit, a live source or a read without credentials, whose answer may
// depend on more than the request and the record, and a request that is
// not a read; source=inventory names the read with no source.
func TestReadOnlyKeepsNoTimedOrLiveRead(t *testing.T) {
	for _, query := range []string{"max_duration_seconds=5", "source=live", "anonymous=true", "source=inventory&source=live", "path=%zz"} {
		cache, read := newAnswerCache(unchangingVersion), &countingRead{}
		for range 2 {
			ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage?"+query, "")
		}
		if read.reads.Load() != 2 {
			t.Errorf("%s: read %d times, want each time", query, read.reads.Load())
		}
	}

	cache, read := newAnswerCache(unchangingVersion), &countingRead{}
	for range 2 {
		ask(cache, read, "PATCH /api/v1/storage/{storage}/path", http.MethodPatch, "/api/v1/storage/work/path?path=a", `{}`)
	}
	if read.reads.Load() != 2 {
		t.Errorf("a write was answered from what was kept")
	}

	cache, read = newAnswerCache(unchangingVersion), &countingRead{}
	for range 2 {
		ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage?source=inventory", "")
	}
	if read.reads.Load() != 1 {
		t.Errorf("source=inventory: read %d times, want once", read.reads.Load())
	}
}

// TestReadOnlyReadsIdenticalRequestsAtOnceOnce asks one read many times
// at once: the first is held until every other waits for it, and then it
// is read once and each is answered the same.
func TestReadOnlyReadsIdenticalRequestsAtOnceOnce(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	read := &countingRead{answer: func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(entered) })
		<-release
		_, _ = w.Write([]byte(`{"total":42}`))
	}}
	cache := newAnswerCache(unchangingVersion)
	const target = "/api/v1/storage/work/usage?path=atlas%2F"
	asking := func(waiting chan<- struct{}) string {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if waiting != nil {
			r = r.WithContext(waitWatch{Context: r.Context(), waiting: waiting})
		}
		w := httptest.NewRecorder()
		cache.serve(w, r, usagePattern, read)
		return w.Body.String()
	}

	answers := make([]string, 30)
	var wait sync.WaitGroup
	wait.Go(func() { answers[0] = asking(nil) })
	<-entered
	waiting := make(chan struct{}, len(answers))
	for i := 1; i < len(answers); i++ {
		wait.Go(func() { answers[i] = asking(waiting) })
	}
	for range len(answers) - 1 {
		select {
		case <-waiting:
		case <-time.After(10 * time.Second):
			close(release)
			wait.Wait()
			t.Fatalf("read %d times: the requests did not wait for the first", read.reads.Load())
		}
	}
	close(release)
	wait.Wait()

	if read.reads.Load() != 1 {
		t.Errorf("read %d times, want once", read.reads.Load())
	}
	for i, answer := range answers {
		if answer != `{"total":42}` {
			t.Errorf("request %d answered %q", i, answer)
		}
	}
}

// waitWatch is a request's context that says on waiting when a request
// waiting for another's answer asks it for Done.
type waitWatch struct {
	context.Context
	waiting chan<- struct{}
}

func (watch waitWatch) Done() <-chan struct{} {
	select {
	case watch.waiting <- struct{}{}:
	default:
	}
	return watch.Context.Done()
}

// TestReadOnlyDropsWhatItKeptWhenTheRecordChanges reads again once the
// record's data_version changes, and keeps no answer read while it changed.
func TestReadOnlyDropsWhatItKeptWhenTheRecordChanges(t *testing.T) {
	var version atomic.Int64
	cache := newAnswerCache(func(context.Context) (int64, error) { return version.Load(), nil })
	read := &countingRead{}
	const target = "/api/v1/storage/work/usage"

	ask(cache, read, usagePattern, http.MethodGet, target, "")
	ask(cache, read, usagePattern, http.MethodGet, target, "")
	version.Add(1)
	ask(cache, read, usagePattern, http.MethodGet, target, "")
	if read.reads.Load() != 2 {
		t.Fatalf("read %d times, want twice: once before the record changed, once after", read.reads.Load())
	}

	read.answer = func(w http.ResponseWriter, _ *http.Request) {
		version.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}
	ask(cache, read, usagePattern, http.MethodGet, target+"?depth=2", "")
	read.answer = nil
	ask(cache, read, usagePattern, http.MethodGet, target+"?depth=2", "")
	if read.reads.Load() != 4 {
		t.Errorf("read %d times, want 4: an answer read while the record changed was kept", read.reads.Load())
	}
}

// TestReadOnlyReadsOnForThoseWhoWait holds a read whose client then gives
// up: the read goes on, the request that waited for it is answered, and the
// answer is kept. A waiter that gives up is answered nothing and reads
// nothing.
func TestReadOnlyReadsOnForThoseWhoWait(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	read := &countingRead{answer: func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
		if r.Context().Err() != nil {
			writeError(w, apierr.New(apierr.CodeCanceled, "canceled", nil))
			return
		}
		_, _ = w.Write([]byte(`{"total":42}`))
	}}
	cache := newAnswerCache(unchangingVersion)
	const target = "/api/v1/storage/work/usage?path=atlas%2F"
	asking := func(ctx context.Context, waiting chan<- struct{}) string {
		r := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
		if waiting != nil {
			r = r.WithContext(waitWatch{Context: ctx, waiting: waiting})
		}
		w := httptest.NewRecorder()
		cache.serve(w, r, usagePattern, read)
		return w.Body.String()
	}

	leader, leave := context.WithCancel(t.Context())
	var wait sync.WaitGroup
	wait.Go(func() { asking(leader, nil) })
	<-entered
	waiting := make(chan struct{}, 2)
	var answered string
	wait.Go(func() { answered = asking(t.Context(), waiting) })
	quitter, quit := context.WithCancel(t.Context())
	wait.Go(func() { asking(quitter, waiting) })
	<-waiting
	<-waiting
	leave()
	quit()
	close(release)
	wait.Wait()

	if answered != `{"total":42}` || read.reads.Load() != 1 {
		t.Fatalf("waiter answered %q after %d reads, want the leader's answer after one", answered, read.reads.Load())
	}
	if again := asking(t.Context(), nil); again != `{"total":42}` || read.reads.Load() != 1 {
		t.Errorf("again = %q after %d reads, want the kept answer", again, read.reads.Load())
	}
}

// TestReadOnlyForgetsFlightsOfAnOlderRecord begins a read, changes the
// record and asks the same read: it is read again at once, not answered by
// the read of the older record.
func TestReadOnlyForgetsFlightsOfAnOlderRecord(t *testing.T) {
	var version atomic.Int64
	cache := newAnswerCache(func(context.Context) (int64, error) { return version.Load(), nil })
	entered, release := make(chan struct{}), make(chan struct{})
	read := &countingRead{}
	read.answer = func(w http.ResponseWriter, _ *http.Request) {
		if read.reads.Load() == 1 {
			close(entered)
			<-release
		}
		_, _ = w.Write([]byte(`{}`))
	}
	const target = "/api/v1/storage/work/usage"

	done := make(chan struct{})
	go func() {
		ask(cache, read, usagePattern, http.MethodGet, target, "")
		close(done)
	}()
	<-entered
	version.Add(1)
	ask(cache, read, usagePattern, http.MethodGet, target, "")
	if read.reads.Load() != 2 {
		t.Errorf("read %d times, want the newer record read at once", read.reads.Load())
	}
	close(release)
	<-done
	ask(cache, read, usagePattern, http.MethodGet, target, "")
	if read.reads.Load() != 2 {
		t.Errorf("read %d times, want the newer answer kept and the older one not", read.reads.Load())
	}
}

// TestOnlyAReadOnlyServerKeepsAnswers queries the paths of one record
// through a server that is not read-only and through a read-only one, and
// registers a path through the first between two queries: each server
// answers the second query with the new path.
func TestOnlyAReadOnlyServerKeepsAnswers(t *testing.T) {
	record := newMachineRecord(t)
	storageID, _ := record.addFilesystem(t, "lab")
	writable := NewHandler(record.backend)
	readOnly := readOnlyBeside(t, record)
	servers := map[string]http.Handler{"writable": writable, "read-only": NewHandler(readOnly)}
	query := `{"filter":{"storage_ids":["` + storageID + `"]}}`

	paths := func(handler http.Handler) string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader(query))
		r.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, r)
		var page apiv1.PathQueryResult
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
			t.Fatalf("query = %d %s", w.Code, w.Body)
		}
		var names []string
		for _, item := range page.Items {
			names = append(names, item.Path)
		}
		return strings.Join(names, ",")
	}
	register := func(path string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/storage/"+storageID+"/paths", strings.NewReader(`{"path":"`+path+`","refresh":false}`))
		r.Header.Set("Content-Type", "application/json")
		writable.ServeHTTP(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("register %s = %d %s", path, w.Code, w.Body)
		}
	}

	// The Filesystem's root is registered with it, as "".
	register("atlas")
	for name, handler := range servers {
		if got := paths(handler); got != ",atlas" {
			t.Fatalf("%s: paths = %q", name, got)
		}
	}
	register("vega")
	for name, handler := range servers {
		if got := paths(handler); got != ",atlas,vega" {
			t.Errorf("%s: paths after a registration = %q, want ,atlas,vega", name, got)
		}
	}
}

// TestReadOnlyKeepsNoQueryThatReadsNow queries, through a read-only
// server, paths registered before now: each answer's cursor carries the
// instant it read as now, so two answers differ.
func TestReadOnlyKeepsNoQueryThatReadsNow(t *testing.T) {
	record := newMachineRecord(t)
	storageID, _ := record.addFilesystem(t, "lab")
	client := record.client(t)
	off := false
	for _, path := range []string{"atlas", "vega"} {
		if _, err := client.RegisterPathWithResponse(t.Context(), storageID, apiv1.CreatePathRequest{Path: path, Refresh: &off}); err != nil {
			t.Fatal(err)
		}
	}
	readOnly := readOnlyBeside(t, record)
	handler := NewHandler(readOnly)

	cursors := map[string]bool{}
	for range 2 {
		// Two reads within one tick of a coarse clock read the same now.
		for tick := time.Now(); !time.Now().After(tick); {
		}

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader(`{"filter":{"storage_ids":["`+storageID+`"],"query":"registered:<=now"},"limit":1}`))
		r.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, r)
		var page apiv1.PathQueryResult
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.NextCursor == nil {
			t.Fatalf("query = %d %s", w.Code, w.Body)
		}
		cursors[*page.NextCursor] = true
	}
	if len(cursors) != 2 {
		t.Error("a query that reads now was answered from what was kept")
	}
}

// unchangingVersion is the version of a record that never changes: an
// answer is kept for as long as the cache is.
func unchangingVersion(context.Context) (int64, error) {
	return 0, nil
}

// TestReadOnlyWithoutARecordVersionKeepsNoAnswer serves a read-only
// backend with no RecordVersion: a read asked again after another
// connection wrote the record is read again, as it is not when the version
// source says the record never changes.
func TestReadOnlyWithoutARecordVersionKeepsNoAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		version func(context.Context) (int64, error)
		want    string
	}{
		"no version source": {version: nil, want: "again"},
		"unchanging":        {version: unchangingVersion, want: "first"},
	} {
		t.Run(name, func(t *testing.T) {
			record := newMachineRecord(t)
			storageID, _ := record.addFilesystem(t, "lab")
			off := false
			if _, err := record.client(t).RegisterPathWithResponse(t.Context(), storageID, apiv1.CreatePathRequest{Path: "atlas", Refresh: &off}); err != nil {
				t.Fatal(err)
			}
			backend := readOnlyBeside(t, record)
			backend.RecordVersion = tc.version
			handler := NewHandler(backend)
			description := func() string {
				w := httptest.NewRecorder()
				r := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader(`{"filter":{"query":"path:atlas"}}`))
				r.Header.Set("Content-Type", "application/json")
				handler.ServeHTTP(w, r)
				var page apiv1.PathQueryResult
				if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].Description == nil {
					t.Fatalf("query = %d %s", w.Code, w.Body)
				}
				return *page.Items[0].Description
			}

			record.exec(t, "UPDATE paths SET description = ? WHERE path = 'atlas'", "first")
			if got := description(); got != "first" {
				t.Fatalf("description = %q", got)
			}
			record.exec(t, "UPDATE paths SET description = ? WHERE path = 'atlas'", "again")
			if got := description(); got != tc.want {
				t.Errorf("description after a write = %q, want %q", got, tc.want)
			}
		})
	}
}

// readOnlyBeside is record's backend as a read-only server reads it: over
// a store of its own, opened read-only, beside the writer.
func readOnlyBeside(t *testing.T, record *machineRecord) Backend {
	t.Helper()
	store, _, err := sqlite.OpenReadOnly(t.Context(), record.database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	backend := record.backend
	backend.ReadOnly = true
	backend.Store = store
	backend.RecordVersion = store.DataVersion
	return backend
}

// TestReadOnlySeesAWriteThatLeavesTheFilesAsTheyWere writes the record from
// another connection so that its database and write-ahead log keep their
// sizes and times, as a write within one tick of the clock can: a
// read-only server answers with what was written.
func TestReadOnlySeesAWriteThatLeavesTheFilesAsTheyWere(t *testing.T) {
	record := newMachineRecord(t)
	storageID, _ := record.addFilesystem(t, "lab")
	client := record.client(t)
	off := false
	if _, err := client.RegisterPathWithResponse(t.Context(), storageID, apiv1.CreatePathRequest{Path: "atlas", Refresh: &off}); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(readOnlyBeside(t, record))
	describe := func(text string) {
		record.exec(t, "PRAGMA wal_checkpoint(TRUNCATE)")
		record.exec(t, "UPDATE paths SET description = ? WHERE path = 'atlas'", text)
	}
	description := func() string {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/paths/query", strings.NewReader(`{"filter":{"query":"path:atlas"}}`))
		r.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(w, r)
		var page apiv1.PathQueryResult
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].Description == nil {
			t.Fatalf("query = %d %s", w.Code, w.Body)
		}
		return *page.Items[0].Description
	}
	files := func() [2]os.FileInfo {
		var infos [2]os.FileInfo
		for i, name := range []string{record.database, record.database + "-wal"} {
			info, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			infos[i] = info
		}
		return infos
	}

	describe("first")
	if got := description(); got != "first" {
		t.Fatalf("description = %q", got)
	}
	before := files()
	describe("again")
	for _, info := range before {
		if err := os.Chtimes(filepath.Join(filepath.Dir(record.database), info.Name()), info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
	}
	if after := files(); after[0].Size() != before[0].Size() || after[1].Size() != before[1].Size() {
		t.Fatalf("sizes changed: %d %d, then %d %d", before[0].Size(), before[1].Size(), after[0].Size(), after[1].Size())
	}
	if got := description(); got != "again" {
		t.Errorf("description = %q, want the newer write", got)
	}
}

// TestReadOnlyEndsAStuckRead holds a read that never ends of itself, as a
// hung read would, while it holds a turn to read inventories: past
// flightDeadline its context ends, the read fails and the turn is free.
func TestReadOnlyEndsAStuckRead(t *testing.T) {
	previousFlight, previousWait, previousRead := flightLimit, scanWait, InventoryReadLimit
	flightLimit, scanWait, InventoryReadLimit = 50*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { flightLimit, scanWait, InventoryReadLimit = previousFlight, previousWait, previousRead })
	gate := newScanGate(1, 1)
	read := &countingRead{answer: func(w http.ResponseWriter, r *http.Request) {
		leave, err := gate.enter(r.Context())
		if err != nil {
			t.Error(err)
			return
		}
		defer leave()
		<-r.Context().Done()
		writeError(w, apierr.New(apierr.CodeCanceled, "canceled", nil))
	}}
	cache := newAnswerCache(unchangingVersion)

	done := make(chan struct{})
	go func() {
		ask(cache, read, usagePattern, http.MethodGet, "/api/v1/storage/work/usage", "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a stuck read did not end")
	}
	if gate.held() != 0 {
		t.Error("the stuck read still holds its turn")
	}
}

// TestReadOnlyEndsAReadNoOneWaitsFor holds a read that one request reads and
// another waits for, and has both give up: the read's context ends, and the
// same request asked again reads anew rather than joining the read ended.
func TestReadOnlyEndsAReadNoOneWaitsFor(t *testing.T) {
	entered, ended := make(chan struct{}, 2), make(chan struct{}, 2)
	read := &countingRead{answer: func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
			ended <- struct{}{}
			writeError(w, apierr.New(apierr.CodeCanceled, "canceled", nil))
		case <-time.After(10 * time.Second):
			_, _ = w.Write([]byte(`{}`))
		}
	}}
	cache := newAnswerCache(unchangingVersion)
	const target = "/api/v1/storage/work/usage?path=atlas%2F"
	asking := func(ctx context.Context) {
		r := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
		cache.serve(httptest.NewRecorder(), r, usagePattern, read)
	}

	leader, leave := context.WithCancel(t.Context())
	var wait sync.WaitGroup
	wait.Go(func() { asking(leader) })
	<-entered
	waiting := make(chan struct{}, 1)
	follower, quit := context.WithCancel(t.Context())
	wait.Go(func() { asking(waitWatch{Context: follower, waiting: waiting}) })
	<-waiting
	leave()
	select {
	case <-ended:
		t.Fatal("the read ended while a request still waited for it")
	case <-time.After(50 * time.Millisecond):
	}
	quit()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the read went on once no request waited for it")
	}
	wait.Wait()

	again, stop := context.WithCancel(t.Context())
	wait.Go(func() { asking(again) })
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the request asked again joined the read ended")
	}
	stop()
	wait.Wait()
	if read.reads.Load() != 2 {
		t.Errorf("read %d times, want twice", read.reads.Load())
	}
}

// TestReadOnlyForgetsTheRequestsThatLeft holds a read that one request
// reads and has a hundred others join it and give up, one after another:
// the read keeps no more than the requests still waiting for it, and goes
// on for the one that reads.
func TestReadOnlyForgetsTheRequestsThatLeft(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	read := &countingRead{answer: func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{}`))
	}}
	cache := newAnswerCache(unchangingVersion)
	const target = "/api/v1/storage/work/usage?path=atlas%2F"

	done := make(chan struct{})
	go func() {
		defer close(done)
		ask(cache, read, usagePattern, http.MethodGet, target, "")
	}()
	<-entered
	for range 100 {
		ctx, leave := context.WithCancel(t.Context())
		waiting := make(chan struct{}, 1)
		left := make(chan struct{})
		go func() {
			defer close(left)
			r := httptest.NewRequest(http.MethodGet, target, nil)
			cache.serve(httptest.NewRecorder(), r.WithContext(waitWatch{Context: ctx, waiting: waiting}), usagePattern, read)
		}()
		<-waiting
		leave()
		<-left
	}

	cache.mu.Lock()
	var clients int
	for _, flight := range cache.flights {
		clients += len(flight.clients)
	}
	cache.mu.Unlock()
	if clients != 1 {
		t.Errorf("the read keeps %d requests, want the one that reads", clients)
	}
	close(release)
	<-done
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
	cache := newAnswerCache(unchangingVersion)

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
	cache := newAnswerCache(unchangingVersion)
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
		cache := newAnswerCache(unchangingVersion)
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
