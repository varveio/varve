// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// NewMachine is a machine that addMachine adds, one the server does not run on.
// A nil Description and nil Tags were not stated: a new machine has none, and a
// repeat does not compare them.
type NewMachine struct {
	Slug        string
	Description *string
	Tags        map[string]string
}

// AddMachine adds a machine the server does not run on, or finds the one with
// the request's slug and compares the request with it. The bool reports whether
// the call added it. A slug that a Filesystem or a Bucket holds is
// *SlugConflictError.
func (s *Service) AddMachine(ctx context.Context, request NewMachine) (MachineRecord, bool, error) {
	request, err := checkNewMachine(request)
	if err != nil {
		return MachineRecord{}, false, err
	}

	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return MachineRecord{}, false, fmt.Errorf("generate machine ID: %w", err)
	}
	record := MachineRecord{
		ID:          id,
		Name:        request.Slug,
		Description: request.Description,
		Tags:        request.Tags,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if record.Tags == nil {
		record.Tags = map[string]string{}
	}

	return s.repository.AddMachine(ctx, record, request.repeatConflict)
}

// checkNewMachine refuses a request outside the contract's rules and
// returns it with its tag values trimmed, as they are stored.
func checkNewMachine(request NewMachine) (NewMachine, error) {
	if err := CheckMachineSlug(request.Slug); err != nil {
		return NewMachine{}, err
	}
	if request.Description != nil {
		if *request.Description == "" {
			return NewMachine{}, machineInvalidMember("description", "is empty")
		}
		if !utf8.ValidString(*request.Description) || strings.ContainsRune(*request.Description, '\x00') {
			return NewMachine{}, machineInvalidMember("description", "holds U+0000 or is not valid UTF-8")
		}
	}

	var tags map[string]string
	if request.Tags != nil {
		tags = make(map[string]string, len(request.Tags))
	}
	for _, key := range slices.Sorted(maps.Keys(request.Tags)) {
		if err := CheckMachineTagKey(key); err != nil {
			return NewMachine{}, err
		}
		trimmed := strings.TrimSpace(request.Tags[key])
		if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
			return NewMachine{}, machineInvalidMember("tags."+key, "is empty or holds U+0000")
		}
		tags[key] = trimmed
	}
	request.Tags = tags

	return request, nil
}

// repeatConflict is MACHINE_CONFLICT for the first member the request states
// that differs from recorded, nil when none does. The description comes first,
// then the tags by key.
func (request NewMachine) repeatConflict(recorded MachineRecord) error {
	members := []storageMember{
		{"description", request.Description != nil, sameValue(request.Description, recorded.Description)},
	}
	for _, key := range slices.Sorted(maps.Keys(request.Tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, storageMember{"tags." + key, true, ok && value == request.Tags[key]})
	}

	for _, member := range members {
		if member.stated && !member.equal {
			return apierr.New(apierr.CodeMachineConflict, fmt.Sprintf("the machine %s is recorded already, and its %s is not the one given", recorded.Name, member.name), map[string]any{
				"machine_id": extid.NewMachineID(recorded.ID).String(),
				"field":      member.name,
			})
		}
	}

	return nil
}
