// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/storage"
)

// readOnlyAnswers classifies every operation of the contract, by its
// operationId, for a read-only server (Backend.ReadOnly): true for one it
// answers, which reads the record and the local inventories in use and
// nothing else, and false for one it refuses with READ_ONLY. An operation missing
// here is refused, and a test fails for it, so none ships unclassified.
var readOnlyAnswers = map[string]bool{
	"getRecord":         true,
	"listStorage":       true,
	"listProtocols":     true,
	"listReportFormats": true,
	"getStorage":        true,
	"listPaths":         true,
	"getPath":           true,
	"queryPaths":        true,
	"queryPathsGet":     true,
	"listEntries":       true,
	"getUsage":          true,
	"getPathPatterns":   true,
	"listTagKeys":       true,
	"listTagValues":     true,
	"listInventories":   true,
	"getInventory":      true,
	"listMachines":      true,
	"getMachine":        true,

	// They read a Bucket the record does not hold.
	"listPublicBucketEntries":     false,
	"getPublicBucketUsage":        false,
	"getPublicBucketPathPatterns": false,

	// They show the AWS accounts and profiles of the server's machine,
	// and a machine's folders by their absolute paths.
	"listCloudAccounts": false,
	"getCloudAccount":   false,
	"getMachineUsage":   false,

	// They read the server's machine.
	"listMachineMounts":             false,
	"checkMachineFilesystemMarkers": false,

	// They write, or ask a provider.
	"updateRecordMachine": false,
	"addMachine":          false,
	"updateMachine":       false,
	"refreshMachine":      false,
	"addStorage":          false,
	"checkNewStorage":     false,
	"checkStorage":        false,
	"updateStorage":       false,
	"removeStorage":       false,
	"writeStorageMarker":  false,
	"registerPath":        false,
	"updatePath":          false,
	"unregisterPath":      false,
	"refreshPath":         false,
	"beginPathRefresh":    false,
	"completePathRefresh": false,
	"relinkPath":          false,
	"applyPathBatch":      false,
	"addCloudAccount":     false,
	"updateCloudAccount":  false,
	"removeCloudAccount":  false,
	"createInventory":     false,
	"reserveDropOff":      false,
	"uploadDropOffFile":   false,
	"commitInventory":     false,
	"deleteInventory":     false,
	"cancelInventory":     false,
	"resumeInventory":     false,
	"analyzeInventory":    false,
}

// readOnlyPosts are the routes of the queries that read with a POST, by
// the operation each is: a read-only server answers them.
var readOnlyPosts = map[string]string{
	"POST /api/v1/paths/query": "queryPaths",
}

// readOnlyRoute reports whether the operation routed at pattern can be a
// read a read-only server answers: a GET, or one of readOnlyPosts.
func readOnlyRoute(pattern string) bool {
	return strings.HasPrefix(pattern, http.MethodGet+" ") || readOnlyPosts[pattern] != ""
}

// The reasons a read-only server gives in the details of READ_ONLY;
// storage.ReadOnlyRemoteInventory is the third.
const (
	// readOnlyOperation is the reason for an operation it does not answer.
	readOnlyOperation = "operation"
	// readOnlyLiveRead is the reason for a read that asks for a storage live.
	readOnlyLiveRead = "live_read"
)

var errReadOnly = apierr.New(apierr.CodeReadOnly, "This Varve server is read-only.", map[string]any{"reason": readOnlyOperation})

// ErrLiveReadOnly is the refusal, by a read-only server, of a read that
// asks for a storage live.
var ErrLiveReadOnly = apierr.New(apierr.CodeReadOnly, "This Varve server is read-only and reads no storage live.", map[string]any{"reason": readOnlyLiveRead})

// The bounds of the reads a read-only server answers, which anyone who can
// reach it may ask.
const (
	// readOnlyUsageDepth is the deepest usage report: the answer, and the
	// memory it takes, grow with every level. At the root of a Bucket of
	// five million objects depth 3 is about 5 MB, and depth 100 700 MB
	// and over 4 GB of the server's memory.
	readOnlyUsageDepth = 3
	// readOnlyStatusTags is the most tag conditions of getRecord's status
	// view, each a condition of its query.
	readOnlyStatusTags = 16
	// readOnlyScans is the most requests that read inventories at once
	// (readsInventories); a usage report reads one with a worker for every
	// processor.
	readOnlyScans = 2
	// readOnlyWaiting is the most such requests that wait for a turn; one
	// more is answered UNAVAILABLE at once.
	readOnlyWaiting = 16
)

// scanWait is the longest a request that reads inventories waits for its
// turn before it is answered UNAVAILABLE. A test shortens it.
var scanWait = 15 * time.Second

// InventoryReadLimit is the longest a read-only server reads inventories
// for one request once it has its turn, whatever the request asks: past
// it the read is ended and answered UNAVAILABLE. A test shortens it.
var InventoryReadLimit = explore.UsageTimeout

var errScansBusy = apierr.New(apierr.CodeUnavailable, "the server is reading inventories for other requests; try again in a moment", nil)

// errReadLimit is the cause of the end of a read at InventoryReadLimit.
var errReadLimit = errors.New("the read reached the server's time limit")

// readOnlyMiddleware is the strict middleware of a read-only server: an
// operation it does not answer, and a read it answers that asks for a
// storage live, are refused with READ_ONLY before the handler runs, and a
// read past the server's bounds (readOnlyBounds) with INVALID_REQUEST. At
// most readOnlyScans requests that read inventories are answered at once
// (scanGate), each for at most InventoryReadLimit once admitted: that
// limit, or a kept read's (flightDeadline), ends a read with UNAVAILABLE.
// A request for patterns takes its own turn only where it reads one
// (scanGateKey), and getPath where it reads one to decide a path
// (scanAdmitKey). The answer to a read is shown as readOnlyAnswer shows
// it. The generated layer names an operation by its operationId with the
// first letter in upper case.
func readOnlyMiddleware(scans *scanGate) apiv1.StrictMiddlewareFunc {
	return func(next apiv1.StrictHandlerFunc, operation string) apiv1.StrictHandlerFunc {
		answered := readOnlyAnswers[strings.ToLower(operation[:1])+operation[1:]]

		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request any) (any, error) {
			if !answered {
				return nil, errReadOnly
			}
			if readsLive(request) {
				return nil, ErrLiveReadOnly
			}
			if err := readOnlyBounds(request); err != nil {
				return nil, err
			}
			if readsInventories(request) {
				admitted, leave, err := scans.AdmitRead(ctx)
				if err != nil {
					return nil, err
				}
				defer leave()
				ctx = admitted
			} else if admitsInventoryReads(request) {
				ctx = context.WithValue(ctx, scanGateKey{}, scans)
			} else if groupsReadInventories(request) {
				// A grouped query takes a turn where it reads the
				// inventory in use of a Filesystem.
				ctx = context.WithValue(ctx, scanAdmitKey{}, storage.Admission(scans))
			} else if _, ok := request.(apiv1.GetPathRequestObject); ok {
				// getPath reads an inventory only to decide a Bucket key
				// without its final slash, and takes a turn for that read.
				ctx = context.WithValue(ctx, scanAdmitKey{}, storage.Admission(scans))
			}
			response, err := next(ctx, w, r, request)
			if err != nil {
				return nil, limitReached(ctx, err)
			}
			return readOnlyAnswer(response)
		}
	}
}

// limitReached is err, or UNAVAILABLE when the read ended at the server's
// read limit (errReadLimit) or a kept read's (errFlightLimit).
func limitReached(ctx context.Context, err error) error {
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errReadLimit), errors.Is(err, errReadLimit):
		seconds := int64(InventoryReadLimit / time.Second)
		return apierr.New(apierr.CodeUnavailable, fmt.Sprintf("the read took longer than the %d seconds this server allows", seconds), nil)
	case errors.Is(cause, errFlightLimit):
		return apierr.New(apierr.CodeUnavailable, "the read took longer than this server allows", nil)
	}
	return err
}

var _ storage.Admission = (*scanGate)(nil)

// AdmitRead takes a turn as enter does and gives the read the server's
// limit from then on: the context it returns ends at InventoryReadLimit,
// with errReadLimit as its cause, and so does what it returns to give
// the turn back. A read admitted so has that one deadline.
func (gate *scanGate) AdmitRead(ctx context.Context) (context.Context, func(), error) {
	leave, err := gate.enter(ctx)
	if err != nil {
		return nil, nil, err
	}
	limited, cancel := context.WithTimeoutCause(ctx, InventoryReadLimit, errReadLimit)
	return limited, func() {
		cancel()
		leave()
	}, nil
}

// AdmitWrite refuses every write on a read-only server with READ_ONLY.
func (*scanGate) AdmitWrite(context.Context) error {
	return errReadOnly
}

// scanGate admits the requests that read inventories, first come first
// served: at most limit at once, and at most room more waiting in line.
// A turn given back goes to the first in line.
type scanGate struct {
	limit, room int

	mu    sync.Mutex
	taken int
	line  []*gateWaiter
}

// gateWaiter is a request in line: ready is closed once granted gives it a
// turn.
type gateWaiter struct {
	ready   chan struct{}
	granted bool
}

func newScanGate(turns, waiting int) *scanGate {
	return &scanGate{limit: turns, room: waiting}
}

// enter takes a turn, and returns what gives it back. With none free, or
// others in line, it waits at most scanWait, among at most room others;
// past either bound it answers UNAVAILABLE. A request whose client has
// gone (clientGone), when it asks or when its turn comes, answers CANCELED
// and takes none.
func (gate *scanGate) enter(ctx context.Context) (func(), error) {
	gate.mu.Lock()
	if clientGone(ctx) {
		gate.mu.Unlock()
		return nil, errGone
	}
	if gate.taken < gate.limit && len(gate.line) == 0 {
		gate.taken++
		gate.mu.Unlock()
		return gate.leave, nil
	}
	if len(gate.line) >= gate.room {
		gate.mu.Unlock()
		return nil, errScansBusy
	}
	waiter := &gateWaiter{ready: make(chan struct{})}
	gate.line = append(gate.line, waiter)
	gate.mu.Unlock()

	wait := time.NewTimer(scanWait)
	defer wait.Stop()
	var refusal error
	select {
	case <-waiter.ready:
	case <-wait.C:
		refusal = errScansBusy
	case <-ctx.Done():
		refusal = errGone
	}

	gate.mu.Lock()
	if !waiter.granted {
		gate.line = slices.DeleteFunc(gate.line, func(other *gateWaiter) bool { return other == waiter })
		gate.mu.Unlock()
		return nil, refusal
	}
	gone := clientGone(ctx)
	gate.mu.Unlock()
	if gone {
		gate.leave()
		return nil, errGone
	}
	return gate.leave, nil
}

// leave gives a turn back, to the first in line if any waits.
func (gate *scanGate) leave() {
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if len(gate.line) == 0 {
		gate.taken--
		return
	}
	first := gate.line[0]
	gate.line = gate.line[1:]
	first.granted = true
	close(first.ready)
}

var errGone = apierr.New(apierr.CodeCanceled, "the request was canceled", nil)

// groupsReadInventories reports whether request is a query of paths, in
// either form, that asks for groups or a summary from figures other than
// the record's alone, which reads the inventory in use of each Filesystem
// with a matching path (explore.Service.ReadGroupInventories).
func groupsReadInventories(request any) bool {
	switch request := request.(type) {
	case apiv1.QueryPathsRequestObject:
		body := request.Body
		return body != nil && body.Include != nil &&
			(slices.Contains(*body.Include, apiv1.PathQueryIncludeGroups) || slices.Contains(*body.Include, apiv1.PathQueryIncludeSummary)) &&
			(body.GroupFigures == nil || *body.GroupFigures != apiv1.PathQueryGroupFiguresRecord)
	case apiv1.QueryPathsGetRequestObject:
		params := request.Params
		return params.Include != nil &&
			(slices.Contains(*params.Include, string(apiv1.PathQueryIncludeGroups)) || slices.Contains(*params.Include, string(apiv1.PathQueryIncludeSummary))) &&
			(params.GroupFigures == nil || string(*params.GroupFigures) != string(apiv1.PathQueryGroupFiguresRecord))
	}
	return false
}

// readsInventories reports whether request is of an operation that may
// read the inventories in use and takes its turn before its handler runs:
// a usage report and a page of entries (explore.Service: Summarize,
// ListEntries). A query of paths reads the record alone.
func readsInventories(request any) bool {
	switch request.(type) {
	case apiv1.GetUsageRequestObject, apiv1.ListEntriesRequestObject:
		return true
	}
	return false
}

// admitsInventoryReads reports whether request is of an operation that
// takes its turn among the reads of inventories itself, only once it
// reads the listing of one, its key index included: a patterns
// summary (explore.Service.PathPatterns, PatternsRequest.Begin), whose
// stored answer and refusal by the record's own count read none.
func admitsInventoryReads(request any) bool {
	_, ok := request.(apiv1.GetPathPatternsRequestObject)
	return ok
}

// scanGateKey keys, in the context of a request admitsInventoryReads
// reports, the gate of its read-only server.
type scanGateKey struct{}

// inventoryReadAdmission is how the operation of ctx's request takes its
// turn among the reads of inventories of a read-only server, nil on a
// server that bounds none.
func inventoryReadAdmission(ctx context.Context) func(context.Context) (func(), error) {
	if gate := inventoryReadGate(ctx); gate != nil {
		return gate.enter
	}
	return nil
}

// inventoryReadGate is the gate of ctx's request where it takes its own
// turns (scanGateKey), nil otherwise.
func inventoryReadGate(ctx context.Context) *scanGate {
	gate, _ := ctx.Value(scanGateKey{}).(*scanGate)
	return gate
}

// readOnlyBounds refuses a read whose cost has no bound of its own: a
// usage report deeper than readOnlyUsageDepth, or of the largest view,
// which reads every folder under its path at every depth, and a status
// view with more than readOnlyStatusTags tag conditions.
func readOnlyBounds(request any) error {
	switch request := request.(type) {
	case apiv1.GetUsageRequestObject:
		if depth := request.Params.Depth; depth != nil && *depth > readOnlyUsageDepth {
			return invalidParameter("depth", fmt.Sprintf("a read-only server answers a depth of at most %d", readOnlyUsageDepth))
		}
		if view := request.Params.View; view != nil && *view == apiv1.UsageViewLargest {
			return invalidParameter("view", "a read-only server does not answer the largest view, which reads every folder under the path")
		}
	case apiv1.GetRecordRequestObject:
		if tags := request.Params.Tag; tags != nil && len(*tags) > readOnlyStatusTags {
			return invalidParameter("tag", fmt.Sprintf("a read-only server answers at most %d tag conditions", readOnlyStatusTags))
		}
	}

	return nil
}

// readOnlyAnswer is response as a read-only server shows it, the one
// place it differs from any other server's. The record says the server
// is read-only and lists none of the features it lacks, which say what
// it reads: each storage keeps its stored settings, live_listing
// included, but an S3 Bucket shows no AWS profile, a name from its
// machine's configuration. Nothing says where on
// its machine the server keeps its files, the record's home and each
// inventory's location, or what its host is named, the slug the record's
// machine would be given.
func readOnlyAnswer(response any) (any, error) {
	switch answer := response.(type) {
	case apiv1.GetRecord200JSONResponse:
		answer.Server.ReadOnly = true
		answer.Server.Features = readOnlyFeatures(answer.Server.Features)
		answer.HomePath = nil
		answer.DefaultMachineSlug = nil
		return answer, nil
	case apiv1.ListStorage200JSONResponse:
		for i := range answer.Items {
			readOnlyStorage(&answer.Items[i])
		}
		return answer, nil
	case apiv1.GetStorage200JSONResponse:
		readOnlyStorage((*apiv1.Storage)(&answer))
		return answer, nil
	case apiv1.ListInventories200JSONResponse:
		for i := range answer.Items {
			answer.Items[i].Location = nil
		}
		return answer, nil
	case apiv1.GetInventory200JSONResponse:
		answer.Location = nil
		return answer, nil
	}

	return response, nil
}

// readOnlyStorage shows storage as readOnlyAnswer does.
func readOnlyStorage(shown *apiv1.Storage) {
	if shown.InventoryUse != nil {
		shown.InventoryUse.Location = nil
	}
	if shown.Protocol == nil {
		return
	}
	protocol, _ := storage.ProtocolNamed(*shown.Protocol)
	maps.DeleteFunc(shown.Options, func(name string, _ any) bool {
		option, known := protocol.Option(name)
		return !known || option.NamesCredential()
	})
}

// readsLive reports whether request is one of the reads of a storage that
// take a source, asking for the storage itself.
func readsLive(request any) bool {
	var source *apiv1.Source
	switch request := request.(type) {
	case apiv1.ListEntriesRequestObject:
		source = request.Params.Source
	case apiv1.GetUsageRequestObject:
		source = request.Params.Source
	case apiv1.GetPathPatternsRequestObject:
		source = request.Params.Source
	}

	return source != nil && *source == apiv1.SourceLive
}

// readOnlyFeatures is features without what a read-only server does not
// do: a live read, named live.*, and inventory.create.
func readOnlyFeatures(features []string) []string {
	return slices.DeleteFunc(features, func(feature string) bool {
		return strings.HasPrefix(feature, "live.") || feature == "inventory.create"
	})
}

// strictMiddlewares are the strict middlewares of a handler over backend.
func strictMiddlewares(backend Backend) []apiv1.StrictMiddlewareFunc {
	if !backend.ReadOnly {
		return nil
	}

	return []apiv1.StrictMiddlewareFunc{readOnlyMiddleware(newScanGate(readOnlyScans, readOnlyWaiting))}
}
