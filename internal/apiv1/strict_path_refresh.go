// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/varveio/varve/internal/wire"
)

// factFieldError records a missing or invalid null field inside a client
// observation's subtree or exclusions object so CompletePathRefreshRequest can
// qualify it with the result's index without re-parsing the request body.
type factFieldError struct {
	member  string
	problem string
}

func (e *factFieldError) Error() string {
	return fmt.Sprintf("%s %s", e.member, e.problem)
}

// UnmarshalJSON requires non-null plan_token, paths and results, and
// refuses a null require_full, allow_new_registrations, handle or
// patch_manifest_digest. It rejects unknown members of the body, of each
// result and of its observation, and validates required subtree and
// exclusions fields in a single pass.
func (request *CompletePathRefreshRequest) UnmarshalJSON(data []byte) error {
	type closed CompletePathRefreshRequest
	body := struct {
		*closed
		PlanToken             wire.Field[string]            `json:"plan_token"`
		Paths                 wire.Field[[]string]          `json:"paths"`
		Results               wire.Field[[]json.RawMessage] `json:"results"`
		RequireFull           optionalMember                `json:"require_full"`
		AllowNewRegistrations optionalMember                `json:"allow_new_registrations"`
		Handle                optionalMember                `json:"handle"`
		PatchManifestDigest   optionalMember                `json:"patch_manifest_digest"`
	}{
		closed:                (*closed)(request),
		RequireFull:           optionalMember{"require_full", &request.RequireFull},
		AllowNewRegistrations: optionalMember{"allow_new_registrations", &request.AllowNewRegistrations},
		Handle:                optionalMember{"handle", &request.Handle},
		PatchManifestDigest:   optionalMember{"patch_manifest_digest", &request.PatchManifestDigest},
	}
	if err := refuseNullRoot(data, "plan_token"); err != nil {
		return err
	}
	if err := wire.UnmarshalClosed(data, &body); err != nil {
		return err
	}

	if err := assignRequired("plan_token", body.PlanToken, &request.PlanToken); err != nil {
		return err
	}
	if err := assignRequired("paths", body.Paths, &request.Paths); err != nil {
		return err
	}
	var rawResults []json.RawMessage
	if err := assignRequired("results", body.Results, &rawResults); err != nil {
		return err
	}

	request.Results = make([]PathReadResult, len(rawResults))
	for index, raw := range rawResults {
		if err := json.Unmarshal(raw, &request.Results[index]); err != nil {
			var factErr *factFieldError
			if errors.As(err, &factErr) {
				return memberError(fmt.Sprintf("results[%d].observation.%s", index, factErr.member), factErr.problem)
			}
			var typeErr *json.UnmarshalTypeError
			if errors.As(err, &typeErr) {
				return memberError("results", "has the wrong type")
			}
			return err
		}
	}
	return nil
}

// UnmarshalJSON requires non-null path and reached, refuses a null blocked
// or unwalked, and rejects unknown members. An observation may be null or
// left out; completePathRefresh checks it against reached.
func (result *PathReadResult) UnmarshalJSON(data []byte) error {
	type closed PathReadResult
	body := struct {
		*closed
		Path     wire.Field[string] `json:"path"`
		Reached  wire.Field[bool]   `json:"reached"`
		Blocked  optionalMember     `json:"blocked"`
		Unwalked optionalMember     `json:"unwalked"`
	}{
		closed:   (*closed)(result),
		Blocked:  optionalMember{"blocked", &result.Blocked},
		Unwalked: optionalMember{"unwalked", &result.Unwalked},
	}
	if err := decodeObjectRoot(data, &body); err != nil {
		return err
	}

	if err := assignRequired("path", body.Path, &result.Path); err != nil {
		return err
	}
	return assignRequired("reached", body.Reached, &result.Reached)
}

// UnmarshalJSON requires non-null kind and coverage, refuses a null
// unread_entries_only, rejects unknown members (including on entry, subtree,
// and exclusions), and checks required members of subtree and exclusions in
// the same pass.
func (observation *PathReadObservation) UnmarshalJSON(data []byte) error {
	type closed PathReadObservation
	var (
		subtree    *strictSubtreeFacts
		exclusions *strictExclusions
	)
	body := struct {
		*closed
		Kind              wire.Field[ObservedKind] `json:"kind"`
		Coverage          wire.Field[Coverage]     `json:"coverage"`
		UnreadEntriesOnly optionalMember           `json:"unread_entries_only"`
		Subtree           **strictSubtreeFacts     `json:"subtree"`
		Exclusions        **strictExclusions       `json:"exclusions"`
	}{
		closed:            (*closed)(observation),
		UnreadEntriesOnly: optionalMember{"unread_entries_only", &observation.UnreadEntriesOnly},
		Subtree:           &subtree,
		Exclusions:        &exclusions,
	}
	if err := decodeObjectRoot(data, &body); err != nil {
		return err
	}

	if err := assignRequired("kind", body.Kind, &observation.Kind); err != nil {
		return err
	}
	if err := assignRequired("coverage", body.Coverage, &observation.Coverage); err != nil {
		return err
	}
	if subtree != nil {
		val := SubtreeFacts(*subtree)
		observation.Subtree = &val
	} else {
		observation.Subtree = nil
	}
	if exclusions != nil {
		val := Exclusions(*exclusions)
		observation.Exclusions = &val
	} else {
		observation.Exclusions = nil
	}
	return nil
}

type strictSubtreeFacts SubtreeFacts

func (facts *strictSubtreeFacts) UnmarshalJSON(data []byte) error {
	var body struct {
		FileCount         wire.Field[int64]     `json:"file_count"`
		SizeBytes         wire.Field[int64]     `json:"size_bytes"`
		AllocatedBytes    wire.Field[int64]     `json:"allocated_bytes"`
		UnsizedFiles      wire.Field[int64]     `json:"unsized_files"`
		UnmeasuredEntries wire.Field[int64]     `json:"unmeasured_entries"`
		LastModifiedAt    wire.Field[Timestamp] `json:"last_modified_at"`
	}
	if err := decodeObjectRoot(data, &body); err != nil {
		return err
	}
	if err := requireNonNullFact("subtree.file_count", body.FileCount, &facts.FileCount); err != nil {
		return err
	}
	if err := requireNullableFact("subtree.size_bytes", body.SizeBytes, &facts.SizeBytes); err != nil {
		return err
	}
	if err := requireNullableFact("subtree.allocated_bytes", body.AllocatedBytes, &facts.AllocatedBytes); err != nil {
		return err
	}
	if err := requireNonNullFact("subtree.unsized_files", body.UnsizedFiles, &facts.UnsizedFiles); err != nil {
		return err
	}
	if err := requireNonNullFact("subtree.unmeasured_entries", body.UnmeasuredEntries, &facts.UnmeasuredEntries); err != nil {
		return err
	}
	return requireNullableFact("subtree.last_modified_at", body.LastModifiedAt, &facts.LastModifiedAt)
}

type strictExclusions Exclusions

func (excl *strictExclusions) UnmarshalJSON(data []byte) error {
	var body struct {
		PermissionDenied wire.Field[int64] `json:"permission_denied"`
		NestedMount      wire.Field[int64] `json:"nested_mount"`
		Symlink          wire.Field[int64] `json:"symlink"`
		OverBudget       wire.Field[int64] `json:"over_budget"`
		IoError          wire.Field[int64] `json:"io_error"`
	}
	if err := decodeObjectRoot(data, &body); err != nil {
		return err
	}
	if err := requireNonNullFact("exclusions.permission_denied", body.PermissionDenied, &excl.PermissionDenied); err != nil {
		return err
	}
	if err := requireNonNullFact("exclusions.nested_mount", body.NestedMount, &excl.NestedMount); err != nil {
		return err
	}
	if err := requireNonNullFact("exclusions.symlink", body.Symlink, &excl.Symlink); err != nil {
		return err
	}
	if err := requireNonNullFact("exclusions.over_budget", body.OverBudget, &excl.OverBudget); err != nil {
		return err
	}
	return requireNonNullFact("exclusions.io_error", body.IoError, &excl.IoError)
}

func requireNonNullFact[T any](member string, field wire.Field[T], target *T) error {
	if !field.Set {
		return &factFieldError{member: member, problem: "is required"}
	}
	if field.Null {
		return &factFieldError{member: member, problem: "cannot be null"}
	}
	*target = field.Value
	return nil
}

func requireNullableFact[T any](member string, field wire.Field[T], target **T) error {
	if !field.Set {
		return &factFieldError{member: member, problem: "is required"}
	}
	if field.Null {
		*target = nil
		return nil
	}
	val := field.Value
	*target = &val
	return nil
}
