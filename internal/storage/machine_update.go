// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/extid"
)

// MachineUpdate is one patch of a machine, applied whole or not at all. A
// nil Slug keeps the slug. Description is written only when
// SetDescription is true, and nil removes it. ClearTags removes every tag;
// otherwise each key of Tags sets that tag, or removes it when its value
// is nil.
type MachineUpdate struct {
	Slug           *string
	SetDescription bool
	Description    *string
	ClearTags      bool
	Tags           map[string]*string
}

// UpdateMachine applies update to the machine id in one transaction. A new
// slug rewrites the varve.machine_slug tag of Varve's own folders in the
// same transaction. A machine the record does not hold is
// ErrMachineNotFound; a slug another machine, Filesystem or Bucket holds
// is *SlugConflictError.
func (s *Service) UpdateMachine(ctx context.Context, id extid.Payload, update MachineUpdate) (MachineRecord, error) {
	update, err := checkMachineUpdate(update)
	if err != nil {
		return MachineRecord{}, err
	}

	return s.repository.UpdateMachine(ctx, id, update, Instant(s.now()))
}

// UpdateRecordMachine applies update to the record's own machine,
// creating it first when the record has none: with update's slug or,
// without one, the slug the host name gives (DefaultMachineSlug). When
// the host name gives none it is SLUG_REQUIRED, and a refused update
// creates nothing.
func (s *Service) UpdateRecordMachine(ctx context.Context, update MachineUpdate) (MachineRecord, error) {
	update, err := checkMachineUpdate(update)
	if err != nil {
		return MachineRecord{}, err
	}

	now := Instant(s.now())
	value, err := extid.NewPayload(now, s.random)
	if err != nil {
		return MachineRecord{}, fmt.Errorf("generate machine ID: %w", err)
	}
	own := OwnMachine{ID: value}
	if update.Slug != nil {
		own.Name = *update.Slug
	} else {
		candidate, reason, err := s.recordMachineSlug(ctx)
		if err != nil {
			return MachineRecord{}, err
		}
		if reason != "" {
			return MachineRecord{}, SlugRequired("machine", candidate, reason)
		}
		own.Name = candidate
	}

	record, err := s.repository.UpdateRecordMachine(ctx, own, update, now)
	var conflict *SlugConflictError
	if update.Slug == nil && errors.As(err, &conflict) {
		return MachineRecord{}, SlugRequired("machine", own.Name, slugInUse)
	}

	return record, err
}

// DefaultMachineSlug is the slug the record's own machine would be given
// now, while the record has none: nil once it has one, and nil when the
// host name gives no valid, unreserved, free slug.
func (s *Service) DefaultMachineSlug(ctx context.Context) (*string, error) {
	candidate, reason, err := s.recordMachineSlug(ctx)
	if err != nil || reason != "" || candidate == "" {
		return nil, err
	}

	return &candidate, nil
}

// recordMachineSlug is the slug the host name gives the record's own
// machine and, when it cannot take it, why. With a machine already
// recorded both are "": the update creates nothing.
func (s *Service) recordMachineSlug(ctx context.Context) (candidate, reason string, err error) {
	machine, err := s.repository.GetRecordMachine(ctx)
	if err != nil || machine != nil {
		return "", "", err
	}

	candidate = s.hostSlugCandidate()
	if reason = slugRefusal(candidate); reason != "" {
		return candidate, reason, nil
	}

	free, err := s.slugFree(ctx, candidate)
	if err != nil {
		return "", "", err
	}
	if !free {
		return candidate, slugInUse, nil
	}

	return candidate, "", nil
}

func (s *Service) hostSlugCandidate() string {
	host, err := s.hostname()
	if err != nil {
		return ""
	}
	return strings.Trim(nonName.ReplaceAllString(strings.ToLower(host), "-"), "._-")
}

// checkMachineUpdate refuses an update outside the contract's rules and
// returns it with its description and tag values as they are stored.
func checkMachineUpdate(update MachineUpdate) (MachineUpdate, error) {
	if update.Slug != nil {
		if err := CheckSlug(*update.Slug); err != nil {
			return MachineUpdate{}, err
		}
	}

	var err error
	if update.Description, err = cleanOptionalDescription(update.Description); err != nil {
		return MachineUpdate{}, err
	}
	if update.Tags, err = checkTagPatch(update.Tags); err != nil {
		return MachineUpdate{}, err
	}

	return update, nil
}
