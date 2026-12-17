// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/varveio/varve/internal/storage"
)

// The bounds of the answers a read-only server keeps.
const (
	// answerBudget is the most bytes the kept answers of one handler take,
	// counted by keptAnswer.size; the least recently used go first.
	answerBudget = 64 << 20
	// maxAnswerBytes is the longest body that is kept.
	maxAnswerBytes = 8 << 20
	// answerOverhead is what one kept answer is counted besides its key,
	// headers and body.
	answerOverhead = 256
)

// flightLimit is how much longer than the longest a request may wait for
// its turn and then read inventories (scanWait and InventoryReadLimit) a
// read others may wait for is given, so that the read limit, not this one,
// ends a read of inventories (flightDeadline). It bounds a read that does
// not read inventories, which no limit of its own ends. A test shortens
// it.
var flightLimit = time.Minute

// flightDeadline is the longest a read others may wait for takes.
func flightDeadline() time.Duration {
	return scanWait + InventoryReadLimit + flightLimit
}

// errFlightLimit is the cause of the end of a read at flightDeadline.
var errFlightLimit = errors.New("the read reached the server's time limit")

// answerCache keeps the complete answers a read-only server gives to its
// reads, so that a read asked again is answered without reading an
// inventory again. Such a server changes nothing, so an answer stays true
// while the record does; another process may still write the record, and
// an answer is kept and given only for the data_version it was read at
// (sqlite.Store.DataVersion), read with no lock held. The files of an
// inventory in use are taken never to change in place: another inventory
// is put in use by a write of the record.
//
// Identical reads asked at once are read once (answerFlight), into a
// buffer of the read's own, on a context that ends when every request
// waiting for it has given up, or past flightDeadline. Each request is
// then answered from the buffer: the one that read with whatever it read,
// and the others only with an answer that shareable says any of them
// would have had. Another waiting request reads anew, once.
type answerCache struct {
	// version is the record's data_version now; an error leaves the read
	// to its handler, neither kept nor answered from the cache.
	version func(context.Context) (int64, error)

	mu sync.Mutex
	// seen is the data_version the kept answers and flights were read at.
	seen    int64
	answers map[string]*list.Element
	// order holds each *keptAnswer, the most recently used first.
	order   *list.List
	bytes   int
	flights map[string]*answerFlight
}

// keptAnswer is one complete answer: its status, the headers its handler
// set and its body.
type keptAnswer struct {
	key    string
	status int
	header http.Header
	body   []byte
}

// answerFlight is a read of one key being answered, at data_version
// version, on ctx. done is closed once it is, with answer set to the
// answer the requests that waited for it may be given, nil for one they
// may not (shareable). clients, guarded by the cache's mutex, are the
// contexts of the requests waiting for it, the one that reads included:
// once all have ended, cancel ends ctx, and no later request joins it.
type answerFlight struct {
	key     string
	version int64
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	answer  *keptAnswer
	clients []context.Context
}

// newAnswerCache returns the cache of a read-only server whose record's
// data_version version reads. A read-only server over the empty record it
// makes for a home without one keeps no answers: that store writes, and
// reads no data_version; it has nothing costly to answer.
func newAnswerCache(version func(context.Context) (int64, error)) *answerCache {
	return &answerCache{
		version: version,
		answers: map[string]*list.Element{},
		order:   list.New(),
		flights: map[string]*answerFlight{},
	}
}

// serve answers r, which the operation at pattern reads, with next or with
// the answer kept for the same request. A request whose client has gone is
// answered nothing.
func (cache *answerCache) serve(w http.ResponseWriter, r *http.Request, pattern string, next http.Handler) {
	cache.serveOnce(w, r, pattern, next, true)
}

// serveOnce is serve; with again, a request that waited for another's
// read it may not be answered from reads anew, once.
func (cache *answerCache) serveOnce(w http.ResponseWriter, r *http.Request, pattern string, next http.Handler, again bool) {
	if r.Context().Err() != nil {
		return
	}
	key, keyed := answerKey(r, pattern)
	if !keyed {
		next.ServeHTTP(w, r)
		return
	}
	version, err := cache.version(r.Context())
	if err != nil {
		next.ServeHTTP(w, r)
		return
	}

	flight, kept, reads := cache.join(r.Context(), key, version)
	switch {
	case kept != nil:
		kept.write(w)
	case reads:
		cache.read(w, r, flight, next)
	default:
		select {
		case <-flight.done:
		case <-r.Context().Done():
			cache.leave(flight)
			return
		}
		switch {
		case flight.answer != nil:
			flight.answer.write(w)
		case again:
			cache.serveOnce(w, r, pattern, next, false)
		default:
			writeError(w, errScansBusy)
		}
	}
}

// join answers the request with ctx for key, at data_version version: the
// answer kept for it, or the flight it waits for, or a new flight it is
// to read, true.
func (cache *answerCache) join(ctx context.Context, key string, version int64) (*answerFlight, *keptAnswer, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if version != cache.seen {
		cache.dropAll(version)
	}
	if element := cache.answers[key]; element != nil {
		cache.order.MoveToFront(element)
		return nil, element.Value.(*keptAnswer), false
	}
	if flight := cache.flights[key]; flight != nil {
		flight.clients = append(flight.clients, ctx)
		return flight, nil, false
	}

	bounded, cancelBound := context.WithTimeoutCause(context.WithoutCancel(ctx), flightDeadline(), errFlightLimit)
	shared, cancel := context.WithCancel(bounded)
	flight := &answerFlight{key: key, version: version, ctx: shared, done: make(chan struct{}), clients: []context.Context{ctx}}
	flight.cancel = func() {
		cancel()
		cancelBound()
	}
	cache.flights[key] = flight
	return flight, nil, true
}

// read reads flight with next for r, whose client reads it, into a buffer
// of its own, and answers r from it once every request waiting for it can
// be answered too.
func (cache *answerCache) read(w http.ResponseWriter, r *http.Request, flight *answerFlight, next http.Handler) {
	var own, shared *keptAnswer
	keep := false
	defer func() {
		cache.finish(flight, shared, keep)
		if own != nil {
			own.write(w)
		}
	}()
	defer flight.cancel()
	stop := context.AfterFunc(r.Context(), func() { cache.leave(flight) })
	defer stop()

	hold := &answerHold{}
	ctx := context.WithValue(flight.ctx, answerHoldKey{}, hold)
	ctx = context.WithValue(ctx, clientsGoneKey{}, func() bool { return cache.gone(flight) })
	ctx = storage.WithPaceMark(ctx, func() { hold.unkept.Store(true) })
	recorder := &answerRecorder{header: http.Header{}}
	next.ServeHTTP(recorder, r.WithContext(ctx))
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}

	own = &keptAnswer{key: flight.key, status: recorder.status, header: recorder.header, body: recorder.body}
	if recorder.headers == 1 && shareable(recorder.status) {
		shared = own
	}
	if shared != nil && recorder.status == http.StatusOK && !hold.unkept.Load() && len(recorder.body) <= maxAnswerBytes {
		now, err := cache.version(flight.ctx)
		keep = err == nil && now == flight.version
	}
}

// shareable reports whether an answer of status may be given to a request
// that waited for another's read: a success, or a refusal that depends
// only on the request and the record. A failure that passes, which the
// time, the store or another request's limit or leaving can cause, is
// not: 408, 409, 429, 499 and every 5xx.
func shareable(status int) bool {
	switch {
	case status == http.StatusOK:
		return true
	case status == http.StatusRequestTimeout, status == http.StatusConflict, status == http.StatusTooManyRequests, status == statusCanceled:
		return false
	default:
		return status >= 400 && status < 500
	}
}

// statusCanceled is the status of CANCELED.
const statusCanceled = 499

// finish ends flight with answer, which the requests that waited for it
// may be given, and keeps it when keep says so and the record is still at
// the version it was read at.
func (cache *answerCache) finish(flight *answerFlight, answer *keptAnswer, keep bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.flights[flight.key] == flight {
		delete(cache.flights, flight.key)
	}
	if keep && cache.seen == flight.version {
		cache.keep(answer)
	}
	flight.answer = answer
	close(flight.done)
}

// leave forgets the requests waiting for flight that have given up, and
// ends its read when none is left.
func (cache *answerCache) leave(flight *answerFlight) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	flight.clients = slices.DeleteFunc(flight.clients, func(client context.Context) bool { return client.Err() != nil })
	if len(flight.clients) > 0 {
		return
	}
	flight.cancel()
	if cache.flights[flight.key] == flight {
		delete(cache.flights, flight.key)
	}
}

// gone reports whether every request waiting for flight has given up.
func (cache *answerCache) gone(flight *answerFlight) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return flight.goneLocked()
}

func (flight *answerFlight) goneLocked() bool {
	for _, client := range flight.clients {
		if client.Err() == nil {
			return false
		}
	}
	return true
}

// clientsGoneKey keys, in the context of a read the cache reads for the
// requests waiting for it, what reports whether all of them have given up
// (clientGone).
type clientsGoneKey struct{}

// clientGone reports whether the client of the request with ctx has gone:
// its context ended, or, for a read others wait for, every one of theirs.
func clientGone(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	gone, _ := ctx.Value(clientsGoneKey{}).(func() bool)
	return gone != nil && gone()
}

// dropAll forgets every kept answer and every flight, read at another
// data_version than version. A flight already begun still answers those
// who wait for it, and is not kept.
func (cache *answerCache) dropAll(version int64) {
	cache.seen = version
	clear(cache.answers)
	cache.order.Init()
	cache.bytes = 0
	cache.flights = map[string]*answerFlight{}
}

// keep adds answer, removing the least recently used answers past the
// budget. An answer longer than the budget is not kept.
func (cache *answerCache) keep(answer *keptAnswer) {
	size := answer.size()
	if size > answerBudget {
		return
	}
	if element := cache.answers[answer.key]; element != nil {
		cache.remove(element)
	}
	for cache.bytes+size > answerBudget {
		cache.remove(cache.order.Back())
	}
	cache.answers[answer.key] = cache.order.PushFront(answer)
	cache.bytes += size
}

func (cache *answerCache) remove(element *list.Element) {
	answer := cache.order.Remove(element).(*keptAnswer)
	delete(cache.answers, answer.key)
	cache.bytes -= answer.size()
}

func (answer *keptAnswer) size() int {
	size := answerOverhead + len(answer.key) + len(answer.body)
	for name, values := range answer.header {
		size += len(name)
		for _, value := range values {
			size += len(value)
		}
	}
	return size
}

// write answers w with answer's headers and body, as its handler did.
func (answer *keptAnswer) write(w http.ResponseWriter) {
	for name, values := range answer.header {
		w.Header()[name] = slices.Clone(values)
	}
	w.WriteHeader(answer.status)
	_, _ = w.Write(answer.body)
}

// answerKey is what identifies the answer to r, a request the operation at
// pattern reads with: its method, path, query and body. false is a request
// whose answer is not kept: one that is not a read, one whose query cannot
// be read, and one that sets a time limit, reads a storage live or reads a
// Bucket without credentials, whose answer may depend on more than the
// request and the record. r's body, already read whole (readBody), is
// read again and put back.
func answerKey(r *http.Request, pattern string) (string, bool) {
	if r.Method != http.MethodGet && readOnlyPosts[pattern] == "" {
		return "", false
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || query.Has("max_duration_seconds") || query.Has("anonymous") {
		return "", false
	}
	if source := query["source"]; len(source) > 0 && !slices.Equal(source, []string{"inventory"}) {
		return "", false
	}

	body := []byte{}
	if r.Body != nil && r.Body != http.NoBody {
		body, err = io.ReadAll(r.Body)
		if err != nil {
			return "", false
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	digest := sha256.Sum256(body)

	return r.Method + " " + r.URL.EscapedPath() + "?" + query.Encode() + "\x00" + string(digest[:]), true
}

// answerRecorder keeps an answer as its handler writes it, for no client
// of its own: the headers its handler set, its status, how often the
// status was written, and its body. A write to it never fails.
type answerRecorder struct {
	header  http.Header
	status  int
	headers int
	wrote   bool
	body    []byte
}

func (recorder *answerRecorder) Header() http.Header {
	return recorder.header
}

func (recorder *answerRecorder) WriteHeader(status int) {
	recorder.headers++
	if !recorder.wrote {
		recorder.wrote = true
		recorder.status = status
	}
}

func (recorder *answerRecorder) Write(data []byte) (int, error) {
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}
	recorder.body = append(recorder.body, data...)
	return len(data), nil
}

// answerHoldKey keys, in the context of a request a read-only server may
// keep the answer to, its answerHold.
type answerHoldKey struct{}

// answerHold says whether an operation found its answer depends on more
// than its request and the record.
type answerHold struct {
	unkept atomic.Bool
}

// keepNoAnswer marks the answer to ctx's request as one a read-only server
// must not keep: an operation calls it when the answer depends on more than
// the request and the record, as a query that reads the time now does.
func keepNoAnswer(ctx context.Context) {
	if hold, ok := ctx.Value(answerHoldKey{}).(*answerHold); ok {
		hold.unkept.Store(true)
	}
}
