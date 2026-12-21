// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// batchStatuses are the domain's outcomes of a batch item by the
// contract's names.
var batchStatuses = map[storage.PathBatchStatus]apiv1.PathBatchItemResultStatus{
	storage.PathBatchCreated:   apiv1.PathBatchItemResultStatusCreated,
	storage.PathBatchUpdated:   apiv1.PathBatchItemResultStatusUpdated,
	storage.PathBatchUnchanged: apiv1.PathBatchItemResultStatusUnchanged,
	storage.PathBatchInvalid:   apiv1.PathBatchItemResultStatusInvalid,
	storage.PathBatchFailed:    apiv1.PathBatchItemResultStatusFailed,
	storage.PathBatchSkipped:   apiv1.PathBatchItemResultStatusSkipped,
}

// batchCommitted, when set, runs once a batch's writes are committed and
// its first observations taken, before its answer is made: a test writes
// or removes a path there, as a concurrent call could.
var batchCommitted func(ctx context.Context)

// ApplyPathBatch registers or edits many paths of one storage, each item
// as one registerPath request. Every item is checked, and a
// path it would register looked at, before anything is written. Once the
// writes are committed, a path the batch registered gets a first
// observation from the inventory in use. An item with explicit refresh
// can also take a live reading and can replace an existing observation.
// A dry run writes nothing and observes nothing.
func (ops *operations) ApplyPathBatch(ctx context.Context, request apiv1.ApplyPathBatchRequestObject) (apiv1.ApplyPathBatchResponseObject, error) {
	if !ops.servesPaths() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a request body is required", nil)
	}
	body := *request.Body

	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	if body.Anonymous != nil && id.Type == extid.Filesystem {
		return nil, invalidParameter("anonymous", "only a Bucket is read with or without credentials")
	}
	batch := storage.PathBatch{
		Items:  make([]storage.PathBatchItem, len(body.Items)),
		Atomic: body.Atomic != nil && *body.Atomic,
		DryRun: body.DryRun != nil && *body.DryRun,
	}
	for index, item := range body.Items {
		batch.Items[index] = storage.PathBatchItem{Path: item.Path, Patch: pathPatch(item.Description, item.Tags, item.Attributes)}
	}
	outcomes, err := ops.backend.Service.ApplyPathBatch(ctx, id, batch)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}

	observed := make([]firstObservation, len(outcomes))
	if !batch.DryRun {
		observed = ops.observeBatch(ctx, request.Storage, id, body.Items, outcomes, body.Anonymous != nil && *body.Anonymous)
		if err := ctx.Err(); err != nil {
			return nil, domainError(err, request.Storage)
		}
		if batchCommitted != nil {
			batchCommitted(ctx)
		}
	}

	result := apiv1.PathBatchResult{
		StorageID: id.String(),
		DryRun:    batch.DryRun,
		Atomic:    batch.Atomic,
		Items:     make([]apiv1.PathBatchItemResult, len(outcomes)),
	}
	for index, outcome := range outcomes {
		item, err := batchItemResult(ctx, request.Storage, id, body.Items[index].Path, outcome, batch.DryRun, observed[index])
		if err != nil {
			return nil, err
		}
		result.Items[index] = item
	}

	return apiv1.ApplyPathBatch200JSONResponse(result), nil
}

// firstObservation is a batch item's published observation or read error.
type firstObservation struct {
	err         error
	observation *apiv1.Observation
}

// observeBatch reads new registrations and repeats with explicit refresh.
// Only items with explicit refresh may read live.
func (ops *operations) observeBatch(ctx context.Context, storageParam string, id extid.StorageID, items []apiv1.PathBatchItem, outcomes []storage.PathBatchOutcome, anonymous bool) []firstObservation {
	observed := make([]firstObservation, len(outcomes))
	for index, outcome := range outcomes {
		live := items[index].Refresh != nil && *items[index].Refresh
		replace := !outcome.Write.Created && live
		if outcome.State.Registration == nil || (!outcome.Write.Created && !replace) {
			continue
		}

		write := outcome.Write
		write.State, write.StateRead = outcome.State, true
		observed[index].observation, observed[index].err = ops.observeRegistration(ctx, storageParam, id, write, true, storage.RegistrationRead{Live: live, Replace: replace, Anonymous: anonymous})
	}

	return observed
}

// registrationGone is PATH_NOT_REGISTERED for a registration a call made
// at path that is no longer registered, naming the nearest registered path
// above it.
func (ops *operations) registrationGone(ctx context.Context, storageParam string, id extid.StorageID, path string) error {
	return ops.pathNotRegistered(ctx, storageParam, id, path, fmt.Sprintf("the registration of %s this call made is no longer registered in %s", path, storageParam), false)
}

// batchItemResult is one item's answer: its status, why it was refused,
// and for an item that was written the state its write left, with what
// its first observation did.
func batchItemResult(ctx context.Context, storageParam string, id extid.StorageID, path string, outcome storage.PathBatchOutcome, dryRun bool, observed firstObservation) (apiv1.PathBatchItemResult, error) {
	item := apiv1.PathBatchItemResult{Path: path, Status: batchStatuses[outcome.Status]}
	if outcome.Err != nil {
		failure := outcome.Err
		if !storagepath.Valid(id, path) {
			failure = invalidPath(path)
		}
		failure = domainErrorWithContext(ctx, failure, storageParam)
		logRecordFailure(ctx, failure)
		body := errorBody(failure)
		item.Error = &body
		return item, nil
	}
	if dryRun || outcome.Status == storage.PathBatchSkipped {
		return item, nil
	}

	if outcome.State.Registration == nil {
		return apiv1.PathBatchItemResult{}, apierr.New(apierr.CodeInternal, "the path is not registered after its registration", nil)
	}
	registered, err := pathFromRecord(*outcome.State.Registration, outcome.State.Tags)
	if err != nil {
		return apiv1.PathBatchItemResult{}, err
	}
	if observed.observation != nil || observed.err != nil {
		registered.Observation = observed.observation
	}
	item.Result = &apiv1.PathWriteResult{
		Registration: &registered,
		Created:      outcome.Write.Created,
		Changed:      outcome.Write.Changed,
		Refresh:      registrationRefresh(ctx, observed.observation, observed.err, storageParam),
	}

	return item, nil
}
