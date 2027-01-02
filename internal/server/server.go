// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package server serves the v1 API over net/http.
package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"runtime/debug"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// BuildStamp is the build of the executable serving a backend, settled by
// its composer (buildinfo.Stamp.Settled): getRecord reports it as given
// and reads nothing of the executable itself.
type BuildStamp struct {
	Version string
	Commit  string
	Date    string
}

// Backend is the domain and record the handler serves. A handler built
// from the zero Backend answers every operation NOT_IMPLEMENTED.
type Backend struct {
	// Build is the settled build of the executable serving this backend.
	Build BuildStamp

	// ReadOnly refuses with READ_ONLY, before its handler runs, every
	// operation that is not a read of the record (readOnlyAnswers) and
	// every read that asks for a storage live. getRecord then reports
	// read_only and no live.* or inventory.create feature; each storage
	// is reported with its stored live_listing. With a RecordVersion, the
	// handler then keeps its answers to reads (answerCache) while that
	// version stays as it is.
	ReadOnly bool

	// Service writes registered paths and owns their validation.
	Service *storage.Service

	// Explore serves read-only browsing, Bucket folder resolution, usage
	// reports, path patterns, public-bucket reads and grouped inventory
	// reads. A Backend with a Service requires it, as the operations on
	// registered paths resolve the path a request names through it:
	// NewHandler and NewLoggedHandler panic on a Backend with a Service and
	// no Explore, and NewBoundHandler refuses one
	// (errServiceWithoutExplore). The Service and Explore are given one
	// cursor secret (storage.New, explore.New): the handlers refuse, in
	// the same way, a Backend whose two differ (errCursorSecretsDiffer).
	Explore *explore.Service

	// Store reads what the record holds, each read in one snapshot. A
	// backend without a store leaves Store nil, the interface itself, and
	// the operations that read it are NOT_IMPLEMENTED. A nil pointer of a
	// store's type is not an absent store: each read through it fails.
	Store Store

	// RecordVersion reads the version of the record a ReadOnly handler
	// keeps its answers for (answerCache): an answer is kept and given
	// only while the version reads the same. A request whose version read
	// fails is answered from the record, neither from nor into the kept
	// answers, which stay. nil keeps no answers.
	RecordVersion func(context.Context) (int64, error)

	// Observer gives a path a call registers its first observation; nil
	// takes none.
	Observer *storage.Refresher

	// Refresher reads storage again for refreshPath; nil leaves it
	// NOT_IMPLEMENTED.
	Refresher *storage.Refresher

	// PlanUses records which refresh plans completions used. A caller that
	// builds a Backend for each request passes each the same one. Backends
	// that leave it nil share one the handler keeps for its life.
	PlanUses PlanUses

	// Home is the record's home on the server's machine, as getRecord
	// reports it; "" leaves getRecord NOT_IMPLEMENTED, unless NoHome.
	Home string

	// NoHome makes getRecord answer home_path null, and shows a managed or
	// received inventory, in itself and in a storage's inventory_use, at
	// /inventories/<storage>/<inventory> on every OS (shownFolder). That
	// names no file of the server's machine: every read, use and deletion
	// finds the files under ListingHome. Home is then "". It does not
	// change where the record is stored.
	NoHome bool

	// Name is the server's name, as getRecord reports it; "" is "varve".
	Name string

	// Features, when not nil, are the features getRecord reports in place
	// of this build's: what the server composed over this backend serves.
	// path-patterns is added when the Service supports it, and a
	// read-only server leaves out what it refuses, as for this build's.
	// Each is reported once.
	Features []string

	// ListingHome is Home with every symbolic link in its path resolved
	// once, when the backend is composed, as the lister resolved it: the
	// root below which a managed or received listing is read again,
	// following no link. A home whose link is retargeted later can then
	// only refuse a read, never serve one from the new target. "" reads no
	// managed or received listing unless InventoryLocation resolves it.
	ListingHome string

	// InventoryLocation, when non-nil, resolves the storage artifact location
	// (such as a local folder or object-store dataset URI) of a usable
	// inventory for patchStorage and named refreshes. When nil, managed and
	// received inventories resolve under ListingHome and external inventories
	// use their recorded location.
	InventoryLocation func(context.Context, storage.InventoryRecord) (string, error)

	// Mounts reads the mount table of the server's machine for
	// listMachineMounts; nil leaves it NOT_IMPLEMENTED.
	Mounts func(context.Context) ([]mounts.Entry, error)

	// FilesystemAdded registers Varve's own paths when the Filesystem
	// createStorage has just added, or found recorded, holds the record's
	// home; it never fails the request. nil registers none.
	FilesystemAdded func(context.Context, extid.StorageID)

	// Receiver records the listings at drop-offs (DropOffs) as received
	// inventories; nil leaves commitInventory NOT_IMPLEMENTED.
	Receiver InventoryReceiver

	// DropOffs keeps what clients put for the server to record; nil offers
	// no drop-off, and leaves reserveDropOff, uploadDropOffFile and
	// commitInventory NOT_IMPLEMENTED.
	DropOffs DropOffStore

	// ToolAvailable probes whether an external command-line tool (such as
	// duckdb) is installed on the server host for listReportFormats; nil
	// treats required external tools as unavailable.
	ToolAvailable func(name string) bool

	// Lister lists a storage as a new inventory and settles every listing
	// no process carries any more; nil leaves createInventory
	// NOT_IMPLEMENTED and settles nothing.
	Lister InventoryLister

	// InventoryDeleter deletes an inventory and what its lister wrote;
	// nil leaves deleteInventory NOT_IMPLEMENTED.
	InventoryDeleter InventoryDeleter
}

// InventoryLister is the inventory lifecycle and analysis capability served by
// Backend.Lister.
type InventoryLister interface {
	Create(ctx context.Context, id extid.StorageID, request storage.InventoryCreateRequest) (storage.InventoryRecord, bool, error)
	Cancel(ctx context.Context, id extid.Payload) (storage.InventoryChange, error)
	Resume(ctx context.Context, id extid.Payload) (storage.InventoryChange, error)
	Analyze(ctx context.Context, id extid.StorageID, options storage.FiguresOptions) (storage.InventoryChange, error)
	RefreshMachine(ctx context.Context, machineID extid.Payload) ([]storage.FilesystemRefresh, error)
	ReadSettled(ctx context.Context, read func() ([]storage.InventoryRecord, error)) ([]storage.InventoryRecord, error)
	ReadSettledBy(ctx context.Context, by storage.SettledBy, read func() ([]storage.InventoryRecord, error)) ([]storage.InventoryRecord, error)
	SettleStopped(ctx context.Context, id *extid.StorageID) error
	WithDetails(ctx context.Context, record storage.InventoryRecord) storage.InventoryRecord
	WithProgress(record storage.InventoryRecord) storage.InventoryRecord
	ShowAnalysis(record storage.InventoryRecord, id extid.Payload) storage.InventoryRecord
	Close(ctx context.Context) error
}

// InventoryReceiver is the received-inventory commit capability served by
// Backend.Receiver.
type InventoryReceiver interface {
	Commit(ctx context.Context, drops storage.DropOffs, id extid.StorageID, request storage.InventoryCommitRequest) (storage.Received, error)
}

// DropOffStore is the drop-off reservation, upload, opening, and cleanup
// capability served by Backend.DropOffs.
type DropOffStore interface {
	storage.DropOffs
	Offers() []dropoff.Offer
	Reserve(ctx context.Context, wanted dropoff.Reservation) (dropoff.DropOff, error)
	Put(ctx context.Context, file dropoff.File) (dropoff.Stored, error)
	RemoveStorage(ctx context.Context, id extid.StorageID) error
}

// InventoryDeleter is the inventory deletion capability served by
// Backend.InventoryDeleter.
type InventoryDeleter interface {
	Delete(ctx context.Context, id extid.Payload) (storage.InventoryDeletion, error)
}

var (
	_ InventoryLister   = (*storage.InventoryLister)(nil)
	_ InventoryReceiver = (*storage.InventoryReceiver)(nil)
	_ DropOffStore      = (*dropoff.DropOffs)(nil)
	_ InventoryDeleter  = (*storage.InventoryDeleter)(nil)
)

// handlerLife is what a handler keeps for its life. A refresh plan is made
// and completed through one handler, unless a host shares its plans
// (HandlerLimits.PlanSecret), so NewBoundHandler gives the operations of every
// request the same one.
type handlerLife struct {
	// planKey is what the refresh plans of every Backend are signed under.
	planKey planKey

	// planUses records the used plans of each Backend that gives no PlanUses
	// of its own.
	planUses PlanUses

	// uploads bounds the drop-off file uploads sent to the handler.
	uploads uploadLimits
}

type operations struct {
	handlerLife
	backend Backend

	// anchors seals the anchors of cursors (newOperations).
	anchors anchorSealer

	// plans signs the refresh plans of backend.
	plans planSigner
}

// newOperations serves backend for the handler whose life is life. The key
// that encrypts a cursor's anchor (pathAnchor) is derived from the
// Service's cursor secret, so handlers over services given one secret take
// each other's cursors. A backend without a Service, which serves only
// reads of the record, seals them under a key of its own, for the handler's
// life (NewLoggedHandler); NewBoundHandler refuses one. Its refresh plans
// are signed under a key derived from it (planKey.signer). A backend with a
// Service and no Explore is refused (errServiceWithoutExplore), and so is
// one whose Service and Explore were given different cursor secrets
// (errCursorSecretsDiffer).
func newOperations(backend Backend, life handlerLife) (*operations, error) {
	var key [32]byte
	if backend.Service == nil {
		rand.Read(key[:])
	} else {
		if backend.Explore == nil {
			return nil, errServiceWithoutExplore
		}
		if backend.Service.CursorSecretID() != backend.Explore.CursorSecretID() {
			return nil, errCursorSecretsDiffer
		}
		key = backend.Service.PathAnchorKey()
	}
	if backend.PlanUses != nil {
		life.planUses = backend.PlanUses
	}
	return &operations{handlerLife: life, backend: backend, anchors: newAnchorSealer(key), plans: life.planKey.signer(key)}, nil
}

// errServiceWithoutExplore refuses a Backend with a Service and no
// Explore: the operations on registered paths resolve the path a request
// names (readResolved, pathNotRegistered) through Explore, and would
// otherwise answer for the path as given.
var errServiceWithoutExplore = errors.New("server: a Backend with a Service needs Explore, which resolves the paths its operations name")

// errCursorSecretsDiffer refuses a Backend whose Service and Explore were
// given different cursor secrets (storage.CursorSecretID). One handler over
// such a Backend pages as it should; a composer that builds the Backend
// again, for each request or after a restart with the secret it keeps,
// would then take one kind of cursor and refuse the other as invalid.
var errCursorSecretsDiffer = errors.New("server: a Backend's Service and Explore were given different cursor secrets; give both the same one")

var errNotImplemented = apierr.New(apierr.CodeNotImplemented, "operation is not implemented", nil)

// NewHandler is NewLoggedHandler logging to the default logger.
func NewHandler(backend Backend) http.Handler {
	return NewLoggedHandler(backend, slog.Default())
}

// NewLoggedHandler mounts the v1 operations over backend under /api/v1.
// What a request meets that its answer does not carry, an internal error's
// cause, a failure of the record or files a deletion left, is logged to
// logger. It panics on a Backend with a Service and no Explore, or whose
// Service and Explore were given different cursor secrets, as a composition
// that sets one is wrong.
func NewLoggedHandler(backend Backend, logger *slog.Logger) http.Handler {
	return newLoggedHandler(backend, logger, HandlerLimits{})
}

func newLoggedHandler(backend Backend, logger *slog.Logger, limits HandlerLimits) http.Handler {
	served, err := newOperations(backend, limits.life())
	if err != nil {
		panic(err)
	}
	return newHandler(backend, served, nil, logger)
}

// newHandler mounts the v1 operations under /api/v1. backend gives what is
// fixed for the handler's life, ReadOnly and RecordVersion. fixed serves
// every request, or, when bind is not nil, the operations it gives each
// request before it is routed (NewBoundHandler). A nil logger is the
// default logger.
func newHandler(backend Backend, fixed *operations, bind func(*http.Request) (*operations, error), logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	var served apiv1.StrictServerInterface = fixed
	if bind != nil {
		served = boundOperations{}
	}
	mux := http.NewServeMux()
	strict := apiv1.NewStrictHandlerWithOptions(served, strictMiddlewares(backend), apiv1.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  invalidRequest,
		ResponseErrorHandlerFunc: operationError,
	})
	apiv1.HandlerWithOptions(strict, apiv1.StdHTTPServerOptions{
		BaseURL:          "/api/v1",
		BaseRouter:       parameterRouter{mux},
		ErrorHandlerFunc: invalidRequest,
	})
	noOperation := refuseRoute(mux)
	mux.HandleFunc("/", noOperation)
	var answers *answerCache
	if backend.ReadOnly && backend.RecordVersion != nil {
		answers = newAnswerCache(backend.RecordVersion)
	}

	return apiHandler{readOnly: backend.ReadOnly, Handler: http.HandlerFunc(func(original http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), loggerKey{}, logger))
		w := &startedWriter{ResponseWriter: original}
		defer recoverPanic(w, r)
		ops := fixed
		if bind != nil {
			bound, err := bind(r)
			if failure := (*apierr.Error)(nil); errors.As(err, &failure) {
				logRecordFailure(r.Context(), failure)
				WriteListenerRefusal(w, failure)
				return
			}
			if err != nil {
				operationError(w, r, err)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), boundOpsKey{}, bound))
			ops = bound
		}

		// ServeMux cleans the escaped path and preserves a trailing slash.
		escaped := r.URL.EscapedPath()
		clean := path.Clean(escaped)
		if clean != "/" && strings.HasSuffix(escaped, "/") {
			clean += "/"
		}
		if !strings.HasPrefix(escaped, "/") || escaped != clean {
			writeError(w, errNoRoute)
			return
		}

		// ServeMux also matches HEAD to GET routes, and no operation takes HEAD.
		if r.Method == http.MethodHead {
			noOperation(w, r)
			return
		}

		// An operation reads and checks the form of its body before it
		// checks anything else of the request, its query included, so a
		// fault of the body is the one reported. The body is read through
		// the server's own writer, which closes the connection after a body
		// over the budget; a refusal of the body is written through w, so a
		// panic after it aborts the answer.
		_, pattern := mux.Handler(r)
		if pattern == "/" {
			mux.ServeHTTP(w, r)
			return
		}
		// A read-only server refuses an operation that cannot be a read
		// once it is routed, and so before its body is read.
		if backend.ReadOnly && !readOnlyRoute(pattern) {
			writeError(w, errReadOnly)
			return
		}
		if streamed, ok := streamedRoutes[pattern]; ok {
			var done func()
			r, done = ops.uploads.accept(w, original, r, streamed)
			defer done()
			if r == nil {
				return
			}
		} else if !readBody(w, original, r, pattern) {
			return
		}
		if answers != nil {
			answers.serve(w, r, pattern, mux)
			return
		}
		mux.ServeHTTP(w, r)
	})}
}

// apiHandler is the v1 API over a backend, which says whether it answers
// only reads, so that a browser server in front of it can tell.
type apiHandler struct {
	http.Handler
	readOnly bool
}

// ReadOnly reports whether the handler's backend is read-only.
func (handler apiHandler) ReadOnly() bool {
	return handler.readOnly
}

// ReadOnlyWriteTimeout is how long a listener of a read-only server gives
// one request, from when it has read the request, to be answered: longer
// than any read the server answers (flightDeadline), so that a client that
// takes its answer slowly, or not at all, holds neither its connection nor
// the answer past it. A test shortens it.
var ReadOnlyWriteTimeout = 5 * time.Minute

// readOnlyHandler is an http.Handler that reports whether its backend answers
// only reads.
type readOnlyHandler interface {
	ReadOnly() bool
}

var _ readOnlyHandler = apiHandler{}

// WriteTimeout is the http.Server WriteTimeout of a listener of api:
// ReadOnlyWriteTimeout for a read-only server's (ReadOnly), and none for
// any other, whose reads and writes of the storage have no such bound.
func WriteTimeout(api http.Handler) time.Duration {
	if readOnly, ok := api.(readOnlyHandler); ok && readOnly.ReadOnly() {
		return ReadOnlyWriteTimeout
	}
	return 0
}

// startedWriter notes whether the answer to a request has begun.
type startedWriter struct {
	http.ResponseWriter
	started bool
}

func (w *startedWriter) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *startedWriter) Write(data []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(data)
}

// Unwrap lets http.ResponseController reach the server's writer.
func (w *startedWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// recoverPanic, deferred, answers a request whose handling panicked as an
// internal error: the panic value and stack are logged with its request ID
// and never reach the answer, which may carry untrusted names. When the
// answer has already begun it cannot be replaced, so the request is
// aborted as net/http aborts it.
func recoverPanic(w *startedWriter, r *http.Request) {
	value := recover()
	if value == nil {
		return
	}
	if value == http.ErrAbortHandler {
		panic(value)
	}

	cause := fmt.Errorf("panic: %v\n%s", value, debug.Stack())
	if w.started {
		requestLogger(r.Context()).ErrorContext(r.Context(), "unexpected server error", "request_id", newRequestID(), "error", cause.Error())
		panic(http.ErrAbortHandler)
	}
	operationError(w, r, cause)
}

var errNoRoute = apierr.New(apierr.CodeNotFound, "no such route", nil)

// routeMethods are the methods an operation can take, in the order Allow
// lists them.
var routeMethods = []string{
	http.MethodDelete,
	http.MethodGet,
	http.MethodPatch,
	http.MethodPost,
	http.MethodPut,
}

// refuseRoute answers a request that no operation of mux takes. When an
// operation has its route under another method it is refused with 405 and
// those methods in Allow; otherwise the route is unknown and answers 404.
func refuseRoute(mux *http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var allow []string
		for _, method := range routeMethods {
			probe := &http.Request{Method: method, Host: r.Host, URL: r.URL}
			if _, pattern := mux.Handler(probe); pattern != "/" {
				allow = append(allow, method)
			}
		}
		if len(allow) == 0 {
			writeError(w, errNoRoute)
			return
		}

		w.Header().Set("Allow", strings.Join(allow, ", "))
		writeError(w, apierr.New(apierr.CodeInvalidRequest, "method not allowed", nil).WithHTTPStatus(http.StatusMethodNotAllowed))
	}
}

// loggerKey holds, in a request's context, the logger of the handler
// serving it.
type loggerKey struct{}

// requestLogger returns the logger of the handler serving ctx's request, or
// the default logger when ctx is not a request's.
func requestLogger(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok {
		return logger
	}

	return slog.Default()
}

// invalidRequest answers a request the generated layer cannot bind. A
// decoder's own refusal is answered as it is.
func invalidRequest(w http.ResponseWriter, _ *http.Request, err error) {
	writeError(w, requestError(err))
}

// requestError is the INVALID_REQUEST refusal of a fault of a request,
// naming the member or parameter at fault, or err itself when it is a
// refusal already.
func requestError(err error) *apierr.Error {
	var failure *apierr.Error
	if errors.As(err, &failure) {
		return failure
	}
	return apierr.New(apierr.CodeInvalidRequest, requestMessage(err), requestDetails(err))
}

// operationError answers an operation's failure, and logs it when it is
// unexpected or a failure of the record. A failure that a context error
// caused once the request's own context is done is the request's
// cancellation, whatever classified it, and is not logged.
func operationError(w http.ResponseWriter, r *http.Request, err error) {
	var detached detachedFailure
	if !errors.As(err, &detached) && r.Context().Err() != nil && isContextError(err) {
		err = canceled(err)
	}
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		failure = apierr.Wrap(apierr.CodeInternal, "internal error", nil, err)
	}

	if failure.Code() == apierr.CodeInternal {
		requestID := failure.RequestID()
		if requestID == nil {
			id := newRequestID()
			failure = failure.WithRequestID(id)
			requestID = &id
		}
		cause := failure.Unwrap()
		if cause == nil {
			cause = err
		}
		requestLogger(r.Context()).ErrorContext(r.Context(), "unexpected server error", "request_id", *requestID, "error", cause.Error())
	} else {
		logRecordFailure(r.Context(), failure)
	}

	writeError(w, failure)
}

// logRecordFailure logs err to the request's logger when it is a failure
// of the record (apierr.IsRecordFailure) that is not answered as the
// request's cancellation: once for each failure, whether a request or
// only one item or refresh of its answer failed.
func logRecordFailure(ctx context.Context, err error) {
	var failure *apierr.Error
	if !apierr.IsRecordFailure(err) || !errors.As(err, &failure) || failure.Code() == apierr.CodeCanceled {
		return
	}
	cause := err
	if failure.Unwrap() != nil {
		cause = failure.Unwrap()
	}
	requestLogger(ctx).ErrorContext(ctx, "record failure", "message", failure.Message(), "error", cause.Error())
}

// WriteListenerRefusal writes a v1 error for a request refused at the HTTP listener.
func WriteListenerRefusal(w http.ResponseWriter, failure *apierr.Error) {
	writeError(w, failure.WithRequestID(newRequestID()))
}

func newRequestID() string {
	return "req-" + rand.Text()
}

func writeError(w http.ResponseWriter, failure *apierr.Error) {
	body := apiv1.Error{Error: apiv1.ErrorBody{
		Code:      apiv1.ErrorCode(failure.Code()),
		Message:   failure.Message(),
		Details:   failure.Details(),
		RequestID: failure.RequestID(),
	}}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(failure.HTTPStatus())
	_ = json.NewEncoder(w).Encode(body)
}
