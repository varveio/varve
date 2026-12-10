// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"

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

// flightLimit bounds a read that others may wait for, which no one
// client's leaving ends: past it the read fails as any read that is
// cancelled does, and frees what it holds. It is the longest an
// operation reads (storage.UsageTimeout). A test shortens it.
var flightLimit = storage.UsageTimeout

// answerCache keeps the complete answers a read-only server gives to its
// reads, so that a read asked again is answered without reading the record
// or an inventory again. Such a server changes nothing, so an answer stays
// true while the record does; another process may still write the record,
// and every kept answer is dropped once SQLite's data_version of it
// changes (sqlite.Store.DataVersion). The files of an inventory in use are
// taken never to change in place: another inventory is put in use by a
// write of the record. Identical reads asked at once are read once, on a
// context no one client can cancel: the first is answered as it is read,
// and the others with the same answer.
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

// answerFlight is a read of one key being answered; done is closed once it
// is, with answer set to its complete answer, kept or not, nil when it has
// none to share: one too long, or a read that failed to finish.
type answerFlight struct {
	done   chan struct{}
	answer *keptAnswer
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
// the answer kept for the same request.
func (cache *answerCache) serve(w http.ResponseWriter, r *http.Request, pattern string, next http.Handler) {
	key, keyed := answerKey(r, pattern)
	if !keyed {
		next.ServeHTTP(w, r)
		return
	}

	// The version is read under the lock, so that an older one never
	// replaces a newer one.
	cache.mu.Lock()
	version, err := cache.version(r.Context())
	if err != nil {
		cache.mu.Unlock()
		next.ServeHTTP(w, r)
		return
	}
	if version != cache.seen {
		cache.dropAll(version)
	}
	if element := cache.answers[key]; element != nil {
		cache.order.MoveToFront(element)
		cache.mu.Unlock()
		element.Value.(*keptAnswer).write(w)
		return
	}
	if flight := cache.flights[key]; flight != nil {
		cache.mu.Unlock()
		select {
		case <-flight.done:
			if flight.answer != nil {
				flight.answer.write(w)
				return
			}
			next.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
		return
	}
	flight := &answerFlight{done: make(chan struct{})}
	cache.flights[key] = flight
	cache.mu.Unlock()

	var answer *keptAnswer
	keep := false
	defer func() {
		cache.mu.Lock()
		if cache.flights[key] == flight {
			delete(cache.flights, key)
		}
		if keep {
			now, err := cache.version(context.Background())
			if err == nil && now == version && cache.seen == version {
				cache.keep(answer)
			}
		}
		flight.answer = answer
		cache.mu.Unlock()
		close(flight.done)
	}()

	recorder := &answerRecorder{ResponseWriter: w, header: http.Header{}}
	hold := &answerHold{}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), flightLimit)
	defer cancel()
	shared := context.WithValue(bounded, answerHoldKey{}, hold)
	next.ServeHTTP(recorder, r.WithContext(shared))
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}
	if recorder.headers == 1 && !recorder.tooLong {
		answer = &keptAnswer{key: key, status: recorder.status, header: recorder.header, body: bytes.Clone(recorder.body)}
		keep = recorder.status == http.StatusOK && !hold.unkept.Load()
	}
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

// answerRecorder passes an answer through to the caller and keeps a copy of
// it: the headers its handler set, its status, how often the status was
// written, and its body up to maxAnswerBytes.
type answerRecorder struct {
	http.ResponseWriter
	header  http.Header
	status  int
	headers int
	wrote   bool
	body    []byte
	tooLong bool
}

func (recorder *answerRecorder) Header() http.Header {
	return recorder.header
}

func (recorder *answerRecorder) WriteHeader(status int) {
	recorder.headers++
	if !recorder.wrote {
		recorder.wrote = true
		recorder.status = status
		for name, values := range recorder.header {
			recorder.ResponseWriter.Header()[name] = slices.Clone(values)
		}
	}
	recorder.ResponseWriter.WriteHeader(status)
}

func (recorder *answerRecorder) Write(data []byte) (int, error) {
	if !recorder.wrote {
		recorder.WriteHeader(http.StatusOK)
	}
	if !recorder.tooLong {
		if len(recorder.body)+len(data) > maxAnswerBytes {
			recorder.tooLong = true
			recorder.body = nil
		} else {
			recorder.body = append(recorder.body, data...)
		}
	}
	return recorder.ResponseWriter.Write(data)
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
