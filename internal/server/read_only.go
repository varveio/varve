// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// readOnlyAnswers classifies every operation of the contract, by its
// operationId, for a read-only server (Backend.ReadOnly): true for one it
// answers, which reads the record and nothing else, and false for one it
// refuses with READ_ONLY. An operation missing here is refused, and a test
// fails for it, so none ships unclassified.
var readOnlyAnswers = map[string]bool{
	"getRecord":       true,
	"listStorage":     true,
	"getStorage":      true,
	"listPaths":       true,
	"getPath":         true,
	"queryPaths":      true,
	"queryPathsGet":   true,
	"listEntries":     true,
	"getUsage":        true,
	"getFilePatterns": true,
	"listTagKeys":     true,
	"listTagValues":   true,
	"listInventories": true,
	"getInventory":    true,
	"listMachines":    true,
	"getMachine":      true,

	// They read a Bucket the record does not hold.
	"listPublicBucketEntries": false,
	"getPublicBucketUsage":    false,
	"getPublicBucketLayouts":  false,

	// They show the AWS accounts and profiles of the server's machine,
	// and a machine's folders by their absolute paths.
	"listCloudAccounts": false,
	"getCloudAccount":   false,
	"getMachineUsage":   false,

	// They read the server's machine.
	"listMachineMounts":             false,
	"checkMachineFilesystemMarkers": false,

	// They write.
	"updateRecordMachine": false,
	"updateMachine":       false,
	"refreshMachine":      false,
	"addStorage":          false,
	"updateStorage":       false,
	"removeStorage":       false,
	"writeStorageMarker":  false,
	"registerPath":        false,
	"updatePath":          false,
	"unregisterPath":      false,
	"refreshPath":         false,
	"relinkPath":          false,
	"applyPathBatch":      false,
	"addCloudAccount":     false,
	"updateCloudAccount":  false,
	"removeCloudAccount":  false,
	"createInventory":     false,
	"importInventory":     false,
	"deleteInventory":     false,
	"cancelInventory":     false,
	"resumeInventory":     false,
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

// The reasons a read-only server gives in the details of READ_ONLY.
const (
	// readOnlyOperation is the reason for an operation it does not answer.
	readOnlyOperation = "operation"
	// readOnlyLiveRead is the reason for a read that asks for a storage live.
	readOnlyLiveRead = "live_read"
	// ReadOnlyRemoteInventory is the reason for a read of an inventory kept
	// in an object store, given with its storage_id and inventory_id.
	ReadOnlyRemoteInventory = "remote_inventory"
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

var errScansBusy = apierr.New(apierr.CodeUnavailable, "the server is reading inventories for other requests; try again in a moment", nil)

// readOnlyMiddleware is the strict middleware of a read-only server: an
// operation it does not answer, and a read it answers that asks for a
// storage live, are refused with READ_ONLY before the handler runs, and a
// read past the server's bounds (readOnlyBounds) with INVALID_REQUEST. At
// most readOnlyScans requests that read inventories are answered at once
// (scanGate). The answer to a read is shown as readOnlyAnswer shows it. The
// generated layer names an operation by its operationId with the first
// letter in upper case.
func readOnlyMiddleware(scans scanGate) apiv1.StrictMiddlewareFunc {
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
				leave, err := scans.enter(ctx)
				if err != nil {
					return nil, err
				}
				defer leave()
			}
			response, err := next(ctx, w, r, request)
			if err != nil {
				return nil, err
			}
			return readOnlyAnswer(response)
		}
	}
}

// scanGate admits the requests that read inventories: turns holds a token
// for each one being answered, and waiting for each one that waits.
type scanGate struct {
	turns, waiting chan struct{}
}

func newScanGate(turns, waiting int) scanGate {
	return scanGate{turns: make(chan struct{}, turns), waiting: make(chan struct{}, waiting)}
}

// enter takes a turn, and returns what gives it back. Without one free it
// waits at most scanWait, among at most cap(waiting) others; past either
// bound it answers UNAVAILABLE, and a request given up answers CANCELLED.
func (gate scanGate) enter(ctx context.Context) (func(), error) {
	leave := func() { <-gate.turns }
	select {
	case gate.turns <- struct{}{}:
		return leave, nil
	default:
	}

	select {
	case gate.waiting <- struct{}{}:
		defer func() { <-gate.waiting }()
	default:
		return nil, errScansBusy
	}
	wait := time.NewTimer(scanWait)
	defer wait.Stop()
	select {
	case gate.turns <- struct{}{}:
		return leave, nil
	case <-wait.C:
		return nil, errScansBusy
	case <-ctx.Done():
		return nil, domainError(ctx.Err(), "")
	}
}

// readsInventories reports whether request is of an operation that reads
// the inventories in use: a usage report, a file pattern summary, a page of
// entries, and a query of paths, in either form, that asks for groups or a
// summary from figures other than the record's alone, which add up the
// inventories' figures (storage.Service: Summarize,
// PathLayouts, ListEntries, ReadGroupInventories).
func readsInventories(request any) bool {
	switch request := request.(type) {
	case apiv1.GetUsageRequestObject, apiv1.GetFilePatternsRequestObject, apiv1.ListEntriesRequestObject:
		return true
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
			return invalidParameter("view", "a read-only server does not answer the largest view, which reads every folder under the path; ask by depth")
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
			if err := readOnlyStorage(&answer.Items[i]); err != nil {
				return nil, err
			}
		}
		return answer, nil
	case apiv1.GetStorage200JSONResponse:
		if err := readOnlyStorage((*apiv1.Storage)(&answer)); err != nil {
			return nil, err
		}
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
func readOnlyStorage(storage *apiv1.Storage) error {
	if storage.InventoryUse != nil {
		storage.InventoryUse.Location = nil
	}
	if storage.Protocol == nil || *storage.Protocol != apiv1.StorageProtocolS3 {
		return nil
	}

	s3, err := storage.Settings.AsS3Settings()
	if err != nil {
		return err
	}
	s3.Profile = nil
	return storage.Settings.FromS3Settings(s3)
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
	case apiv1.GetFilePatternsRequestObject:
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
