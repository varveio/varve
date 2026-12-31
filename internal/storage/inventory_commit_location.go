// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// commitInPlace is Commit of a listing that stays at request.Location. It is
// recorded as an external inventory, with the versions of the objects read.
// Before the answer it reads the manifest alone, for its digest: the same place
// with the same manifest answers the inventory recorded for it, unchanged, even
// while as many commits run as may.
func (receiver *InventoryReceiver) commitInPlace(ctx context.Context, drops DropOffs, id extid.StorageID, binding RefreshBinding, request InventoryCommitRequest) (Received, error) {
	location, err := receiver.namedLocation(ctx, request.Location)
	if err != nil {
		return Received{}, err
	}
	if err := receiver.takes(ctx, id, binding, OriginImported); err != nil {
		return Received{}, err
	}
	found, err := receiver.importer.manifestAt(ctx, location, binding)
	if err != nil {
		return Received{}, importedListing(id, location).unread(err)
	}
	// The listing committed is the one the answer is about.
	row := PendingCommit{StorageID: id, Origin: OriginImported, Location: location, ManifestSHA256: cmp.Or(request.ManifestSHA256, found)}

	begun, err := receiver.beginning.take(ctx, id)
	if err != nil {
		return Received{}, err
	}
	defer begun()
	if found != "" && row.ManifestSHA256 == found {
		recorded, known, err := receiver.store.FindExternalInventory(ctx, id, location, found)
		if err != nil || known {
			return Received{Inventory: recorded}, err
		}
	}
	active, running, err := receiver.lister.activeInventory(ctx, id)
	if err != nil {
		return Received{}, err
	}
	if running {
		return joinCommit(row, active)
	}
	giveBack, err := drops.CommitTurn(ctx)
	if err != nil {
		return Received{}, err
	}
	return receiver.start(ctx, row, request.Use, &commitAtLocation{receiver: receiver, storage: id, at: location, binding: binding, expected: row.ManifestSHA256, giveBack: giveBack})
}

// manifestAt is the hex SHA-256 of the manifest at location, and "" when no
// listing can be read there, which the commit's own read then tells.
func (importer *InventoryImporter) manifestAt(ctx context.Context, location string, binding RefreshBinding) (string, error) {
	var digest string
	_, err := importer.listings.ReadListing(ctx, location, binding, func(manifest ImportedListing) error {
		digest = manifest.ManifestSHA256
		return errManifestPasses
	})
	var refusal *ListingRefusal
	if errors.Is(err, errManifestPasses) || errors.As(err, &refusal) || errors.Is(err, ErrNotAListing) || errors.Is(err, ErrIndexLimit) {
		if !ValidSHA256(digest) {
			return "", nil
		}
		return digest, nil
	}
	if err == nil {
		err = errors.New("the manifest of a listing was not judged")
	}
	return "", err
}

// commitAtLocation is the source of a commit that leaves the listing where it is.
type commitAtLocation struct {
	receiver *InventoryReceiver
	storage  extid.StorageID
	at       string
	binding  RefreshBinding
	expected string
	giveBack func()
}

func (source *commitAtLocation) read(ctx context.Context) (ImportedListing, error) {
	return source.receiver.importer.checkListing(ctx, source.storage, source.at, source.binding, source.expected)
}

func (source *commitAtLocation) keep(context.Context, extid.Payload) error { return nil }

func (source *commitAtLocation) location(extid.Payload) string { return source.at }

func (source *commitAtLocation) recorded(context.Context) error { return nil }

func (source *commitAtLocation) abandon(context.Context, extid.Payload) error { return nil }

func (source *commitAtLocation) close() error {
	source.giveBack()
	return nil
}

// namedLocation is the one form of location, a listing's address as a client
// gave it, once the client may name it and the server may read there.
func (receiver *InventoryReceiver) namedLocation(ctx context.Context, location string) (string, error) {
	location, err := ListingLocation(location)
	if err != nil {
		return "", err
	}
	err = receiver.importer.checkNamedLocation(ctx, location)
	if inside, ok := errors.AsType[*ClientBucketError](err); ok {
		return "", apierr.New(apierr.CodeInvalidRequest, `"location" is in a Bucket that only the client reads (reader client)`, map[string]any{
			"field":      "location",
			"reason":     ReasonClientReader,
			"storage_id": inside.bucketID(),
		})
	}
	return location, err
}
