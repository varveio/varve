// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// domainError is the one mapping of a failure of the domain or the record to
// the contract's errors. storageParam is the storage as the request named
// it, which STORAGE_NOT_FOUND reports. Codes the present domain still uses
// under older names are renamed here; a code the contract does not have
// becomes INTERNAL, keeping the domain's message, so no code outside the
// contract reaches a client.
func domainError(err error, storageParam string) error {
	return domainErrorWithContext(context.Background(), err, storageParam)
}

// domainErrorWithContext gives the caller's cancellation precedence over
// the cause of a classified provider refusal. Without it, a storage that is
// not there is STORAGE_NOT_FOUND even when a context error is joined to
// that refusal. A context error that nothing classified is the request's
// cancellation, as the record's own store returns one. A classified error,
// such as a store's own timeout that it found to be a failure of the
// record, keeps its code.
func domainErrorWithContext(ctx context.Context, err error, storageParam string) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return canceled(ctx.Err())
	}

	if isStorageNotFound(err) {
		return storageNotFound(storageParam)
	}

	var failure *apierr.Error
	classified := errors.As(err, &failure)
	if !classified && isContextError(err) {
		return canceled(err)
	}
	if !classified {
		return apierr.Wrap(apierr.CodeInternal, "internal error", nil, err)
	}
	switch failure.Code() {
	case apierr.CodeFilesystemNotFound, apierr.CodeBucketNotFound:
		return storageNotFound(storageParam)
	case apierr.CodeFilesystemOnOtherMachine:
		return apierr.Wrap(apierr.CodeOnOtherMachine, failure.Message(), failure.Details(), err)
	case apierr.CodeFilesystemNotReachable:
		return storageUnreachable(failure, err)
	}
	if !apiv1.ErrorCode(failure.Code()).Valid() {
		return apierr.Wrap(apierr.CodeInternal, fmt.Sprintf("%s (%s)", failure.Message(), failure.Code()), nil, err)
	}

	return failure
}

// detachedFailure marks an error from work that outlives its request context
// (context.WithoutCancel), or whose context error came from a store/host
// rather than the caller, so operationError preserves it instead of rewriting
// it to CANCELED.
type detachedFailure struct {
	err error
}

func (failure detachedFailure) Error() string { return failure.err.Error() }

func (failure detachedFailure) Unwrap() error { return failure.err }

// detachedError maps err for work that the end of its request no longer stops
// (context.WithoutCancel), or whose request has not ended. A context error
// that nothing classified, or that was classified CANCELED, becomes INTERNAL;
// any other classified error keeps its code, HTTP status, details, and cause.
// The returned error is wrapped in detachedFailure so operationError does not
// convert it to CANCELED.
func detachedError(err error, storageParam string) error {
	if err == nil {
		return nil
	}
	var already detachedFailure
	if errors.As(err, &already) {
		return err
	}
	if !isContextError(err) || isStorageNotFound(err) {
		return detachedFailure{err: domainError(err, storageParam)}
	}
	var classified *apierr.Error
	if errors.As(err, &classified) && classified.Code() != apierr.CodeCanceled {
		return detachedFailure{err: domainError(err, storageParam)}
	}

	cause := err
	if classified != nil && classified.Unwrap() != nil {
		cause = classified.Unwrap()
	}
	if apierr.IsRecordFailure(err) {
		cause = apierr.RecordFailure(cause)
	}
	return detachedFailure{err: apierr.Wrap(apierr.CodeInternal, "internal error", nil, cause)}
}

func canceled(err error) error {
	return apierr.Wrap(apierr.CodeCanceled, "the request was canceled", nil, err)
}

func isStorageNotFound(err error) bool {
	return errors.Is(err, storage.ErrStorageNotFound) || errors.Is(err, storage.ErrFilesystemNotFound) || errors.Is(err, storage.ErrBucketNotFound)
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// unreachableReasons are the domain's reasons a Filesystem is not reachable
// by the contract's names. A reason the contract has no name for becomes
// INTERNAL, as a code it does not have does.
var unreachableReasons = map[storage.UnreachableFilesystemReason]apiv1.UnreachableReason{
	storage.UnreachableNotAMount:        apiv1.UnreachableReasonNotAMount,
	storage.UnreachableMarkerMissing:    apiv1.UnreachableReasonMarkerMissing,
	storage.UnreachableMarkerOther:      apiv1.UnreachableReasonMarkerMismatch,
	storage.UnreachableMarkerUnreadable: apiv1.UnreachableReasonMarkerUnreadable,
}

// storageUnreachable is STORAGE_UNREACHABLE for the domain's
// FILESYSTEM_NOT_REACHABLE, with the details the contract names and no
// other.
func storageUnreachable(failure *apierr.Error, err error) error {
	details := failure.Details()
	domainReason, _ := details["reason"].(string)
	reason, known := unreachableReasons[storage.UnreachableFilesystemReason(domainReason)]
	if !known {
		return apierr.Wrap(apierr.CodeInternal, fmt.Sprintf("%s (%s)", failure.Message(), domainReason), nil, err)
	}

	return apierr.Wrap(apierr.CodeStorageUnreachable, failure.Message(), map[string]any{
		"storage_id": details["storage_id"],
		"reason":     string(reason),
	}, err)
}

// storageNotFound is STORAGE_NOT_FOUND for the storage a request named. An address
// given in place of a name prints without its credential.
func storageNotFound(storageParam string) error {
	storageParam, _ = storage.RedactAddress(storageParam)
	return apierr.New(apierr.CodeStorageNotFound, fmt.Sprintf(`no Filesystem or Bucket is called "%s"`, storageParam), map[string]any{"storage": storageParam})
}

func invalidPath(path string) error {
	return apierr.New(apierr.CodeInvalidPath, fmt.Sprintf(`"%s" is not a valid path for this storage`, path), map[string]any{"path": path})
}

// invalidMember is INVALID_REQUEST for the one request member or parameter
// at fault, named in details.field.
func invalidMember(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" %s`, field, problem), map[string]any{"field": field})
}

// errorBody is a failure as it is reported inside a successful response.
func errorBody(err error) apiv1.ErrorBody {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		failure = apierr.New(apierr.CodeInternal, "internal error", nil)
	}

	return apiv1.ErrorBodyOf(failure)
}
