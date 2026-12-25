// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
)

type unsignedInventoryKey struct{}

// UnsignedInventoryRead reports that a registration must read even a remote
// inventory without provider credentials. Local inventory reads are unaffected.
func UnsignedInventoryRead(ctx context.Context) bool {
	return ctx.Value(unsignedInventoryKey{}) == true
}

// RegistrationRead controls source selection and publication for one registration.
type RegistrationRead struct {
	Live, Replace, Anonymous bool
}

// ObserveFirst takes and publishes the first observation of a registration.
func (service *Refresher) ObserveFirst(ctx context.Context, id extid.StorageID, path string, key RegistrationKey, live bool) (*ObservationRecord, error) {
	return service.ObserveRegistration(ctx, id, path, key, RegistrationRead{Live: live})
}

// ObserveRegistration reads one registered path from the inventory in use,
// falling back to a bounded live read when live is allowed. It publishes only
// to one registration at the claimed refresh generation: the one key names
// when it is not zero, else the one its first claim finds. Every later
// claim asks for that registration by its key, so another registration at
// the path, or none, is ErrRegistrationGone. With replace, it can
// overwrite an existing observation. It retries source selection if the
// attached inventory changes, and returns nil if nothing is published.
// When the inventory changes under every attempt, the listings it read
// are passed over and a live read is the next source (passOver), unless
// one of them had something at the path.
// A read from the inventory reads the keys at or under the path, whatever
// their number, for as long as that takes.
func (service *Refresher) ObserveRegistration(ctx context.Context, id extid.StorageID, path string, key RegistrationKey, options RegistrationRead) (*ObservationRecord, error) {
	if err := ValidatePath(id, path); err != nil {
		return nil, err
	}

	reader := firstReader{service: service, id: id, path: path, live: options.Live, anonymous: options.Anonymous}
	replace := options.Replace
	var generation int64
	listed := false
	for attempt := range registrationAttempts {
		claim, err := service.repository.ClaimRegistrationObservation(ctx, id, path, key, replace)
		if errors.Is(err, ErrAlreadyObserved) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		key = claim.RegistrationKey

		// Selecting a new inventory must not let this read supersede a
		// refresh that published after the initial claim.
		if replace && attempt > 0 && claim.Generation != generation {
			return nil, nil
		}
		generation = claim.Generation

		record, found, err := reader.read(ctx, claim, replace)
		if errors.Is(err, ErrInventoryHandleChanged) {
			continue
		}
		if errors.Is(err, ErrAlreadyObserved) {
			return nil, nil
		}
		if err != nil || !found {
			return nil, err
		}

		published, err := service.repository.PublishRegistrationObservation(ctx, id, path, claim, record, replace)
		if errors.Is(err, ErrInventoryHandleChanged) {
			listed = listed || record.Source == ObservationSourceInventory
			continue
		}
		if err != nil || !published {
			return nil, err
		}
		return &record, nil
	}

	// A listing that had something at the path was replaced before its
	// figures were published: no live read is published in its place.
	if listed {
		return nil, nil
	}
	return reader.passOver(ctx, key, generation, replace)
}

// passOver is the first observation once the inventory in use was
// replaced under every attempt, none of the listings read having had
// anything at the path. Each is passed over, as an inventory that does
// not list the path is, and the live read is the next source where one
// is allowed (api/v1/spec/api/schemas/Storage.md, The first observation
// of a path being registered); where none is, nothing is read. The read
// keeps the reader's live deadline. It is published to the registration
// key names at the generation of the last attempt's claim, in one
// transaction and whatever inventory is attached then
// (PublishPassedOverObservation), so that a further replacement does not
// leave the path unobserved.
func (reader *firstReader) passOver(ctx context.Context, key RegistrationKey, generation int64, replace bool) (*ObservationRecord, error) {
	record, found, err := reader.fromLiveWhereAllowed(ctx)
	if err != nil || !found {
		return nil, err
	}

	claim := FirstObservationClaim{RegistrationKey: key, Generation: generation}
	published, err := reader.service.repository.PublishPassedOverObservation(ctx, reader.id, reader.path, claim, record, replace)
	if err != nil || !published {
		return nil, err
	}
	return &record, nil
}

// firstReader reads one path's first observation, choosing its source
// against each claim. Its live deadline is set by its first live read and
// kept by every later one, so that choosing the source again does not
// extend it.
type firstReader struct {
	service   *Refresher
	id        extid.StorageID
	path      string
	live      bool
	anonymous bool
	deadline  time.Time
}

// read is the path's first observation from the inventory in use, else,
// with live, from a live read where the storage allows one. After an
// inventory that gave nothing, and before a live read or no observation,
// the claim is taken again: ErrInventoryHandleChanged reports that the
// inventory attached is no longer the one claim found.
func (reader *firstReader) read(ctx context.Context, claim FirstObservationClaim, replace bool) (ObservationRecord, bool, error) {
	record, found, err := reader.fromInventory(ctx, claim)
	if err != nil || found {
		return record, found, err
	}
	if err := reader.recheck(ctx, claim, replace); err != nil {
		return ObservationRecord{}, false, err
	}
	return reader.fromLiveWhereAllowed(ctx)
}

// fromLiveWhereAllowed is fromLive where the reader may read live and the
// storage allows it, being read from here with live listing on, and
// nothing elsewhere.
func (reader *firstReader) fromLiveWhereAllowed(ctx context.Context) (ObservationRecord, bool, error) {
	if !reader.live {
		return ObservationRecord{}, false, nil
	}

	target, err := reader.service.pathStorage(ctx, reader.id)
	if err != nil {
		return ObservationRecord{}, false, err
	}
	if !target.readableHere || !target.liveListing {
		return ObservationRecord{}, false, nil
	}
	if target.id.Type == extid.Bucket && reader.service.paths.Placement().OnlyClientsRead(target.bucket) {
		// The client that registered the path measures it itself.
		return ObservationRecord{}, false, nil
	}
	return reader.fromLive(ctx, target)
}

// recheck claims the path again and reports ErrInventoryHandleChanged when
// the inventory attached is no longer the one claim found, or still none.
func (reader *firstReader) recheck(ctx context.Context, claim FirstObservationClaim, replace bool) error {
	current, err := reader.service.repository.ClaimRegistrationObservation(ctx, reader.id, reader.path, claim.RegistrationKey, replace)
	if err != nil {
		return err
	}
	if current.Attached != claim.Attached || claim.Attached && !sameHandle(current.Handle, claim.Handle) {
		return ErrInventoryHandleChanged
	}
	return nil
}

// fromInventory reads the path alone from the inventory in use, which must
// be the one claim found attached. An inventory whose listing cannot be
// opened, or that has nothing at the path, gives nothing; so does a
// listing attached with no inventory in use, since an observation from an
// inventory always names it.
func (reader *firstReader) fromInventory(ctx context.Context, claim FirstObservationClaim) (ObservationRecord, bool, error) {
	if !claim.Attached {
		return ObservationRecord{}, false, nil
	}
	inUse, ok, err := reader.service.repository.InventoryInUse(ctx, reader.id)
	if err != nil || !ok || inUse.Handle == nil {
		return ObservationRecord{}, false, err
	}
	if reader.anonymous {
		ctx = context.WithValue(ctx, unsignedInventoryKey{}, true)
	}
	if !sameHandle(*inUse.Handle, claim.Handle) {
		return ObservationRecord{}, false, ErrInventoryHandleChanged
	}

	if err := CheckInventoryScope(reader.id, *inUse.Handle, reader.path); err != nil {
		return ObservationRecord{}, false, nil
	}
	read, err := reader.service.readInventory(ctx, reader.id, reader.path, inUse, *inUse.Handle, readAlone)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ObservationRecord{}, false, ctxErr
	}
	if err != nil {
		return ObservationRecord{}, false, nil
	}

	record, found := read.Found[reader.path]
	if !found {
		return ObservationRecord{}, false, nil
	}
	return read.stamped(record), true, nil
}

// sameHandle reports whether two handles name one listing of one
// inventory.
func sameHandle(a, b InventoryHandleRecord) bool {
	sameID := a.InventoryID == nil && b.InventoryID == nil ||
		a.InventoryID != nil && b.InventoryID != nil && *a.InventoryID == *b.InventoryID
	return sameID && a.Location == b.Location && a.ManifestSHA256 == b.ManifestSHA256
}

// fromLive is refreshPath's live read of the path alone, within the
// reader's deadline: what the read found there, or absent when it found
// nothing and left nothing out. A read that kept the path as not_reached
// is INCOMPLETE_COVERAGE.
func (reader *firstReader) fromLive(ctx context.Context, target pathStorage) (ObservationRecord, bool, error) {
	service := reader.service
	reachable, err := service.paths.CheckReachable(ctx, target.id)
	if err != nil {
		return ObservationRecord{}, false, err
	}
	binding, err := service.repository.InventoryListingBinding(ctx, target.id)
	if err != nil {
		return ObservationRecord{}, false, err
	}
	if reader.anonymous {
		binding = binding.Anonymously()
	}
	observer, err := service.resolver.Resolve(ctx, target.id, binding)
	if err != nil {
		return ObservationRecord{}, false, BucketUnreachable(target.id, err)
	}
	defer closeObserver(observer)

	if reader.deadline.IsZero() {
		reader.deadline = service.now().Add(registrationLiveBudget)
	}
	read, err := service.readLive(ctx, target, reader.path, PathRefreshRequest{}, observer, reader.deadline, readAlone)
	if err != nil {
		return ObservationRecord{}, false, err
	}
	if err := service.paths.RecheckReachable(ctx, reachable); err != nil {
		return ObservationRecord{}, false, err
	}

	if record, found := read.Found[reader.path]; found {
		return read.stamped(record), true, nil
	}
	if read.LeftOut {
		return ObservationRecord{}, false, firstNotReached(target.id, reader.path)
	}
	return read.stamped(ObservationRecord{Kind: observation.KindAbsent, Coverage: observation.CoverageFull}), true, nil
}

// firstNotReached is INCOMPLETE_COVERAGE for a first observation whose
// live read kept its path as not_reached, as refreshPath with
// require_full refuses such a path
// (api/v1/spec/api/refreshPath-publication.md#what-a-read-publishes).
func firstNotReached(id extid.StorageID, path string) error {
	return apierr.New(codeIncompleteCoverage, "the live read found nothing at the path before it stopped", map[string]any{
		"storage_id":        id.String(),
		"path":              path,
		"truncated_count":   int64(0),
		"not_reached_count": int64(1),
		"reason":            "not_reached",
	})
}
