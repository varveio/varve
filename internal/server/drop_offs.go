// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// maxHandleLength is the longest handle the contract's schema takes.
const maxHandleLength = 512

func checkHandle(handle string) error {
	if handle == "" || len(handle) > maxHandleLength {
		return invalidMember("handle", fmt.Sprintf("is not 1 to %d characters long", maxHandleLength))
	}
	return nil
}

// dropOffOffers are the kinds of drop-off getRecord lists.
func (ops *operations) dropOffOffers() []apiv1.DropOffOffer {
	offers := []apiv1.DropOffOffer{}
	if ops.backend.DropOffs == nil {
		return offers
	}
	for _, offer := range ops.backend.DropOffs.Offers() {
		offers = append(offers, apiv1.DropOffOffer{Kind: apiv1.DropOffKind(offer.Kind), MaxBytes: offer.MaxBytes})
	}
	return offers
}

// ReserveDropOff makes a drop-off for a listing (with origin) or a refresh
// patch (with plan_token) of the storage. The handle is not logged.
func (ops *operations) ReserveDropOff(ctx context.Context, request apiv1.ReserveDropOffRequestObject) (apiv1.ReserveDropOffResponseObject, error) {
	if !ops.servesStorage() || ops.backend.DropOffs == nil {
		return nil, errNotImplemented
	}
	body := request.Body
	kind := body.Kind
	if !kind.Valid() {
		return nil, invalidMember("kind", "is not a kind of drop-off")
	}
	if (body.Origin == nil) == (body.PlanToken == nil) {
		return nil, invalidMember("plan_token", `and "origin" are both given, or neither is`)
	}
	if body.Origin != nil {
		return ops.reserveListingDropOff(ctx, request.Storage, kind, *body.Origin)
	}
	return ops.reservePatchDropOff(ctx, request.Storage, kind, *body.PlanToken)
}

func (ops *operations) reserveListingDropOff(ctx context.Context, storageParam string, kind apiv1.DropOffKind, origin apiv1.DropOffOrigin) (apiv1.ReserveDropOffResponseObject, error) {
	if !origin.Valid() {
		return nil, invalidMember("origin", "is not client or imported")
	}
	id, err := ops.resolveStorage(ctx, storageParam)
	if err != nil {
		return nil, err
	}

	reserved, err := ops.backend.DropOffs.Reserve(ctx, dropoff.Reservation{
		Storage: id,
		Kind:    dropoff.Kind(kind),
		Origin:  string(origin),
		Check: func(ctx context.Context) error {
			return ops.takesListing(ctx, storageParam, id, storage.InventoryOrigin(origin))
		},
	})
	if err != nil {
		return nil, domainError(err, storageParam)
	}
	requestLogger(ctx).InfoContext(ctx, "drop-off reserved", "storage_id", id.String(), "kind", string(kind), "origin", string(origin), "expires_at", reserved.ExpiresAt)

	answer := apiv1.ReserveDropOff201JSONResponse{
		Handle:    reserved.Handle,
		StorageID: id.String(),
		Origin:    &origin,
		Kind:      kind,
		MaxBytes:  reserved.MaxBytes,
		ExpiresAt: apiv1.Timestamp{Time: reserved.ExpiresAt},
	}
	if reserved.PutAt != "" {
		answer.PutAt = &reserved.PutAt
	}
	return answer, nil
}

// reservePatchDropOff checks R2 to R5 in contract order and reserves an upload
// drop-off bound to planToken and its expiry.
func (ops *operations) reservePatchDropOff(ctx context.Context, storageParam string, kind apiv1.DropOffKind, planToken string) (apiv1.ReserveDropOffResponseObject, error) {
	if !ops.servesPaths() || ops.backend.Refresher == nil {
		return nil, errNotImplemented
	}
	// R2: storage lookup, then plan_token form, signature, and storage match.
	id, err := ops.resolveStorage(ctx, storageParam)
	if err != nil {
		return nil, err
	}
	if err := ops.storageExists(ctx, storageParam, id); err != nil {
		return nil, err
	}
	claim, mac, err := ops.plans.open(planToken)
	if errors.Is(err, errPlanUnknown) {
		return nil, storage.PathRefreshConflictAtStorage(id, nil, storage.ReasonPlanUnknown,
			"this server does not know that refresh plan; refresh the path again")
	}
	if err != nil {
		return nil, err
	}
	if claim.StorageID != id.String() {
		return nil, invalidMember("plan_token", "was made for another storage")
	}

	checkPlanAndStorage := func(checkCtx context.Context) error {
		// R3: plan expiry, early retirement, or held/used state.
		if !ops.backend.Refresher.Now().Before(claim.ExpiresAt) {
			return storage.PathRefreshConflictAtStorage(id, &claim.Path, storage.ReasonPlanExpired,
				"the refresh plan expired; refresh the path again")
		}
		err := ops.planUses.Check(checkCtx, PlanUse{ID: mac, ExpiresAt: claim.ExpiresAt})
		switch {
		case errors.Is(err, ErrPlanUsed):
			return storage.PathRefreshConflictAtStorage(id, &claim.Path, storage.ReasonPlanUsed,
				"a completion used the refresh plan already; refresh the path again")
		case errors.Is(err, ErrPlanEnded):
			return storage.PathRefreshConflictAtStorage(id, &claim.Path, storage.ReasonPlanExpired,
				"the server ended the refresh plan before its expires_at, as it holds as many used plans as it keeps; refresh the path again")
		case err != nil && checkCtx.Err() == nil:
			return detachedError(err, storageParam)
		case err != nil:
			return canceled(checkCtx.Err())
		}
		// R4: plan offered an inventory base, and storage is client-read & live.
		if claim.InventoryBase == nil {
			return apierr.New(apierr.CodeInvalidRequest, "the refresh plan gave no inventory base", map[string]any{
				"field":  "plan_token",
				"reason": storage.PatchReasonNoInventoryBase,
			})
		}
		return domainErrorWithContext(checkCtx, ops.backend.Refresher.CheckClientRefresh(checkCtx, id, claim.Path), storageParam)
	}

	// R5: kind (upload only) and open drop-offs limit.
	reserved, err := ops.backend.DropOffs.Reserve(ctx, dropoff.Reservation{
		Storage:         id,
		Kind:            dropoff.Kind(kind),
		PlanTokenDigest: planTokenDigest(mac),
		ExpiresAt:       claim.ExpiresAt,
		Check:           checkPlanAndStorage,
	})
	if err != nil {
		return nil, domainError(err, storageParam)
	}
	requestLogger(ctx).InfoContext(ctx, "drop-off reserved", "storage_id", id.String(), "kind", string(kind), "for", "refresh_patch", "expires_at", reserved.ExpiresAt)

	return apiv1.ReserveDropOff201JSONResponse{
		Handle:    reserved.Handle,
		StorageID: id.String(),
		Origin:    nil,
		Kind:      kind,
		MaxBytes:  reserved.MaxBytes,
		ExpiresAt: apiv1.Timestamp{Time: reserved.ExpiresAt},
	}, nil
}

// takesListing refuses the storage id when it is not there, or takes no
// listing of origin from a client (storage.CheckListingOrigin).
func (ops *operations) takesListing(ctx context.Context, storageParam string, id extid.StorageID, origin storage.InventoryOrigin) error {
	var filesystem storage.FilesystemRecord
	var bucket storage.BucketRecord
	var err error
	if id.Type == extid.Filesystem {
		filesystem, err = ops.backend.Store.GetFilesystemByID(ctx, id.Payload)
	} else {
		bucket, err = ops.backend.Store.GetBucketByID(ctx, id.Payload)
	}
	if err == nil {
		err = storage.CheckListingOrigin(id, origin, filesystem, bucket)
	}
	return domainError(err, storageParam)
}

// UploadDropOffFile keeps the body as one file of a drop-off. Each upload
// to a storage found is one line of the log at Info, with the bytes read
// and the code of a refusal. Neither the handle nor the name is logged.
func (ops *operations) UploadDropOffFile(ctx context.Context, request apiv1.UploadDropOffFileRequestObject) (apiv1.UploadDropOffFileResponseObject, error) {
	if !ops.servesStorage() || ops.backend.DropOffs == nil {
		return nil, errNotImplemented
	}
	handle, name := request.Params.Handle, request.Params.Name
	if err := checkHandle(handle); err != nil {
		return nil, err
	}
	if err := dropoff.CheckName(name); err != nil {
		return nil, err
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	body := &countedReader{reader: request.Body}
	stored, err := ops.backend.DropOffs.Put(ctx, dropoff.File{
		Storage: id,
		Handle:  handle,
		Name:    name,
		Body:    body,
		Check: func(ctx context.Context) error {
			return ops.storageExists(ctx, request.Storage, id)
		},
	})
	logger := requestLogger(ctx)
	if err != nil {
		err = ops.uploads.fileRefusal(ctx, err, request.Storage)
		logger.InfoContext(ctx, "drop-off file refused", "storage_id", id.String(), "bytes_received", body.read, "code", string(errorCode(err)))
		return nil, err
	}
	logger.InfoContext(ctx, "drop-off file received", "storage_id", id.String(), "bytes_received", body.read)
	return apiv1.UploadDropOffFile200JSONResponse{Name: name, SizeBytes: stored.SizeBytes, Sha256: stored.SHA256}, nil
}

// maxImportedFromLength is the longest imported_from the contract's schema
// takes, in characters.
const maxImportedFromLength = 4096

// commitRequest is the listing that body names by its handle or its location,
// with the checks of the body's form in the contract's order.
func commitRequest(body *apiv1.CommitInventoryRequest) (storage.InventoryCommitRequest, error) {
	var request storage.InventoryCommitRequest
	if body == nil {
		return request, invalidMember("location", "or \"handle\" is required")
	}
	if body.Handle != nil {
		if err := checkHandle(*body.Handle); err != nil {
			return request, err
		}
	}
	if body.Location != nil && *body.Location == "" {
		return request, invalidMember("location", "is empty")
	}
	if body.ManifestDigest != nil {
		var valid bool
		if request.ManifestSHA256, valid = storage.ManifestSHA256(*body.ManifestDigest); !valid {
			return request, invalidMember("manifest_digest", "is not sha256: and 64 lowercase hexadecimal digits")
		}
	}
	if from := body.ImportedFrom; from != nil {
		if *from == "" || utf8.RuneCountInString(*from) > maxImportedFromLength {
			return request, invalidMember("imported_from", fmt.Sprintf("is not 1 to %d characters long", maxImportedFromLength))
		}
		if strings.ContainsRune(*from, '\x00') {
			return request, invalidMember("imported_from", "holds U+0000")
		}
	}
	switch {
	case (body.Handle == nil) == (body.Location == nil):
		return request, invalidMember("location", "and \"handle\" are both given, or neither is")
	case body.Handle != nil && body.ManifestDigest == nil:
		return request, invalidMember("manifest_digest", "is required with \"handle\"")
	case body.Location != nil && body.ImportedFrom != nil:
		return request, invalidMember("imported_from", "does not go with \"location\"")
	}
	if body.Location != nil {
		request.Location = *body.Location
	} else {
		request.Handle = *body.Handle
	}
	if body.ImportedFrom != nil {
		request.ImportedFrom = *body.ImportedFrom
	}
	request.Use = body.Use == nil || *body.Use
	return request, nil
}

// CommitInventory records the listing at a drop-off, or at an address in an
// object store, as an inventory of the storage
// (storage.InventoryReceiver.Commit). Each commit to a storage found is one
// line of the log at Info: the inventory, or the code of the refusal.
// Neither the handle, the address nor a name the listing holds is logged.
func (ops *operations) CommitInventory(ctx context.Context, request apiv1.CommitInventoryRequestObject) (apiv1.CommitInventoryResponseObject, error) {
	if !ops.servesInventories() || ops.backend.Receiver == nil || ops.backend.DropOffs == nil {
		return nil, errNotImplemented
	}
	committing, err := commitRequest(request.Body)
	if err != nil {
		return nil, err
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	committed, err := ops.backend.Receiver.Commit(ctx, ops.backend.DropOffs, id, committing)
	logger := requestLogger(ctx)
	if committed.Cleanup != nil {
		logger.ErrorContext(ctx, "files not all removed after a commit", "request_id", newRequestID(), "storage_id", id.String(), "error", committed.Cleanup.Error())
	}
	if err != nil {
		if committed.Checked {
			// The end of the request no longer stopped it.
			err = detachedError(err, request.Storage)
		} else {
			err = domainError(err, request.Storage)
		}
		logger.InfoContext(ctx, "commit refused", "storage_id", id.String(), "use", committing.Use, "code", string(errorCode(err)))
		return nil, err
	}
	recorded := committed.Inventory
	inventoryID := extid.NewInventoryID(recorded.ID).String()
	if committed.NotUsed != nil {
		logger.WarnContext(ctx, "a committed inventory was not put in use", "storage_id", id.String(), "inventory_id", inventoryID, "error", committed.NotUsed.Error())
	}
	logger.InfoContext(ctx, "inventory committed", "storage_id", id.String(), "inventory_id", inventoryID, "origin", string(recorded.Origin),
		"created", committed.Created, "use", committing.Use, "in_use", recorded.InUse, "manifest_sha256", recorded.CommittedManifestSHA256)

	// The listing is recorded whatever comes of the request.
	inventory, err := ops.backend.showInventory(ops.withInventoryDetails(context.WithoutCancel(ctx), recorded))
	if err != nil {
		return nil, err
	}
	result := apiv1.CreateInventoryResult{Inventory: inventory, Created: committed.Created}
	if committed.Created {
		return apiv1.CommitInventory201JSONResponse(result), nil
	}
	return apiv1.CommitInventory200JSONResponse(result), nil
}

func errorCode(err error) apierr.Code {
	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		return refusal.Code()
	}
	return apierr.CodeInternal
}

// countedReader is a reader that counts the bytes read through it, for the
// log of an upload. They are not all of the body when it is refused before
// its end.
type countedReader struct {
	reader io.Reader
	read   int64
}

func (counted *countedReader) Read(p []byte) (int, error) {
	n, err := counted.reader.Read(p)
	counted.read += int64(n)
	return n, err
}
