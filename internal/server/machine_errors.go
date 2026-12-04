// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// machineError maps a failure of a machine or record operation to the
// contract's errors; machineParam is the machine as the request named it,
// which MACHINE_NOT_FOUND reports. What it does not name goes through
// domainError.
func machineError(err error, machineParam string) error {
	if errors.Is(err, storage.ErrMachineNotFound) {
		return machineNotFound(machineParam)
	}

	var conflict *storage.SlugConflictError
	if errors.As(err, &conflict) {
		return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf(`the slug "%s" is %s's`, conflict.Slug, conflict.Owner), map[string]any{
			"slug":     conflict.Slug,
			"resource": slugResource(conflict.Owner),
			"id":       conflict.Owner.String(),
		})
	}

	var required *storage.MachineNameRequiredError
	if errors.As(err, &required) {
		return apierr.New(apierr.CodeSlugRequired, "the record's machine has no slug yet; give it one with a slug", map[string]any{
			"resource":  "machine",
			"candidate": nil,
			"reason":    "invalid",
		})
	}

	var failure *apierr.Error
	if errors.As(err, &failure) && failure.Code() == apierr.CodeCapabilityUnavailable {
		return apierr.Wrap(apierr.CodeNotImplemented, failure.Message(), nil, err)
	}

	return domainError(err, "")
}

// slugResource is SLUG_IN_USE's name for the kind of resource that holds
// a slug.
func slugResource(owner extid.ID) string {
	switch owner.Type {
	case extid.Machine:
		return "machine"
	case extid.Bucket:
		return "bucket"
	default:
		return "filesystem"
	}
}

func machineNotFound(machineParam string) error {
	return apierr.New(apierr.CodeMachineNotFound, fmt.Sprintf(`no machine is called "%s"`, machineParam), map[string]any{"machine": machineParam})
}

// onOtherMachine refuses a report of a machine the server does not run on.
func onOtherMachine(id string) error {
	return apierr.New(apierr.CodeOnOtherMachine, fmt.Sprintf("%s is not the machine this server runs on", id), map[string]any{"machine_id": id})
}

// mountsUnsupported is the answer where the server cannot read its
// machine's mount table.
func mountsUnsupported(cause error) error {
	return apierr.Wrap(apierr.CodeNotImplemented, "this server cannot read its machine's mount table", nil, cause)
}
