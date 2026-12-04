// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// ListCloudAccounts answers the record's cloud accounts in slug order, read
// in one statement.
func (ops *operations) ListCloudAccounts(ctx context.Context, request apiv1.ListCloudAccountsRequestObject) (apiv1.ListCloudAccountsResponseObject, error) {
	if !ops.servesCloudAccounts() {
		return nil, errNotImplemented
	}
	limit, err := storagePageLimit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	after, err := cloudAccountList(limit).after(request.Params.Cursor)
	if err != nil {
		return nil, err
	}

	records, err := ops.backend.Store.ListCloudAccounts(ctx)
	if err != nil {
		return nil, domainError(err, "")
	}

	return apiv1.ListCloudAccounts200JSONResponse(cloudAccountPage(records, after, limit)), nil
}

// AddCloudAccount adds a cloud account, or answers the one already
// recorded that the request is about. It contacts no provider.
func (ops *operations) AddCloudAccount(ctx context.Context, request apiv1.AddCloudAccountRequestObject) (apiv1.AddCloudAccountResponseObject, error) {
	if !ops.servesCloudAccounts() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a cloud account to add is required", nil)
	}

	record, created, err := ops.backend.Service.AddCloudAccount(ctx, newCloudAccount(*request.Body))
	if err != nil {
		return nil, cloudAccountError(err, "")
	}

	result := apiv1.CreateCloudAccountResult{CloudAccount: cloudAccountWire(record), Created: created}
	if created {
		return apiv1.AddCloudAccount201JSONResponse(result), nil
	}
	return apiv1.AddCloudAccount200JSONResponse(result), nil
}

// GetCloudAccount answers one cloud account by its ID or its slug.
func (ops *operations) GetCloudAccount(ctx context.Context, request apiv1.GetCloudAccountRequestObject) (apiv1.GetCloudAccountResponseObject, error) {
	if !ops.servesCloudAccounts() {
		return nil, errNotImplemented
	}

	record, err := ops.resolveCloudAccount(ctx, request.CloudAccount)
	if err != nil {
		return nil, err
	}

	return apiv1.GetCloudAccount200JSONResponse(cloudAccountWire(record)), nil
}

// UpdateCloudAccount applies a merge patch to a cloud account in one
// transaction.
func (ops *operations) UpdateCloudAccount(ctx context.Context, request apiv1.UpdateCloudAccountRequestObject) (apiv1.UpdateCloudAccountResponseObject, error) {
	if !ops.servesCloudAccounts() {
		return nil, errNotImplemented
	}
	if request.Body == nil {
		return nil, apierr.New(apierr.CodeInvalidRequest, "a patch is required", nil)
	}
	edit, err := cloudAccountEdit(*request.Body)
	if err != nil {
		return nil, err
	}
	ref, err := cloudAccountRef(request.CloudAccount)
	if err != nil {
		return nil, err
	}

	record, err := ops.backend.Service.EditCloudAccount(ctx, ref, edit)
	if err != nil {
		return nil, cloudAccountError(err, request.CloudAccount)
	}

	return apiv1.UpdateCloudAccount200JSONResponse(cloudAccountWire(record)), nil
}

// RemoveCloudAccount removes a cloud account no Bucket belongs to and
// answers it as it was. It removes the record's row alone and touches no
// provider.
func (ops *operations) RemoveCloudAccount(ctx context.Context, request apiv1.RemoveCloudAccountRequestObject) (apiv1.RemoveCloudAccountResponseObject, error) {
	if !ops.servesCloudAccounts() {
		return nil, errNotImplemented
	}
	ref, err := cloudAccountRef(request.CloudAccount)
	if err != nil {
		return nil, err
	}

	record, err := ops.backend.Service.RemoveCloudAccount(ctx, ref)
	if err != nil {
		return nil, cloudAccountError(err, request.CloudAccount)
	}

	return apiv1.RemoveCloudAccount200JSONResponse(cloudAccountWire(record)), nil
}

// servesCloudAccounts reports whether the handler has the domain and record
// the cloud account operations need.
func (ops *operations) servesCloudAccounts() bool {
	return ops.backend.Service != nil && ops.backend.Store != nil
}

// resolveCloudAccount reads the cloud account a route names by its ID or
// its slug.
func (ops *operations) resolveCloudAccount(ctx context.Context, param string) (storage.CloudAccountRecord, error) {
	ref, err := cloudAccountRef(param)
	if err != nil {
		return storage.CloudAccountRecord{}, err
	}

	var record storage.CloudAccountRecord
	if ref.Slug != "" {
		record, err = ops.backend.Store.GetCloudAccountBySlug(ctx, ref.Slug)
	} else {
		record, err = ops.backend.Store.GetCloudAccountByID(ctx, ref.ID)
	}
	if err != nil {
		return storage.CloudAccountRecord{}, cloudAccountError(err, param)
	}

	return record, nil
}

// cloudAccountRef is the cloud account a route names by its ID or its
// slug, for the domain to resolve. A parameter with the shape of another
// resource's ID names no cloud account, since no slug has that shape.
func cloudAccountRef(param string) (storage.CloudAccountRef, error) {
	if id, err := extid.ParseAs(param, extid.CloudAccount); err == nil {
		return storage.CloudAccountRef{ID: id.Payload}, nil
	}
	if extid.HasTypedShape(param) {
		return storage.CloudAccountRef{}, cloudAccountError(storage.ErrCloudAccountNotFound, param)
	}

	return storage.CloudAccountRef{Slug: param}, nil
}

// cloudAccountError is domainError with CLOUD_ACCOUNT_NOT_FOUND for the
// cloud account as the request named it.
func cloudAccountError(err error, param string) error {
	if errors.Is(err, storage.ErrCloudAccountNotFound) {
		return apierr.New(apierr.CodeCloudAccountNotFound, fmt.Sprintf(`no cloud account is called "%s"`, param), map[string]any{"cloud_account": param})
	}

	return domainError(err, "")
}
