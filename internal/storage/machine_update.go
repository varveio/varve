// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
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

// The reasons a slug the host name gives cannot be the record's own
// machine's (SLUG_REQUIRED).
const (
	slugInvalid  = "invalid"
	slugReserved = "reserved"
	slugInUse    = "in_use"
)

// machineKeyGrammar is the contract's rule for a tag key (Key in
// api/v1/openapi.yaml). The record's machines.tags column has no CHECK of
// its own, so the domain keeps it.
var machineKeyGrammar = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// maxMachineKeyLength is the contract's longest key, in characters; a key
// in the grammar is ASCII.
const maxMachineKeyLength = 128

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
			return MachineRecord{}, machineSlugRequired(candidate, reason)
		}
		own.Name = candidate
	}

	record, err := s.repository.UpdateRecordMachine(ctx, own, update, now)
	var conflict *SlugConflictError
	if update.Slug == nil && errors.As(err, &conflict) {
		return MachineRecord{}, machineSlugRequired(own.Name, slugInUse)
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
	if reason = machineSlugProblem(candidate); reason != "" {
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

func machineSlugProblem(candidate string) string {
	switch {
	case !ValidSlug(candidate):
		return slugInvalid
	case ReservedSlug(candidate):
		return slugReserved
	default:
		return ""
	}
}

// checkMachineUpdate refuses an update outside the contract's rules and
// returns it with its tag values trimmed, as they are stored.
func checkMachineUpdate(update MachineUpdate) (MachineUpdate, error) {
	if update.Slug != nil {
		if err := CheckMachineSlug(*update.Slug); err != nil {
			return MachineUpdate{}, err
		}
	}
	if update.SetDescription && update.Description != nil {
		if *update.Description == "" {
			return MachineUpdate{}, machineInvalidMember("description", "is empty; null removes a description")
		}
		if !utf8.ValidString(*update.Description) || strings.ContainsRune(*update.Description, '\x00') {
			return MachineUpdate{}, machineInvalidMember("description", "holds U+0000 or is not valid UTF-8")
		}
	}

	tags := make(map[string]*string, len(update.Tags))
	for key, value := range update.Tags {
		if err := CheckMachineTagKey(key); err != nil {
			return MachineUpdate{}, err
		}
		if value == nil {
			tags[key] = nil
			continue
		}
		trimmed := strings.TrimSpace(*value)
		if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
			return MachineUpdate{}, machineInvalidMember("tags."+key, "is empty or holds U+0000")
		}
		tags[key] = &trimmed
	}
	update.Tags = tags

	return update, nil
}

// CheckMachineSlug refuses a slug a machine cannot take: outside the
// grammar, the shape of an ID, or reserved.
func CheckMachineSlug(slug string) error {
	if !ValidSlug(slug) {
		return machineInvalidMember("slug", "is not a slug: lowercase letters, digits, '.', '_' and '-', starting and ending with a letter or digit, and not the shape of an ID")
	}
	if ReservedSlug(slug) {
		return machineInvalidMember("slug", reservedSlugProblem(slug))
	}

	return nil
}

// CheckMachineTagKey refuses a machine tag key outside the grammar (reason grammar)
// and one in Varve's namespace (reason reserved).
func CheckMachineTagKey(key string) error {
	if !machineKeyGrammar.MatchString(key) || len(key) > maxMachineKeyLength {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is not a key: a key is at most %d lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`, key, maxMachineKeyLength), map[string]any{
			"key":    key,
			"reason": "grammar",
		})
	}
	if strings.HasPrefix(key, reservedKeyPrefix) {
		return apierr.New(apierr.CodeInvalidKey, fmt.Sprintf(`"%s" is written by Varve itself; a request may not set or remove it`, key), map[string]any{
			"key":    key,
			"reason": "reserved",
		})
	}

	return nil
}

func machineInvalidMember(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" %s`, field, problem), map[string]any{"field": field})
}

// machineSlugRequired is SLUG_REQUIRED for the record's own machine; an
// empty candidate is reported as null.
func machineSlugRequired(candidate, reason string) error {
	var tried any
	if candidate != "" {
		tried = candidate
	}

	return apierr.New(apierr.CodeSlugRequired, "the record's machine has no slug yet and the host name gives none; give it one with a slug", map[string]any{
		"resource":  "machine",
		"candidate": tried,
		"reason":    reason,
	})
}
